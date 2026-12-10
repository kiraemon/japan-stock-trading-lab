package main

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
)

func TestPaperRecoveryRejectsInvalidRequestsBeforeSaving(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "recovery")
	if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
		t.Fatal(err)
	}
	readSaved := func(t *testing.T) map[string]string {
		t.Helper()
		result := make(map[string]string)
		for _, folder := range []string{dir, dir + ".evidence"} {
			entries, err := os.ReadDir(folder)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				path := filepath.Join(folder, entry.Name())
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				result[path] = string(raw)
			}
		}
		return result
	}
	before := readSaved(t)
	for _, tc := range []struct{ name, body, reason string }{
		{"missing", "", "JSONの形式"},
		{"incomplete", `{"id":`, "JSONの形式"},
		{"duplicate_key", `{"id":"first","id":"last","kind":"close"}`, "JSONの形式"},
		{"unknown_key", `{"id":"close","kind":"close","shares":1}`, "JSONの形式"},
		{"trailing_value", `{"id":"close","kind":"close"} {}`, "JSONの形式"},
		{"invalid_id", `{"id":"../close","kind":"close"}`, "一意のID"},
		{"unsupported_action", `{"id":"close","kind":"cancel_all"}`, "reconcile / repeat_fill"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := filepath.Join(t.TempDir(), "request.json")
			if tc.body != "" {
				writeRecoveryCoverageInput(t, request, []byte(tc.body))
			}
			out, err := recoveryCoverageCLI(t, dir, "-request", request, "apply")
			if err == nil || !strings.Contains(err.Error(), tc.reason) || out != "" {
				t.Fatalf("invalid request returned %q, %v", out, err)
			}
			if !maps.Equal(before, readSaved(t)) {
				t.Fatal("invalid request changed the recovery history or latest evidence")
			}
		})
	}
	out, err := recoveryCoverageCLI(t, dir, "inspect")
	if err != nil || !strings.Contains(out, "open_quantity=60 position_known=false reconciliation_required=true") ||
		!strings.Contains(out, "evidence_verified=true") {
		t.Fatalf("invalid requests changed the observed recovery state: %q, %v", out, err)
	}
}

func recoveryCoverageCLI(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(t.Context(), append([]string{"paper-recovery", "-dir", dir}, args...), &out)
	return out.String(), err
}

func writeRecoveryCoverageInput(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPaperRecoveryCompetingClosesKeepOnlyThePublishedOperation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "recovery")
	if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(root, "evidence.json")
	writeRecoveryCoverageInput(t, evidence, []byte(`{"id":"position","kind":"reconcile","order_id":"exit","cumulative_filled":70,"average_price_scaled":990000,"resolved_state":"canceled","observed_position_quantity":30}`))
	if out, err := recoveryCoverageCLI(t, dir, "-request", evidence, "apply"); err != nil || !strings.Contains(out, "open_quantity=30 position_known=true") {
		t.Fatalf("evidence failed: %s, %v", out, err)
	}

	// Both invocations loaded the same last committed result before publishing.
	first, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	second, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	firstPath := filepath.Join(root, "first-close.json")
	secondPath := filepath.Join(root, "second-close.json")
	writeRecoveryCoverageInput(t, firstPath, []byte(`{"id":"first","kind":"close","quantity":30}`))
	writeRecoveryCoverageInput(t, secondPath, []byte(`{"id":"second","kind":"close","quantity":30}`))
	if err := applyPaperRecovery(dir, dir+".evidence", firstPath, first, io.Discard); err != nil {
		t.Fatal(err)
	}
	var staleOutput bytes.Buffer
	if err := applyPaperRecovery(dir, dir+".evidence", secondPath, second, &staleOutput); err == nil || staleOutput.Len() != 0 {
		t.Fatalf("a competing invocation advertised an uncommitted close: %v, %s", err, &staleOutput)
	}

	recovered, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	winner, published := recovered.receipts["first"]
	if !published || winner.Result.Fill == nil || winner.Result.Fill.Delta != 30 || len(recovered.receipts) != 2 ||
		recovered.ledger.Snapshot().OpenQuantity != 0 {
		t.Fatalf("recovery did not use only the published close: %+v", recovered.receipts)
	}
	if out, err := recoveryCoverageCLI(t, dir, "-request", firstPath, "apply"); err != nil ||
		!strings.Contains(out, "receipt_reused=true") || !strings.Contains(out, "open_quantity=0") {
		t.Fatalf("retry did not return the saved close: %s, %v", out, err)
	}
	if out, err := recoveryCoverageCLI(t, dir, "-request", secondPath, "apply"); err == nil ||
		!strings.Contains(out, "close_exceeds_unreserved_position") || !strings.Contains(out, "open_quantity=0") {
		t.Fatalf("retry did not recheck the committed position: %s, %v", out, err)
	}
}

func TestPaperRecoveryRefusesBrokenHistoryBeforePrintingBalance(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sequence  int
		badParent bool
		want      string
	}{
		{"gap", 2, false, "記録が連続していません"},
		{"wrong_predecessor", 1, true, "記録を検証できません"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "recovery")
			if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
				t.Fatal(err)
			}
			history, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
			if err != nil {
				t.Fatal(err)
			}
			parent := history.head
			if tc.badParent {
				parent = strings.Repeat("0", 64)
			}
			_, raw, err := recoveryReceipt(history.ledger, parent, papertrade.RecoveryRequest{
				ID: "repeat", Kind: "repeat_fill", FillEventID: "entry-fill",
			})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, recoveryReceiptName(tc.sequence))
			writeRecoveryCoverageInput(t, path, raw)

			out, err := recoveryCoverageCLI(t, dir, "inspect")
			if err == nil || !strings.Contains(err.Error(), tc.want) || out != "" {
				t.Fatalf("unverified history reported a balance: %q, %v", out, err)
			}
			preserved, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(preserved, raw) {
				t.Fatalf("failed verification changed the receipt: %v", err)
			}
		})
	}
}
