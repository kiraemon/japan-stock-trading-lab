package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
)

func TestPaperRecoveryPrepareStopsBeforeHeadWhenHistoryPublicationFails(t *testing.T) {
	ledger, err := papertrade.StartRecoveryDemo()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := ledger.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{paperRecoveryCheckpoint, paperRecoverySessionFile} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir, evidence := filepath.Join(root, "session"), filepath.Join(root, "evidence")
			fault := errors.New("synthetic storage failure")
			var attempted []string
			err := preparePaperRecoveryFilesWithPublisher(dir, evidence, checkpoint, func(dest, artifact string, raw []byte) error {
				attempted = append(attempted, artifact)
				if artifact == name {
					return fault
				}
				return publishPaperRecoveryFile(dest, artifact, raw)
			}, filepath.EvalSymlinks)
			want := []string{paperRecoveryCheckpoint}
			if name == paperRecoverySessionFile {
				want = append(want, paperRecoverySessionFile)
				if got, err := os.ReadFile(filepath.Join(dir, paperRecoveryCheckpoint)); err != nil || !bytes.Equal(got, checkpoint) {
					t.Fatalf("session failure lost the durable checkpoint: %v", err)
				}
			}
			if !errors.Is(err, fault) || !slices.Equal(attempted, want) {
				t.Fatalf("unexpected publication sequence %v, error=%v", attempted, err)
			}
			for _, path := range []string{filepath.Join(dir, name), filepath.Join(evidence, recoveryEvidenceName(0))} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed preparation left published evidence at %s: %v", filepath.Base(path), err)
				}
			}
		})
	}
}

func TestPaperRecoveryPrepareReportsBlockedEvidenceDirectory(t *testing.T) {
	root := t.TempDir()
	dir, occupant := filepath.Join(root, "session"), filepath.Join(root, "occupied")
	writeRecoveryCoverageInput(t, occupant, []byte("preserved"))
	evidence := filepath.Join(occupant, "evidence")
	out, err := recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "prepare")
	if err == nil || !strings.Contains(err.Error(), "確定位置の保存フォルダ") || out != "" {
		t.Fatalf("blocked storage produced a preparation result: %q, %v", out, err)
	}
	if got, err := os.ReadFile(occupant); err != nil || string(got) != "preserved" {
		t.Fatalf("blocked storage changed the original file: %q, %v", got, err)
	}
	if files, err := os.ReadDir(dir); (err != nil && !errors.Is(err, os.ErrNotExist)) || len(files) != 0 {
		t.Fatalf("blocked storage published history: %v, %v", files, err)
	}
}

func TestPaperRecoveryOperationDoesNotPublishHeadWhenReceiptNameIsOccupied(t *testing.T) {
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
	receipt := filepath.Join(dir, recoveryReceiptName(1))
	if err := os.Mkdir(receipt, 0700); err != nil {
		t.Fatal(err)
	}
	if err := applyPaperRecoveryWithPublisher(dir, evidence, request, history, io.Discard, func(string, string, int, string) error {
		t.Fatal("a receipt that failed publication attempted to advance the head")
		return nil
	}); err == nil || !strings.Contains(err.Error(), "復旧記録を確定できません") {
		t.Fatalf("occupied receipt name did not stop recovery: %v", err)
	}
	if info, err := os.Stat(receipt); err != nil || !info.IsDir() {
		t.Fatalf("failed recovery replaced the existing destination: %v", err)
	}
	head, reason := readPaperRecoveryEvidence(evidence)
	if reason != "" || head.Sequence != 0 || head.HeadSHA256 != history.head {
		t.Fatalf("failed operation advanced the head: %+v, %s", head, reason)
	}
}
