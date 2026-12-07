package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func writeAuditSnapshot(t *testing.T, marketAt, receivedAt time.Time, quantity int64) {
	t.Helper()
	writeS01FixtureJSON(t, "snapshot.json", map[string]any{
		"schema_version": 1, "environment": "test", "complete": true,
		"records": []any{map[string]any{
			"endpoint": "/board/0000@1", "received_at": receivedAt,
			"data": syntheticBoard(marketAt, quantity),
		}},
	})
}

func TestQuoteAuditReportsFreshnessUsingExchangeAndReceiptTimes(t *testing.T) {
	maxAge := papertrade.SyntheticQuoteMaxAge
	for _, tc := range []struct {
		name                    string
		marketTime, receiptTime time.Duration
		quantity                int64
		fresh                   bool
	}{
		{"exact limit", -maxAge, 0, 100, true},
		{"old exchange time despite fresh receipt", -maxAge - time.Nanosecond, 0, 100, false},
		{"future receipt", 0, time.Nanosecond, 100, false},
		{"recent quote with unavailable quantity", 0, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				now := time.Now().UTC()
				writeAuditSnapshot(t, now.Add(tc.marketTime), now.Add(tc.receiptTime), tc.quantity)
				var out bytes.Buffer
				if err := run(t.Context(), []string{"quote-check", "-input", "snapshot.json", "-symbol", "0000@1", "-environment", "test"}, &out); err != nil {
					t.Fatal(err)
				}
				files, err := filepath.Glob("data/research/quote-audit-*.json")
				if err != nil || len(files) != 1 {
					t.Fatalf("audit file count = %d, err = %v", len(files), err)
				}
				raw, err := os.ReadFile(files[0])
				var audit struct {
					ObservedAt time.Time        `json:"observed_at"`
					Quote      marketdata.Quote `json:"quote"`
					Fresh      bool             `json:"fresh_at_audit"`
					Execution  bool             `json:"execution_included"`
				}
				if err != nil || json.Unmarshal(raw, &audit) != nil || audit.Fresh != tc.fresh || audit.Execution ||
					audit.Quote.Origin != "observed" || !audit.ObservedAt.Equal(now) ||
					!audit.Quote.ReceivedAt.Equal(now.Add(tc.receiptTime)) ||
					!audit.Quote.Bid.Time.Equal(now.Add(tc.marketTime)) || !audit.Quote.Ask.Time.Equal(now.Add(tc.marketTime)) {
					t.Fatalf("unexpected audit: %+v, err = %v", audit, err)
				}
			})
		})
	}
}

func TestQuoteCommandsRejectUnavailableInputsOrStorage(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := quoteCheck(ctx, io.Discard, "missing.json", "0000@1", "test"); err == nil || !strings.Contains(err.Error(), "中断") {
		t.Fatalf("audit continued after cancellation: %v", err)
	}
	if err := quoteDemo(ctx, io.Discard, r001.Long); err == nil || !strings.Contains(err.Error(), "中断") {
		t.Fatalf("demo continued after cancellation: %v", err)
	}
	for _, tc := range []struct{ input, symbol, reason string }{
		{"", "0000@1", "inputとsymbol"},
		{"missing.json", "0000@1", "通常ファイル"},
	} {
		if err := quoteCheck(t.Context(), io.Discard, tc.input, tc.symbol, "test"); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("incorrect rejection for %q: %v", tc.input, err)
		}
	}
	if _, err := os.Stat("data"); !os.IsNotExist(err) {
		t.Fatalf("a rejected operation published files: %v", err)
	}

	now := time.Now().UTC()
	writeAuditSnapshot(t, now, now, 100)
	if err := os.WriteFile("data", []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, args := range [][]string{
		{"quote-check", "-input", "snapshot.json", "-symbol", "0000@1", "-environment", "test"},
		{"quote-demo"},
	} {
		if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "保存先を作成できません") || out.Len() != 0 {
			t.Fatalf("%s reported success without saving: %q, %v", args[0], &out, err)
		}
	}
	if raw, err := os.ReadFile("data"); err != nil || string(raw) != "preserve" {
		t.Fatalf("obstruction changed: %q, %v", raw, err)
	}
}

func TestQuoteDemoPropagatesOutputFailuresWithCompleteArtifacts(t *testing.T) {
	for _, prefix := range []string{"新気配の仮想約定:", "step=", "clean_finish="} {
		t.Run(prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := run(t.Context(), []string{"quote-demo"}, researchOutputFailure{prefix: prefix}); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("output error was discarded: %v", err)
			}
			dir := filepath.Join("data", "research")
			for _, kind := range []string{"synthetic-quote-events", "quote-simulation", "research-run"} {
				files, err := filepath.Glob(filepath.Join(dir, kind+"-*.json"))
				if err != nil || len(files) != 1 {
					t.Fatalf("%s files = %d, err = %v", kind, len(files), err)
				}
				raw, err := os.ReadFile(files[0])
				if err != nil || !json.Valid(raw) {
					t.Fatalf("%s artifact is unreadable or incomplete: %v", kind, err)
				}
			}
		})
	}
}
