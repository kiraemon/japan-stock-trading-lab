package main

import (
	"bytes"
	"errors"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPaperRecoveryFailedHeadPublicationKeepsReceiptAndStopsRetry(t *testing.T) {
	root := t.TempDir()
	dir, evidence := filepath.Join(root, "session"), filepath.Join(root, "evidence")
	if _, err := recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "prepare"); err != nil {
		t.Fatal(err)
	}
	history, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(root, "request.json")
	writeRecoveryCoverageInput(t, request, []byte(recoveryConfirm30))
	head0 := filepath.Join(evidence, recoveryEvidenceName(0))
	before, err := os.ReadFile(head0)
	if err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(dir, recoveryReceiptName(1))
	fault := errors.New("synthetic head storage unavailable")
	var published []byte
	var out bytes.Buffer
	err = applyPaperRecoveryWithPublisher(dir, evidence, request, history, &out, func(dest, session string, sequence int, sha string) error {
		raw, readErr := os.ReadFile(receipt)
		if readErr != nil || dest != evidence || session != history.sessionID || sequence != 1 || sha != hash(raw) {
			t.Fatalf("head attempted before the matching receipt: %s, %s, %d, %s, %v", dest, session, sequence, sha, readErr)
		}
		published = raw
		return fault
	})
	if !errors.Is(err, fault) || out.Len() != 0 || len(published) == 0 {
		t.Fatalf("failed head publication claimed completion: %q, %v", out.String(), err)
	}
	retry := filepath.Join(root, "retry.json")
	writeRecoveryCoverageInput(t, retry, []byte(recoveryClose30))
	assertRecoveryUnverified(t, dir, evidence, retry, "evidence_mismatch", "30")
	for path, want := range map[string][]byte{receipt: published, head0: before} {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("retry altered %s: %v", filepath.Base(path), err)
		}
	}
	for _, path := range []string{filepath.Join(dir, recoveryReceiptName(2)), filepath.Join(evidence, recoveryEvidenceName(1))} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("retry wrote additional evidence: %s, %v", filepath.Base(path), err)
		}
	}
}

func TestPaperRecoveryRejectsUnusableCheckpointAndEvidence(t *testing.T) {
	for _, fault := range []string{"checkpoint corrupted", "evidence is a file"} {
		t.Run(fault, func(t *testing.T) {
			root := t.TempDir()
			dir, evidence := filepath.Join(root, "session"), filepath.Join(root, "evidence")
			if _, err := recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "prepare"); err != nil {
				t.Fatal(err)
			}
			if fault == "checkpoint corrupted" {
				writeRecoveryCoverageInput(t, filepath.Join(dir, paperRecoveryCheckpoint), []byte(`{"invalid":true}`))
				if out, err := recoveryCoverageCLI(t, dir, "inspect"); err == nil || out != "" {
					t.Fatalf("corrupt checkpoint reported a position: %q, %v", out, err)
				}
				return
			}
			occupant := filepath.Join(root, "not-a-directory")
			writeRecoveryCoverageInput(t, occupant, []byte("synthetic original"))
			request := filepath.Join(root, "request.json")
			writeRecoveryCoverageInput(t, request, []byte(recoveryClose30))
			assertRecoveryUnverified(t, dir, occupant, request, "evidence_invalid", "60")
			if raw, err := os.ReadFile(occupant); err != nil || string(raw) != "synthetic original" {
				t.Fatalf("evidence occupant changed: %q, %v", raw, err)
			}
		})
	}
}

func TestPaperRecoveryMissingStorageCannotScanOrPublish(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nonexistent")
	if attempts, err := listPaperRecoveryAttempts(missing); err == nil || attempts != nil {
		t.Fatalf("missing history appeared empty and valid: %v, %v", attempts, err)
	}
	if _, reason := readPaperRecoveryEvidence(missing); reason != "evidence_invalid" {
		t.Fatalf("missing evidence inventory was treated as valid: %q", reason)
	}
	if err := publishPaperRecoveryFile(missing, recoveryReceiptName(1), []byte(`{}`)); err == nil ||
		!strings.Contains(err.Error(), "記録を作成できません") {
		t.Fatalf("publication did not report its missing destination: %v", err)
	}
}
