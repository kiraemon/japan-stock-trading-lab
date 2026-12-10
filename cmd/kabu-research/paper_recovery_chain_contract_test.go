package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func prepareConfirmedRecovery(t *testing.T) (dir, evidence, request string) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "history")
	evidence = dir + ".evidence"
	request = filepath.Join(root, "request.json")
	if _, err := recoveryCoverageCLI(t, dir, "prepare"); err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, request, []byte(recoveryConfirm30))
	if _, err := recoveryCoverageCLI(t, dir, "-request", request, "apply"); err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, request, []byte(recoveryClose30))
	return dir, evidence, request
}

func TestPaperRecoveryRejectsDuplicateSavedOperationEvenWithLinkedHashes(t *testing.T) {
	dir, evidence, request := prepareConfirmedRecovery(t)
	valid, err := loadPaperRecovery(dir, papertrade.StartRecoveryDemo)
	if err != nil {
		t.Fatal(err)
	}
	originalPath := filepath.Join(dir, recoveryReceiptName(1))
	original, err := os.ReadFile(originalPath)
	if err != nil {
		t.Fatal(err)
	}
	var duplicate paperRecoveryReceipt
	if err := json.Unmarshal(original, &duplicate); err != nil {
		t.Fatal(err)
	}
	duplicate.PreviousSHA256 = hash(original)
	raw, err := json.Marshal(duplicate)
	if err != nil {
		t.Fatal(err)
	}
	writeRecoveryCoverageInput(t, filepath.Join(dir, recoveryReceiptName(2)), raw)
	if err := publishPaperRecoveryEvidence(evidence, valid.sessionID, 2, hash(raw)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"inspect"}, {"-request", request, "apply"}} {
		out, err := recoveryCoverageCLI(t, dir, args...)
		if err == nil || !strings.Contains(err.Error(), "重複ID") || out != "" {
			t.Fatalf("duplicate operation was exposed or replayed: %q, %v", out, err)
		}
	}
	if after, err := os.ReadFile(originalPath); err != nil || !bytes.Equal(after, original) {
		t.Fatalf("original committed operation changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, recoveryReceiptName(3))); !os.IsNotExist(err) {
		t.Fatalf("invalid history produced a new operation: %v", err)
	}
}

func TestPaperRecoveryBoundingDirectoryScansKeepsTheExistingOperations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limit    int
		evidence bool
	}{
		{"history limit", paperRecoveryAttemptLimit + 32, false},
		{"evidence limit", paperRecoveryAttemptLimit + 33, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, evidence, request := prepareConfirmedRecovery(t)
			target := dir
			if tc.evidence {
				target = evidence
			}
			files, err := os.ReadDir(target)
			if err != nil {
				t.Fatal(err)
			}
			for i := len(files); i < tc.limit; i++ {
				writeRecoveryCoverageInput(t, filepath.Join(target, fmt.Sprintf("note-%03d.txt", i)), []byte("synthetic metadata"))
			}
			if out, err := recoveryCoverageCLI(t, dir, "inspect"); err != nil || !strings.Contains(out, "open_quantity=30 position_known=true") {
				t.Fatalf("valid prefix at the limit became unreadable: %q, %v", out, err)
			}
			writeRecoveryCoverageInput(t, filepath.Join(target, "note-overflow.txt"), []byte("one extra file"))
			if tc.evidence {
				assertRecoveryUnverified(t, dir, evidence, request, "evidence_invalid", "30")
			} else {
				for _, args := range [][]string{{"inspect"}, {"-request", request, "apply"}} {
					out, err := recoveryCoverageCLI(t, dir, args...)
					if err == nil || !strings.Contains(err.Error(), "記録数") || out != "" {
						t.Fatalf("oversized history was admitted: %q, %v", out, err)
					}
				}
			}
			if _, err := os.Stat(filepath.Join(dir, recoveryReceiptName(2))); !os.IsNotExist(err) {
				t.Fatalf("directory scanning failure created a new operation: %v", err)
			}
		})
	}
}

func TestPaperRecoveryRefusesNoncanonicalEvidenceHeadFilename(t *testing.T) {
	dir, evidence, request := prepareConfirmedRecovery(t)
	writeRecoveryCoverageInput(t, filepath.Join(evidence, "head-1.json"), []byte("{}"))
	assertRecoveryUnverified(t, dir, evidence, request, "evidence_invalid", "30")
}

func TestPaperRecoveryArgumentsRequireAnOperationAndBoundRequest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unused")
	out, err := recoveryCoverageCLI(t, dir, "-h")
	if err != nil || !strings.Contains(out, "prepare|inspect|apply") {
		t.Fatalf("help unavailable: %q, %v", out, err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "操作と記録フォルダ"},
		{[]string{"-unexpected"}, "flag provided"},
		{[]string{"-request", "unread.json", "prepare"}, "apply のとき"},
		{[]string{"apply"}, "apply のとき"},
		{[]string{"unknown"}, "prepare / inspect / apply"},
	} {
		_, err := recoveryCoverageCLI(t, dir, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("invalid arguments returned %v, want %q", err, tc.want)
		}
	}
	for _, folder := range []string{dir, dir + ".evidence"} {
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Fatalf("argument validation touched the recovery folders: %v", err)
		}
	}
}
