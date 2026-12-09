package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestPaperRecoveryTempFailureKeepsPriorReceiptAndNoNewLink(t *testing.T) {
	for _, stage := range []string{"write", "sync", "close"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			prior := recoveryReceiptName(1)
			const priorBody = "synthetic prior receipt"
			if err := publishPaperRecoveryFile(dir, prior, []byte(priorBody)); err != nil {
				t.Fatal(err)
			}
			var file *failingResearchTempFile
			err := publishPaperRecoveryFileWithTemp(dir, recoveryReceiptName(2), []byte("synthetic new receipt"),
				func(dir, pattern string) (researchTempFile, error) {
					f, err := os.CreateTemp(dir, pattern)
					if err != nil {
						return nil, err
					}
					file = &failingResearchTempFile{File: f, stage: stage}
					return file, nil
				})
			if err == nil || err.Error() != "復旧記録を同期できません" || file == nil ||
				!slices.Equal(file.calls, []string{"write", "sync", "close"}) {
				t.Fatalf("failed %s was not reported before publication: %v", stage, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != prior {
				t.Fatalf("failed publication left a temporary file or created a receipt: %v, %v", entries, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, prior))
			if err != nil || string(raw) != priorBody {
				t.Fatalf("pre-existing receipt changed: %q, %v", raw, err)
			}
		})
	}
}

func TestRecoveryReceiptDoesNotEncodeRejectedRequestOrInvalidCheckpoint(t *testing.T) {
	s, err := papertrade.StartRecoveryDemo()
	if err != nil {
		t.Fatal(err)
	}
	got, raw, err := recoveryReceipt(s, "synthetic-head", papertrade.RecoveryRequest{ID: "valid-id", Kind: "unknown"})
	assertNoRecoveryReceipt(t, got, raw, err, "復旧操作は")

	// A synthetic stop carrying a UTC offset outside the JSON time format
	// cannot be checkpointed. The receipt must not carry a digest of empty bytes.
	s, err = papertrade.New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	invalid := time.Date(2026, 6, 22, 9, 0, 0, 0, time.FixedZone("fixture", 24*60*60))
	if out := s.Apply(papertrade.Event{ID: "stop", Kind: "stop", At: invalid}); !out.Accepted {
		t.Fatalf("synthetic checkpoint fixture was not recorded: %+v", out)
	}
	got, raw, err = recoveryReceipt(s, "synthetic-head", papertrade.RecoveryRequest{
		ID: "check", Kind: "repeat_fill", FillEventID: "missing",
	})
	assertNoRecoveryReceipt(t, got, raw, err, "合成台帳の状態を保存できません")
}

func assertNoRecoveryReceipt(t *testing.T, receipt paperRecoveryReceipt, raw []byte, err error, reason string) {
	t.Helper()
	if receipt != (paperRecoveryReceipt{}) || raw != nil || err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("invalid receipt was produced: %+v, %q, %v, want %q", receipt, raw, err, reason)
	}
}
