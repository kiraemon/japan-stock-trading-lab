package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/prepareorb"
	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestOfficialORBInputsRejectInvalidEvidenceBeforePublishing(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(*orbManifest, *marketdata.Dataset, *jquantsbulk.Report)
	}{
		{"legacy label in normalized plan", "版ごとのCSV/公式カレンダー", func(m *orbManifest, _ *marketdata.Dataset, _ *jquantsbulk.Report) { m.CSVLabel = "start" }},
		{"reference window too short", "直前14営業日の明示", func(m *orbManifest, _ *marketdata.Dataset, _ *jquantsbulk.Report) { m.Previous = m.Previous[1:] }},
		{"calendar source missing", "通常ファイル", func(m *orbManifest, _ *marketdata.Dataset, _ *jquantsbulk.Report) {
			m.CalendarFile = "absent-calendar.json"
		}},
		{"calendar archive incomplete", "完了した公式カレンダー取得記録", func(_ *orbManifest, _ *marketdata.Dataset, c *jquantsbulk.Report) { c.Complete = false }},
		{"calendar archive missing days", "全暦日", func(_ *orbManifest, _ *marketdata.Dataset, c *jquantsbulk.Report) {
			c.Calendar = json.RawMessage(`{"data":[]}`)
		}},
		{"target outside calendar archive", "公式カレンダー内の評価日", func(m *orbManifest, _ *marketdata.Dataset, _ *jquantsbulk.Report) { m.Date = "2026-07-01" }},
		{"normalized source missing", "通常ファイル", func(m *orbManifest, _ *marketdata.Dataset, _ *jquantsbulk.Report) {
			m.Sources[0].BarsJSON = "absent-bars.json"
		}},
		{"normalized data belongs to another symbol", "銘柄/環境/提供元", func(_ *orbManifest, d *marketdata.Dataset, _ *jquantsbulk.Report) { d.Symbol = "0001@1" }},
		{"normalized data has wrong price scale", "分足データの版", func(_ *orbManifest, d *marketdata.Dataset, _ *jquantsbulk.Report) { d.PriceScale = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			manifest, bars, calendar := writeORBV2Fixture(t)
			tc.change(&manifest, &bars, &calendar)
			writeS01FixtureJSON(t, "inputs/orb.json", manifest)
			writeS01FixtureJSON(t, "inputs/bars.json", bars)
			writeS01FixtureJSON(t, "inputs/calendar.json", calendar)
			var output bytes.Buffer
			err := run(t.Context(), []string{"orb-input-check", "-input", "inputs/orb.json"}, &output)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || output.Len() != 0 {
				t.Fatalf("wrong ORB rejection: %q, %v, want %q", &output, err, tc.reason)
			}
			if _, err := os.Stat("data/research"); !os.IsNotExist(err) {
				t.Fatalf("invalid evidence produced a report: %v", err)
			}
		})
	}
}

type researchOutputFailure struct {
	prefix string
}

func (w researchOutputFailure) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte(w.prefix)) {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestOfficialORBOutputFailurePreservesSavedInputsAndReport(t *testing.T) {
	for _, tc := range []struct{ prefix, want string }{
		{"ORB入力:", "ORB入力結果を出力できません"},
		{"入力方針:", "ORB入力方針を出力できません"},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			manifest, _, _ := writeORBV2Fixture(t)
			calendarPath, err := filepath.Abs("inputs/calendar.json")
			if err != nil {
				t.Fatal(err)
			}
			manifest.CalendarFile = calendarPath
			manifest.OpeningPolicy = prepareorb.JQuantsPrefixPolicy
			inputRaw := writeS01FixtureJSON(t, "inputs/orb.json", manifest)
			err = run(t.Context(), []string{"orb-input-check", "-input", "inputs/orb.json"}, researchOutputFailure{tc.prefix})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("lost console error: %v", err)
			}
			reports, err := filepath.Glob("data/research/orb-input-*.json")
			if err != nil || len(reports) != 1 {
				t.Fatalf("report lost on console error: %v, %v", reports, err)
			}
			reportRaw, err := os.ReadFile(reports[0])
			var report orbReport
			if err != nil || json.Unmarshal(reportRaw, &report) != nil ||
				report.ManifestSHA256 != hash(inputRaw) || !report.CalendarAutomaticallyVerified ||
				len(report.Inputs) != 1 || report.Inputs[0].TradingEligible || report.Inputs[0].QualityPromoted ||
				!report.Inputs[0].SourceContractAssumed {
				t.Fatalf("saved report lost its contract: %+v, %v", report, err)
			}
			records, err := filepath.Glob("data/research/research-run-*.json")
			if err != nil || len(records) != 1 {
				t.Fatalf("execution evidence lost on console error: %v, %v", records, err)
			}
		})
	}
}
