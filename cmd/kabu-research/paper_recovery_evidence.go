package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const paperRecoverySessionFile = "session.json"
const paperRecoveryEvidenceVersion = "synthetic-paper-recovery-evidence-v1"

type paperRecoverySession struct {
	Version          string `json:"version"`
	ID               string `json:"id"`
	CheckpointSHA256 string `json:"checkpoint_sha256"`
}

type paperRecoveryEvidence struct {
	Version    string `json:"version"`
	SessionID  string `json:"session_id"`
	Sequence   int    `json:"sequence"`
	HeadSHA256 string `json:"head_sha256"`
}

func preparePaperRecoveryFiles(dir, evidenceDir string, checkpoint []byte) error {
	return preparePaperRecoveryFilesWithPublisher(dir, evidenceDir, checkpoint, publishPaperRecoveryFile, filepath.EvalSymlinks)
}

func preparePaperRecoveryFilesWithPublisher(dir, evidenceDir string, checkpoint []byte, publish func(string, string, []byte) error, resolvePath func(string) (string, error)) error {
	if !separateRecoveryDirectories(dir, evidenceDir, nil) {
		return errors.New("復旧記録と確定位置は別々のフォルダに保存してください")
	}
	if _, err := os.Lstat(evidenceDir); !errors.Is(err, os.ErrNotExist) {
		return errors.New("新しい確定位置の保存フォルダを指定してください")
	}
	if os.MkdirAll(filepath.Dir(dir), 0700) != nil || os.Mkdir(dir, 0700) != nil {
		return errors.New("新しい復旧試験フォルダを作成できません")
	}
	if os.MkdirAll(filepath.Dir(evidenceDir), 0700) != nil || os.Mkdir(evidenceDir, 0700) != nil {
		return errors.New("新しい確定位置の保存フォルダを作成できません")
	}
	if !separateRecoveryDirectories(dir, evidenceDir, resolvePath) {
		return errors.New("復旧記録と確定位置の保存先が重なっています")
	}
	session := paperRecoverySession{Version: paperRecoveryEvidenceVersion, ID: rand.Text(), CheckpointSHA256: hash(checkpoint)}
	raw, _ := json.Marshal(session) // This wire record contains only strings.
	if err := publish(dir, paperRecoveryCheckpoint, checkpoint); err != nil {
		return err
	}
	if err := publish(dir, paperRecoverySessionFile, raw); err != nil {
		return err
	}
	return publishPaperRecoveryEvidence(evidenceDir, session.ID, 0, hash(raw))
}

// A legacy session has no identity bound to its journal. Its prefix can still
// be replayed, but it can never supply evidence for a new operation.
func readPaperRecoverySession(dir, checkpointSHA string) (string, string, error) {
	path := filepath.Join(dir, paperRecoverySessionFile)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", checkpointSHA, nil
	}
	raw, err := readPaperRecoveryFile(path)
	var session paperRecoverySession
	if err != nil || decodePaperRecovery(raw, &session) != nil ||
		session.Version != paperRecoveryEvidenceVersion || session.ID == "" || session.CheckpointSHA256 != checkpointSHA {
		return "", "", errors.New("合成復旧のセッションとチェックポイントが一致しません")
	}
	return session.ID, hash(raw), nil
}

func separateRecoveryDirectories(dir, evidenceDir string, resolvePath func(string) (string, error)) bool {
	paths := []string{dir, evidenceDir}
	for i, path := range paths {
		if resolvePath != nil {
			resolved, err := resolvePath(path)
			if err != nil {
				return false
			}
			path = resolved
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return false
		}
		paths[i] = abs
	}
	within := func(root, other string) bool {
		rel, err := filepath.Rel(root, other)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	return !within(paths[0], paths[1]) && !within(paths[1], paths[0])
}

func verifyPaperRecoveryEvidence(dir, evidenceDir string, history *paperRecoveryHistory) string {
	if history.sessionID == "" {
		return "legacy_history_without_evidence"
	}
	info, err := os.Stat(evidenceDir)
	if errors.Is(err, os.ErrNotExist) {
		return "evidence_missing"
	}
	if err != nil || !info.IsDir() {
		return "evidence_invalid"
	}
	if !separateRecoveryDirectories(dir, evidenceDir, filepath.EvalSymlinks) {
		return "evidence_storage_overlaps_history"
	}
	evidence, reason := readPaperRecoveryEvidence(evidenceDir)
	if reason != "" {
		return reason
	}
	if evidence.SessionID != history.sessionID || evidence.Sequence != len(history.receipts) || evidence.HeadSHA256 != history.head {
		return "evidence_mismatch"
	}
	return ""
}

func readPaperRecoveryEvidence(dir string) (paperRecoveryEvidence, string) {
	var result paperRecoveryEvidence
	f, err := os.Open(dir)
	if err != nil {
		return result, "evidence_invalid"
	}
	defer f.Close()
	const limit = paperRecoveryAttemptLimit + 33
	files, err := f.ReadDir(limit + 1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(files) > limit {
		return result, "evidence_invalid"
	}
	sequences := make(map[int]bool)
	for _, file := range files {
		name := file.Name()
		if !strings.HasPrefix(name, "head-") {
			continue
		}
		number := strings.TrimSuffix(strings.TrimPrefix(name, "head-"), ".json")
		sequence, err := strconv.Atoi(number)
		if err != nil || sequence < 0 || sequence > paperRecoveryAttemptLimit || name != recoveryEvidenceName(sequence) {
			return result, "evidence_invalid"
		}
		sequences[sequence] = true
	}
	if len(sequences) == 0 {
		return result, "evidence_missing"
	}
	for sequence := 0; sequence < len(sequences); sequence++ {
		if !sequences[sequence] {
			return result, "evidence_invalid"
		}
	}
	last := len(sequences) - 1
	raw, err := readPaperRecoveryFile(filepath.Join(dir, recoveryEvidenceName(last)))
	if err != nil || decodePaperRecovery(raw, &result) != nil ||
		result.Version != paperRecoveryEvidenceVersion || result.Sequence != last {
		return result, "evidence_invalid"
	}
	return result, ""
}

func publishPaperRecoveryEvidence(dir, sessionID string, sequence int, head string) error {
	// The evidence wire record contains only strings and an integer.
	raw, _ := json.Marshal(paperRecoveryEvidence{
		Version: paperRecoveryEvidenceVersion, SessionID: sessionID, Sequence: sequence, HeadSHA256: head,
	})
	return publishPaperRecoveryFile(dir, recoveryEvidenceName(sequence), raw)
}

func recoveryEvidenceName(sequence int) string {
	return fmt.Sprintf("head-%03d.json", sequence)
}
