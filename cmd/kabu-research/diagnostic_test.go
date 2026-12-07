package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func diagnosticFixture(t *testing.T) ([]string, []byte, []byte) {
	t.Helper()
	t.Chdir(t.TempDir())
	var csv strings.Builder
	csv.WriteString("日付,始値,高値,安値,終値,売買高\r\n")
	rows := []map[string]any{}
	d := backtest.Synthetic(r001.Long)
	for _, b := range d.Days[0].Bars {
		fmt.Fprintf(&csv, "%s,%d,%d,%d,%d,400\r\n", b.Start.Format("2006/01/02 15:04:05"), b.Open/10000, b.High/10000, b.Low/10000, b.Close/10000)
		for i, p := range []int64{b.Open, b.High, b.Low, b.Close} {
			rows = append(rows, map[string]any{"Time": b.Start.Add(time.Duration(i*15) * time.Second), "Price": p / 10000, "Volume": 100})
		}
	}
	at := d.Source.ReceivedAt
	history, _ := json.Marshal(map[string]any{"schema_version": 1, "environment": "test", "symbol": "0000@1", "complete": true, "started_at": at, "history_received_at": at, "finished_at": at, "time_and_sales": map[string]any{"Symbol": "0000", "Exchange": 1, "TradingPriceCount": len(rows), "TradingPrice": rows}})
	if os.WriteFile("chart.csv", []byte(csv.String()), 0600) != nil || os.WriteFile("ticks.json", history, 0600) != nil {
		t.Fatal("fixture write")
	}
	args := []string{"diagnose", "-input", "chart.csv", "-reference", "ticks.json", "-symbol", "0000@1", "-environment", "test", "-csv-label", "start", "-captured-at", at.Format(time.RFC3339), "-direction", "long"}
	return args, []byte(csv.String()), history
}

func TestDiagnosticRawInputsReplayAndBothSourceHashes(t *testing.T) {
	args, csv, history := diagnosticFixture(t)
	for i := 0; i < 2; i++ {
		var out bytes.Buffer
		if err := run(context.Background(), args, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "scope=crosschecked_price_pattern_diagnostic") || !strings.Contains(out.String(), "crosschecked=111/111 / eligible=true") || !strings.Contains(out.String(), "trades=1") {
			t.Fatal("diagnostic output missing scope/evidence")
		}
	}
	files, _ := filepath.Glob("data/research/diagnostic-*.json")
	if len(files) != 2 {
		t.Fatal("replay overwrote report")
	}
	a, _ := os.ReadFile(files[0])
	b, _ := os.ReadFile(files[1])
	if !bytes.Equal(a, b) {
		t.Fatal("same raw inputs changed results")
	}
	manifests, _ := filepath.Glob("data/research/research-run-*.json")
	for _, f := range manifests {
		raw, _ := os.ReadFile(f)
		var m struct {
			InputSHA  string                           `json:"input_sha256"`
			ReportSHA string                           `json:"report_sha256"`
			Settings  struct{ ReferenceSHA256 string } `json:"settings"`
		}
		if json.Unmarshal(raw, &m) != nil || m.InputSHA != hash(csv) || m.Settings.ReferenceSHA256 != hash(history) || m.ReportSHA != hash(a) {
			t.Fatal("two raw sources or output not traceable")
		}
	}
	// A generic normalized input must not be accepted as a broker source.
	args[slices.Index(args, "-input")+1] = files[0]
	if err := run(context.Background(), args, &bytes.Buffer{}); err == nil {
		t.Fatal("diagnostic JSON input passed as raw CSV")
	}
}

func TestDiagnosticRejectsUnverifiableInputsBeforePublishing(t *testing.T) {
	for _, tc := range []struct {
		name, flag, value, reason string
	}{
		{"missing source", "-input", "", "元CSV"},
		{"undated source", "-captured-at", "not-a-timestamp", "RFC3339"},
		{"CSV path absent", "-input", "missing.csv", "通常ファイル"},
		{"reference path absent", "-reference", "missing.json", "通常ファイル"},
		{"reference has wrong format", "-reference", "chart.csv", "履歴アーカイブの形式"},
		{"sources belong to different symbols", "-symbol", "1111@1", "同銘柄"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, _, _ := diagnosticFixture(t)
			args[slices.Index(args, tc.flag)+1] = tc.value
			var output bytes.Buffer
			err := run(t.Context(), args, &output)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || output.Len() != 0 {
				t.Fatalf("unverifiable input yielded a result: %q, %v", output.String(), err)
			}
			if _, err := os.Stat(filepath.Join("data", "research")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected diagnosis created output: %v", err)
			}
		})
	}
}

func TestDiagnosticKeepsValidatedArtifactsWhenOutputCloses(t *testing.T) {
	for _, prefix := range []string{"研究診断:", "date=", "round_trip_bps=", "保存:"} {
		t.Run(prefix, func(t *testing.T) {
			args, csv, history := diagnosticFixture(t)
			err := run(t.Context(), args, researchOutputFailure{prefix: prefix})
			if err == nil || prefix == "保存:" && !errors.Is(err, io.ErrClosedPipe) ||
				prefix != "保存:" && err.Error() != "診断結果を出力できません" {
				t.Fatalf("output error did not propagate: %v", err)
			}
			reports, _ := filepath.Glob("data/research/diagnostic-*.json")
			manifests, _ := filepath.Glob("data/research/research-run-*.json")
			if len(reports) != 1 || len(manifests) != 1 {
				t.Fatalf("output failure left report and manifest counts %d and %d", len(reports), len(manifests))
			}
			report, err := os.ReadFile(reports[0])
			if err != nil || !json.Valid(report) {
				t.Fatalf("saved diagnostic report was unreadable: %v", err)
			}
			record, err := os.ReadFile(manifests[0])
			var m struct {
				InputSHA  string                           `json:"input_sha256"`
				ReportSHA string                           `json:"report_sha256"`
				Settings  struct{ ReferenceSHA256 string } `json:"settings"`
			}
			if err != nil || json.Unmarshal(record, &m) != nil || m.InputSHA != hash(csv) ||
				m.Settings.ReferenceSHA256 != hash(history) || m.ReportSHA != hash(report) {
				t.Fatalf("saved diagnostic provenance did not match its artifacts: %v", err)
			}
		})
	}
}
