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
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streambars"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streamsignals"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestHistoryFeedFailsBeforePublishingAnIncompleteAudit(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"canceled", "履歴分足検査を中断"},
		{"missing reference", "通常ファイル"},
		{"incomplete reference", "完了した履歴アーカイブ"},
		{"invalid symbol", "日付・銘柄・環境"},
		{"blocked save", "研究保存先"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			at := marketdata.Clock("2026-10-16", 9, 1).Add(streambars.CloseLag)
			input := historyFeedFixture(t, "first.json", at)
			reference := historyFeedFixture(t, "second.json", at.Add(time.Minute))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			refPath, symbol := "second.json", "7203@1"
			switch tc.name {
			case "canceled":
				cancel()
			case "missing reference":
				refPath = "missing.json"
			case "incomplete reference":
				reference = []byte(`{"schema_version":1,"complete":false}`)
				if err := os.WriteFile(refPath, reference, 0600); err != nil {
					t.Fatal(err)
				}
			case "invalid symbol":
				symbol = "invalid"
			case "blocked save":
				if err := os.WriteFile("data", []byte("preserved"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			err := historyFeedCheck(ctx, &out, "first.json", refPath, symbol, "production")
			if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
				t.Fatalf("failed audit produced a result: %q, %v", out.String(), err)
			}
			if _, err := os.Stat(filepath.Join("data", "research")); err == nil {
				t.Fatal("failed audit created a research directory")
			}
			if got, err := os.ReadFile("first.json"); err != nil || !bytes.Equal(got, input) {
				t.Fatalf("failed audit changed its first archive: %v", err)
			}
			if got, err := os.ReadFile("second.json"); err != nil || !bytes.Equal(got, reference) {
				t.Fatalf("failed audit changed its reference archive: %v", err)
			}
		})
	}
}

func TestHistoryFeedOutputFailurePreservesHashBoundAudit(t *testing.T) {
	t.Chdir(t.TempDir())
	at := marketdata.Clock("2026-10-16", 9, 1).Add(streambars.CloseLag)
	first := historyFeedFixture(t, "first.json", at)
	second := historyFeedFixture(t, "second.json", at.Add(time.Minute))
	args := []string{"history-feed-check", "-input", "first.json", "-reference", "second.json", "-symbol", "7203@1"}
	if err := run(t.Context(), args, researchOutputFailure{prefix: "履歴分足検査:"}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("output failure was not propagated: %v", err)
	}
	read := func(prefix string) []byte {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("expected one %s file: %v, %v", prefix, paths, err)
		}
		raw, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var m struct {
		InputSHA  string `json:"input_sha256"`
		ReportSHA string `json:"report_sha256"`
		Settings  struct {
			ReferenceSHA256 string
		} `json:"settings"`
	}
	report, record := read("history-minute-audit"), read("research-run")
	if err := json.Unmarshal(record, &m); err != nil || !json.Valid(report) ||
		m.InputSHA != hash(first) || m.Settings.ReferenceSHA256 != hash(second) || m.ReportSHA != hash(report) {
		t.Fatalf("saved audit did not bind the report and both archives: %v", err)
	}
}

