package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func recoveryLedgerWithUnencodableClock(t *testing.T) *papertrade.Simulator {
	t.Helper()
	ledger, err := papertrade.New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 6, 22, 9, 0, 0, 0, time.FixedZone("synthetic", 24*60*60))
	if outcome := ledger.Apply(papertrade.Event{ID: "stop", Kind: "stop", At: at}); !outcome.Accepted {
		t.Fatalf("could not seed stopped ledger: %+v", outcome)
	}
	return ledger
}

func TestRecoveryFixtureErrorsLeaveNoCertifiedPreparationOrInspection(t *testing.T) {
	fault := errors.New("synthetic fixture stopped")
	for _, scenario := range []struct {
		name    string
		factory func(*testing.T) (*papertrade.Simulator, error)
		message string
	}{
		{"build", func(*testing.T) (*papertrade.Simulator, error) { return nil, fault }, fault.Error()},
		{"checkpoint", func(t *testing.T) (*papertrade.Simulator, error) { return recoveryLedgerWithUnencodableClock(t), nil }, "合成台帳の状態を保存できません"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "history")
			var out bytes.Buffer
			err := runPaperRecoveryWithFixture([]string{"-dir", dir, "prepare"}, &out, func() (*papertrade.Simulator, error) { return scenario.factory(t) })
			if err == nil || !strings.Contains(err.Error(), scenario.message) || out.Len() != 0 {
				t.Fatalf("invalid fixture produced preparation output %q, error=%v", out.String(), err)
			}
			for _, path := range []string{dir, dir + ".evidence"} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid fixture created %s: %v", filepath.Base(path), err)
				}
			}
		})
	}
	dir, evidence, _ := prepareConfirmedRecovery(t)
	var out bytes.Buffer
	err := runPaperRecoveryWithFixture([]string{"-dir", dir, "-evidence-dir", evidence, "inspect"}, &out,
		func() (*papertrade.Simulator, error) { return nil, fault })
	if !errors.Is(err, fault) || out.Len() != 0 {
		t.Fatalf("failed reference fixture printed a verified position: %q, error=%v", out.String(), err)
	}
}

func TestRecoveryApplyFailsBeforeReceiptOnUnencodableCheckpoint(t *testing.T) {
	dir, evidence, request := prepareConfirmedRecovery(t)
	history, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	before, reason := readPaperRecoveryEvidence(evidence)
	if reason != "" {
		t.Fatalf("could not read baseline evidence: %s", reason)
	}
	history.ledger = recoveryLedgerWithUnencodableClock(t)
	var output bytes.Buffer
	err = applyPaperRecoveryWithPublisher(dir, evidence, request, history, &output, func(string, string, int, string) error {
		t.Fatal("an unencodable checkpoint attempted to advance the head")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "合成台帳の状態を保存できません") || output.Len() != 0 {
		t.Fatalf("failed checkpoint published a result: %q, error=%v", output.String(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, recoveryReceiptName(len(history.receipts)+1))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed checkpoint left a receipt: %v", err)
	}
	if after, reason := readPaperRecoveryEvidence(evidence); after != before || reason != "" {
		t.Fatalf("head changed from %+v to %+v, reason=%s", before, after, reason)
	}
}

func TestRecoveryRejectsStorageAliasFoundAfterDirectoryCreation(t *testing.T) {
	root := t.TempDir()
	dir, evidence := filepath.Join(root, "history"), filepath.Join(root, "evidence")
	err := preparePaperRecoveryFilesWithPublisher(dir, evidence, []byte("synthetic checkpoint"),
		func(string, string, []byte) error {
			t.Fatal("overlapping storage attempted to publish recovery evidence")
			return nil
		},
		func(path string) (string, error) {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("late storage check ran before creating the directory: %v", err)
			}
			return dir, nil
		})
	if err == nil || !strings.Contains(err.Error(), "保存先が重なっています") {
		t.Fatalf("overlapping resolved paths were not rejected: %v", err)
	}
	for _, path := range []string{dir, evidence} {
		if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
			t.Fatalf("overlapping storage contains a published file: %v, %v", entries, err)
		}
	}
}

func TestRecoveryRefusesEvidenceWhenHistoryCannotBeResolved(t *testing.T) {
	dir, evidence, _ := prepareConfirmedRecovery(t)
	history, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	if reason := verifyPaperRecoveryEvidence(dir, evidence, history); reason != "evidence_storage_overlaps_history" {
		t.Fatalf("missing resolved history produced reason %q", reason)
	}
	if err := applyPaperRecovery(dir, evidence, "unused", history, io.Discard); err == nil {
		t.Fatal("recovery accepted a history directory that no longer exists")
	}
}

func TestRecoveryPrepareRejectsInvalidWindowsAbsolutePath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("embedded NUL is rejected while resolving an absolute path on Windows")
	}
	dir := filepath.Join(t.TempDir(), "history")
	out, err := recoveryCoverageCLI(t, dir, "-evidence-dir", "invalid\x00path", "prepare")
	if err == nil || !strings.Contains(err.Error(), "別々のフォルダ") || out != "" {
		t.Fatalf("invalid path produced preparation output %q, error=%v", out, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid evidence path left a history directory: %v", err)
	}
}
