package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestPaperRecoveryPrepareRequiresDistinctUnusedDirectories(t *testing.T) {
	for _, mode := range []string{"same", "nested", "journal_exists", "evidence_exists"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			dir, evidence := filepath.Join(root, "records"), filepath.Join(root, "evidence")
			switch mode {
			case "same":
				evidence = dir
			case "nested":
				evidence = filepath.Join(dir, "evidence")
			case "journal_exists", "evidence_exists":
				occupied := dir
				if mode == "evidence_exists" {
					occupied = evidence
				}
				if err := os.Mkdir(occupied, 0700); err != nil {
					t.Fatal(err)
				}
				writeRecoveryCoverageInput(t, filepath.Join(occupied, "keep.txt"), []byte("original"))
			}
			out, err := recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "prepare")
			if err == nil || out != "" {
				t.Fatalf("invalid directory gave a preparation result: %q, %v", out, err)
			}
			for _, path := range []string{filepath.Join(dir, paperRecoveryCheckpoint), filepath.Join(evidence, recoveryEvidenceName(0))} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("invalid preparation wrote %s: %v", path, err)
				}
			}
			if mode == "journal_exists" || mode == "evidence_exists" {
				which := dir
				if mode == "evidence_exists" {
					which = evidence
				}
				if raw, err := os.ReadFile(filepath.Join(which, "keep.txt")); err != nil || string(raw) != "original" {
					t.Fatalf("preparation altered prior content: %v", err)
				}
			}
		})
	}
}

func TestPaperRecoveryRejectsIncompleteOrMismatchedCheckpointBinding(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"missing_directory", "復旧試験フォルダ"},
		{"missing_checkpoint", "元チェックポイントを読み取れません"},
		{"checkpoint_not_stopped_fixture", "停止済みの合成復旧チェックポイント"},
		{"wrong_checkpoint_hash_in_session", "セッションとチェックポイント"},
		{"malformed_attempt_filename", "記録名が不正"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "records")
			if tc.name != "missing_directory" {
				if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
					t.Fatal(err)
				}
			}
			checkpoint := filepath.Join(dir, paperRecoveryCheckpoint)
			switch tc.name {
			case "missing_checkpoint":
				if err := os.Remove(checkpoint); err != nil {
					t.Fatal(err)
				}
			case "checkpoint_not_stopped_fixture":
				ledger, err := papertrade.New(strategy.Long)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := ledger.Checkpoint()
				if err != nil {
					t.Fatal(err)
				}
				writeRecoveryCoverageInput(t, checkpoint, raw)
			case "wrong_checkpoint_hash_in_session":
				path := filepath.Join(dir, paperRecoverySessionFile)
				raw, err := os.ReadFile(path)
				var session paperRecoverySession
				if err != nil || json.Unmarshal(raw, &session) != nil {
					t.Fatalf("read session fixture: %v", err)
				}
				session.CheckpointSHA256 = strings.Repeat("0", 64)
				writeS01FixtureJSON(t, path, session)
			case "malformed_attempt_filename":
				writeRecoveryCoverageInput(t, filepath.Join(dir, "attempt-1.json"), []byte(`{}`))
			}
			if out, err := recoveryCoverageCLI(t, dir, "inspect"); err == nil || !strings.Contains(err.Error(), tc.reason) || out != "" {
				t.Fatalf("invalid history reported a balance: %q, %v (want %s)", out, err, tc.reason)
			}
		})
	}
}

func TestPaperRecoveryKeepsRetriesQueryableAtAttemptCapacity(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "records")
	if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
		t.Fatal(err)
	}
	history, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	evidenceDir := dir + ".evidence"
	for sequence := 1; sequence <= paperRecoveryAttemptLimit; sequence++ {
		request := papertrade.RecoveryRequest{ID: fmt.Sprintf("recover-%d", sequence), Kind: "repeat_fill", FillEventID: "quote-fill-6"}
		receipt, raw, err := recoveryReceipt(history.ledger, history.head, request)
		if err != nil || !receipt.Result.Duplicate {
			t.Fatalf("fixture repeat fill failed at %d: %v", sequence, err)
		}
		if err := publishPaperRecoveryFile(dir, recoveryReceiptName(sequence), raw); err != nil {
			t.Fatal(err)
		}
		history.head = hash(raw)
		if err := publishPaperRecoveryEvidence(evidenceDir, history.sessionID, sequence, history.head); err != nil {
			t.Fatal(err)
		}
	}
	requestPath := filepath.Join(root, "request.json")
	finalEvidence := filepath.Join(evidenceDir, recoveryEvidenceName(paperRecoveryAttemptLimit))
	before, err := os.ReadFile(finalEvidence)
	if err != nil {
		t.Fatal(err)
	}
	request := papertrade.RecoveryRequest{ID: "new-request", Kind: "repeat_fill", FillEventID: "quote-fill-6"}
	writeS01FixtureJSON(t, requestPath, request)
	if out, err := recoveryCoverageCLI(t, dir, "-request", requestPath, "apply"); err == nil || !strings.Contains(err.Error(), "操作件数上限") || out != "" {
		t.Fatalf("capacity accepted a new operation: %q, %v", out, err)
	}
	request.ID = "recover-1"
	writeS01FixtureJSON(t, requestPath, request)
	if out, err := recoveryCoverageCLI(t, dir, "-request", requestPath, "apply"); err != nil || !strings.Contains(out, "receipt_reused=true") ||
		!strings.Contains(out, "open_quantity=60 position_known=false") {
		t.Fatalf("capacity prevented querying an already saved result: %q, %v", out, err)
	}
	for _, path := range []string{filepath.Join(dir, recoveryReceiptName(paperRecoveryAttemptLimit+1)), filepath.Join(evidenceDir, recoveryEvidenceName(paperRecoveryAttemptLimit+1))} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("operation after the cap was recorded: %s, %v", path, err)
		}
	}
	if after, err := os.ReadFile(finalEvidence); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("querying a prior receipt changed the head: %v", err)
	}
}