func historyFeedFixture(t *testing.T, path string, received time.Time) []byte {
	t.Helper()
	rows := []any{}
	for i := 0; i < 2; i++ {
		rows = append(rows, map[string]any{"Time": marketdata.Clock("2026-10-16", 9, i), "Price": 100, "Volume": 10})
	}
	raw, _ := json.Marshal(map[string]any{"schema_version": 1, "environment": "production", "symbol": "7203@1", "complete": true, "started_at": received, "history_received_at": received, "finished_at": received, "time_and_sales": map[string]any{"Symbol": "7203", "Exchange": 1, "TradingPriceCount": 2, "TradingPrice": rows}})
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHistoryFeedCLIReplaysRawResponsesWithoutPromotion(t *testing.T) {
	t.Chdir(t.TempDir())
	at := marketdata.Clock("2026-10-16", 9, 1).Add(streambars.CloseLag)
	first := historyFeedFixture(t, "first.json", at)
	second := historyFeedFixture(t, "second.json", at.Add(time.Minute))
	args := []string{"history-feed-check", "-input", "first.json", "-reference", "second.json", "-symbol", "7203@1"}
	for i := 0; i < 2; i++ {
		var out bytes.Buffer
		if err := run(context.Background(), args, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "candidates=2 / late=0 / halted=false") || !strings.Contains(out.String(), "forward_test=false / live_ready=false / execution_included=false") {
			t.Fatal("audit scope", out.String())
		}
	}
	files, _ := filepath.Glob("data/research/history-minute-audit-*.json")
	if len(files) != 2 {
		t.Fatal("report count")
	}
	a, _ := os.ReadFile(files[0])
	b, _ := os.ReadFile(files[1])
	if !bytes.Equal(a, b) {
		t.Fatal("audit replay not deterministic")
	}
	var report struct {
		ClockModel string `json:"clock_model"`
		Frames     []struct {
			SHA256  string             `json:"source_sha256"`
			Outcome streambars.Outcome `json:"outcome"`
		} `json:"frames"`
		Final streambars.State `json:"final"`
	}
	if json.Unmarshal(a, &report) != nil || report.ClockModel != "archive_finished_at_replay_not_live" || report.Final.LiveReady || report.Frames[0].SHA256 != hash(first) || report.Frames[1].SHA256 != hash(second) || report.Frames[1].Outcome.Duplicates != 1 {
		t.Fatal("provenance or overlap")
	}
	c := report.Frames[0].Outcome.Candidates[0]
	if c.StrategyEligible || *c.Bar.Volume != 10 || len(c.Issues) < 5 {
		t.Fatal("quality cleared or quantity duplicated")
	}
	evaluator, err := r001.NewScanner("2026-10-16", r001.Long, r001.A)
	if err != nil {
		t.Fatal(err)
	}
	feed, err := streamsignals.New(streamsignals.Config{Date: "2026-10-16", Symbol: "7203@1", Origin: "observed", Direction: r001.Long, Variant: r001.A}, r001.VersionFor(r001.Long, r001.A), evaluator)
	if err != nil {
		t.Fatal(err)
	}
	if rejected := feed.Offer(at, streamsignals.Observation{ReceivedAt: at, Bar: c.Bar}); rejected.Accepted || rejected.Reason != "observed_source_validation_pending" {
		t.Fatal("observed strategy boundary relaxed", rejected)
	}
	manifests, _ := filepath.Glob("data/research/research-run-*.json")
	if len(manifests) != 2 {
		t.Fatal("manifest count")
	}
	for _, path := range manifests {
		raw, _ := os.ReadFile(path)
		var m struct {
			InputSHA  string `json:"input_sha256"`
			ReportSHA string `json:"report_sha256"`
			Settings  struct {
				ReferenceSHA256 string
			} `json:"settings"`
		}
		if json.Unmarshal(raw, &m) != nil || m.InputSHA != hash(first) || m.ReportSHA != hash(a) || m.Settings.ReferenceSHA256 != hash(second) {
			t.Fatal("input/output/reference hash")
		}
	}
	for path, original := range map[string][]byte{"first.json": first, "second.json": second} {
		raw, _ := os.ReadFile(path)
		if !bytes.Equal(raw, original) {
			t.Fatal("source overwritten")
		}
	}
}

func TestHistoryFeedCLIRefusesReorderingAndClockOverride(t *testing.T) {
	t.Chdir(t.TempDir())
	at := marketdata.Clock("2026-10-16", 9, 1).Add(streambars.CloseLag)
	historyFeedFixture(t, "early.json", at)
	historyFeedFixture(t, "late.json", at.Add(time.Minute))
	var out bytes.Buffer
	args := []string{"history-feed-check", "-input", "late.json", "-reference", "early.json", "-symbol", "7203@1"}
	if err := run(context.Background(), args, &out); err != nil || !strings.Contains(out.String(), "halted=true / reason=observation_clock_reversed_or_invalid") {
		t.Fatal("frames silently sorted", out.String(), err)
	}
	for _, args := range [][]string{
		{"history-feed-check"},
		{"history-feed-check", "-input", "early.json", "-reference", "late.json", "-symbol", "7203@1", "-captured-at", at.Format(time.RFC3339)},
		{"history-feed-check", "-input", "early.json", "-reference", "late.json", "-symbol", "7203@1", "-csv-label", "start"},
	} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err == nil {
			t.Fatal("invalid/override settings accepted")
		}
	}
}
