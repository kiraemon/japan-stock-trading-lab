package main

import (
	"encoding/json"
	"errors"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type lostRecoveryOutput struct {
	err error
}

func (w lostRecoveryOutput) Write([]byte) (int, error) { return 0, w.err }

func TestPaperRecoveryRetryAfterLosingOutputUsesRecordedClose(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "history")
	evidence := dir + ".evidence"
	request := filepath.Join(root, "request.json")
	if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, request, []byte(recoveryConfirm30))
	if _, err := recoveryCoverageCLI(t, dir, "-request", request, "apply"); err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, request, []byte(recoveryClose30))
	before, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("synthetic output disconnected")
	if err := applyPaperRecovery(dir, evidence, request, before, lostRecoveryOutput{lost}); !errors.Is(err, lost) {
		t.Fatalf("output failure was hidden: %v", err)
	}

	after, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	saved := after.receipts["close-30"].Result
	if len(after.receipts) != 2 || !saved.Accepted || saved.Fill == nil || saved.Fill.Delta != 30 ||
		after.ledger.Snapshot().OpenQuantity != 0 {
		t.Fatalf("the close was not saved exactly once: %+v", after.receipts)
	}
	if reason := verifyPaperRecoveryEvidence(dir, evidence, after); reason != "" {
		t.Fatalf("the close was saved without its latest evidence: %s", reason)
	}
	out, err := recoveryCoverageCLI(t, dir, "-request", request, "apply")
	if err != nil || !strings.Contains(out, "receipt_reused=true") ||
		!strings.Contains(out, "open_quantity=0 position_known=true") {
		t.Fatalf("retry after lost output: %s %v", out, err)
	}
	retried, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil || retried.head != after.head || len(retried.receipts) != 2 {
		t.Fatalf("retry changed the committed history: %v", err)
	}
}

func TestPaperRecoveryRejectsMalformedLatestEvidence(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "history")
	evidence := dir + ".evidence"
	request := filepath.Join(root, "request.json")
	if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, request, []byte(recoveryConfirm30))
	if _, err := recoveryCoverageCLI(t, dir, "-request", request, "apply"); err != nil {
		t.Fatal(err)
	}
	latestName := recoveryEvidenceName(1)
	latest, err := os.ReadFile(filepath.Join(evidence, latestName))
	if err != nil {
		t.Fatal(err)
	}
	var valid paperRecoveryEvidence
	if err := json.Unmarshal(latest, &valid); err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, request, []byte(recoveryClose30))

	for _, tc := range []struct {
		name, reason string
		change       func(*paperRecoveryEvidence)
	}{
		{"different_head_hash", "evidence_mismatch", func(head *paperRecoveryEvidence) { head.HeadSHA256 = strings.Repeat("0", 64) }},
		{"unknown_version", "evidence_invalid", func(head *paperRecoveryEvidence) { head.Version = "synthetic-future-version" }},
		{"misnumbered_head", "evidence_invalid", func(head *paperRecoveryEvidence) { head.Sequence = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			separate := filepath.Join(root, tc.name)
			copyRecoveryFiles(t, evidence, separate, recoveryEvidenceName(0))
			head := valid
			tc.change(&head)
			bad, err := json.Marshal(head)
			if err != nil {
				t.Fatal(err)
			}
			writeRecoveryCoverageInput(t, filepath.Join(separate, latestName), bad)
			assertRecoveryUnverified(t, dir, separate, request, tc.reason, "30")
		})
	}
	t.Run("gap_in_evidence", func(t *testing.T) {
		separate := filepath.Join(root, "gap")
		copyRecoveryFiles(t, evidence, separate, latestName)
		assertRecoveryUnverified(t, dir, separate, request, "evidence_invalid", "30")
	})
	t.Run("empty_evidence_directory", func(t *testing.T) {
		assertRecoveryUnverified(t, dir, t.TempDir(), request, "evidence_missing", "30")
	})
	t.Run("latest_evidence_is_not_a_file", func(t *testing.T) {
		separate := filepath.Join(root, "not-regular")
		copyRecoveryFiles(t, evidence, separate, recoveryEvidenceName(0))
		if err := os.Mkdir(filepath.Join(separate, latestName), 0700); err != nil {
			t.Fatal(err)
		}
		assertRecoveryUnverified(t, dir, separate, request, "evidence_invalid", "30")
	})

	if _, err := os.Stat(filepath.Join(dir, recoveryReceiptName(2))); !os.IsNotExist(err) {
		t.Fatalf("an invalid evidence attempt was recorded in the history: %v", err)
	}
	if out, err := recoveryCoverageCLI(t, dir, "inspect"); err != nil ||
		!strings.Contains(out, "open_quantity=30 position_known=true") {
		t.Fatalf("invalid copies changed the original session: %s %v", out, err)
	}
}
