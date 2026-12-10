package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
)

const recoveryConfirm30 = `{"id":"confirm-30","kind":"reconcile","order_id":"exit","cumulative_filled":70,"average_price_scaled":990000,"resolved_state":"canceled","observed_position_quantity":30}`
const recoveryClose30 = `{"id":"close-30","kind":"close","quantity":30}`

func TestPaperRecoveryRejectsIncompleteOrUnboundEvidence(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "session")
	evidence := filepath.Join(root, "evidence")
	request := filepath.Join(root, "request.json")
	run := func(action string, requestBody string) (string, error) {
		t.Helper()
		args := []string{"-evidence-dir", evidence}
		if requestBody != "" {
			writeRecoveryCoverageInput(t, request, []byte(requestBody))
			args = append(args, "-request", request)
		}
		return recoveryCoverageCLI(t, dir, append(args, action)...)
	}
	if _, err := run("prepare", ""); err != nil {
		t.Fatal(err)
	}
	if out, err := run("apply", recoveryConfirm30); err != nil || !strings.Contains(out, "open_quantity=30 position_known=true") {
		t.Fatalf("reconcile: %s %v", out, err)
	}
	if out, err := run("apply", recoveryClose30); err != nil || !strings.Contains(out, "virtual_fill=30") ||
		!strings.Contains(out, "open_quantity=0 position_known=true") {
		t.Fatalf("close: %s %v", out, err)
	}
	if out, err := run("apply", recoveryClose30); err != nil || !strings.Contains(out, "receipt_reused=true") ||
		!strings.Contains(out, "open_quantity=0 position_known=true") {
		t.Fatalf("retry: %s %v", out, err)
	}

	truncated := filepath.Join(root, "session-before-close")
	copyRecoveryFiles(t, dir, truncated, paperRecoveryCheckpoint, paperRecoverySessionFile, recoveryReceiptName(1))
	staleEvidence := filepath.Join(root, "evidence-before-close")
	copyRecoveryFiles(t, evidence, staleEvidence, recoveryEvidenceName(0), recoveryEvidenceName(1))
	otherSession := filepath.Join(root, "different-session")
	otherEvidence := filepath.Join(root, "different-evidence")
	if _, err := recoveryCoverageCLI(t, otherSession, "-evidence-dir", otherEvidence, "prepare"); err != nil {
		t.Fatal(err)
	}
	matchingPrefix := filepath.Join(root, "initial-prefix")
	copyRecoveryFiles(t, dir, matchingPrefix, paperRecoveryCheckpoint, paperRecoverySessionFile)
	nested := filepath.Join(dir, "nested-evidence")
	copyRecoveryFiles(t, evidence, nested, recoveryEvidenceName(0), recoveryEvidenceName(1), recoveryEvidenceName(2))

	for _, tc := range []struct {
		name, history, evidence, reason, prefix string
	}{
		{"missing-final-receipt", truncated, evidence, "evidence_mismatch", "30"},
		{"stale-head", dir, staleEvidence, "evidence_mismatch", "0"},
		{"no-evidence", dir, filepath.Join(root, "missing"), "evidence_missing", "0"},
		{"different-session-at-same-sequence", matchingPrefix, otherEvidence, "evidence_mismatch", "60"},
		{"evidence-under-history", dir, nested, "evidence_storage_overlaps_history", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertRecoveryUnverified(t, tc.history, tc.evidence, request, tc.reason, tc.prefix)
		})
	}
	if out, err := run("inspect", ""); err != nil || !strings.Contains(out, "open_quantity=0 position_known=true") ||
		!strings.Contains(out, "evidence_verified=true") {
		t.Fatalf("reading mismatched copies changed the original: %s %v", out, err)
	}
}

func TestPaperRecoveryStopsAfterReceiptWithoutMatchingEvidence(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "session")
	evidence := filepath.Join(root, "evidence")
	if _, err := recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "prepare"); err != nil {
		t.Fatal(err)
	}
	history, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	quantity := int64(30)
	_, raw, err := recoveryReceipt(history.ledger, history.head, papertrade.RecoveryRequest{
		ID: "position", Kind: "reconcile", OrderID: "exit", CumulativeFilled: 70,
		AveragePrice: 990000, ResolvedState: "canceled", ObservedPosition: &quantity,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate termination immediately after publishing the journal entry.
	if err := publishPaperRecoveryFile(dir, recoveryReceiptName(1), raw); err != nil {
		t.Fatal(err)
	}
	request := filepath.Join(root, "request.json")
	writeRecoveryCoverageInput(t, request, []byte(recoveryClose30))
	assertRecoveryUnverified(t, dir, evidence, request, "evidence_mismatch", "30")
	for _, path := range []string{filepath.Join(dir, recoveryReceiptName(2)), filepath.Join(evidence, recoveryEvidenceName(1))} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("a retry published evidence or another operation: %s, %v", path, err)
		}
	}
}

func TestPaperRecoveryLegacyHistoryIsInspectionOnly(t *testing.T) {
	dir := t.TempDir()
	ledger, err := papertrade.StartRecoveryDemo()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := ledger.Checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, filepath.Join(dir, paperRecoveryCheckpoint), checkpoint)
	quantity := int64(30)
	_, receipt, err := recoveryReceipt(ledger, hash(checkpoint), papertrade.RecoveryRequest{
		ID: "legacy-position", Kind: "reconcile", OrderID: "exit", CumulativeFilled: 70,
		AveragePrice: 990000, ResolvedState: "canceled", ObservedPosition: &quantity,
	})
	if err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, filepath.Join(dir, recoveryReceiptName(1)), receipt)
	request := filepath.Join(t.TempDir(), "request.json")
	writeRecoveryCoverageInput(t, request, []byte(recoveryClose30))

	assertRecoveryUnverified(t, dir, t.TempDir(), request, "legacy_history_without_evidence", "30")
}

func copyRecoveryFiles(t *testing.T, from, to string, names ...string) {
	t.Helper()
	if err := os.Mkdir(to, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			t.Fatal(err)
		}
		writeRecoveryCoverageInput(t, filepath.Join(to, name), raw)
	}
}

func assertRecoveryUnverified(t *testing.T, dir, evidence, request, reason, prefix string) {
	t.Helper()
	out, err := recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "inspect")
	if err != nil || !strings.Contains(out, "open_quantity=unknown position_known=false") ||
		!strings.Contains(out, "evidence_verified=false prefix_quantity="+prefix+" ") ||
		!strings.Contains(out, "reason="+reason) {
		t.Fatalf("inspection promoted an unverified balance: %s %v", out, err)
	}
	out, err = recoveryCoverageCLI(t, dir, "-evidence-dir", evidence, "-request", request, "apply")
	if err == nil || !strings.Contains(err.Error(), reason) || out != "" {
		t.Fatalf("operation was allowed without matching evidence: %q %v", out, err)
	}
}
