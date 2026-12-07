package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/comparebars"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestOfflineQuoteAuditRequiresOneCleanBoardForTheRequestedMarket(t *testing.T) {
	const endpoint = "/board/0000@1"
	at := time.Date(2026, 6, 22, 0, 1, 0, 0, time.UTC)
	board := syntheticBoard(at, 100)
	good := map[string]any{"endpoint": endpoint, "received_at": at, "data": board}
	for _, tc := range []struct {
		name, environment, want string
		complete                bool
		records                 []map[string]any
	}{
		{"unfinished snapshot", "test", "完了した同環境", false, []map[string]any{good}},
		{"different environment", "production", "完了した同環境", true, []map[string]any{good}},
		{"no matching board", "test", "板記録が一意", true, []map[string]any{{"endpoint": "/board/0000@3"}}},
		{"duplicate matching board", "test", "板記録が一意", true, []map[string]any{good, good}},
		{"matching board recorded an error", "test", "板の取得エラー", true, []map[string]any{{"endpoint": endpoint, "error": "synthetic-provider-details"}}},
		{"matching endpoint mislabeled its board", "test", "板データの銘柄・市場", true, []map[string]any{{"endpoint": endpoint, "received_at": at, "data": json.RawMessage(`{"Symbol":"0000","Exchange":3}`)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeS01FixtureJSON(t, "snapshot.json", map[string]any{
				"schema_version": 1, "environment": tc.environment, "complete": tc.complete, "records": tc.records,
			})
			var out bytes.Buffer
			args := []string{"quote-check", "-input", "snapshot.json", "-symbol", "0000@1", "-environment", "test"}
			err := run(t.Context(), args, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error()+out.String(), "synthetic-provider-details") {
				t.Fatalf("wrong rejection: %q, %v", &out, err)
			}
			if _, err := os.Stat("data/research"); !os.IsNotExist(err) {
				t.Fatalf("a rejected quote audit reached report publication: %v", err)
			}
		})
	}
}

func TestComparisonCLIRecordsBothInputsAndNeverPromotesBarQuality(t *testing.T) {
	for _, consoleFails := range []bool{false, true} {
		name := "report printed"
		if consoleFails {
			name = "console closed after publication"
		}
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			input := backtest.Synthetic(r001.Long)
			reference := backtest.Synthetic(r001.Short)
			inputRaw := writeS01FixtureJSON(t, "input.json", input)
			referenceRaw := writeS01FixtureJSON(t, "reference.json", reference)
			var out bytes.Buffer
			var writer io.Writer = &out
			if consoleFails {
				writer = lostRecoveryOutput{err: io.ErrClosedPipe}
			}
			err := run(t.Context(), []string{"compare-bars", "-input", "input.json", "-reference", "reference.json"}, writer)
			if consoleFails {
				if err == nil || !strings.Contains(err.Error(), "照合結果を出力できません") {
					t.Fatalf("console failure not reported: %v", err)
				}
			} else if err != nil || !strings.Contains(out.String(), "compared=111 / ohlcv_matches=15") || !strings.Contains(out.String(), "quality_promoted=false") {
				t.Fatalf("wrong comparison result: %q, %v", &out, err)
			}
			reportFiles, globErr := filepath.Glob("data/research/bar-comparison-*.json")
			if globErr != nil || len(reportFiles) != 1 {
				t.Fatalf("expected one published report: %v, %v", reportFiles, globErr)
			}
			reportRaw, err := os.ReadFile(reportFiles[0])
			var report comparebars.Report
			if err != nil || json.Unmarshal(reportRaw, &report) != nil ||
				report.QualityPromoted || report.InputSHA256 != input.Source.SHA256 || report.ReferenceSHA256 != reference.Source.SHA256 ||
				len(report.Days) != 1 || report.Days[0].Compared != 111 || report.Days[0].AllMatches != 15 {
				t.Fatalf("wrong saved comparison: %+v, %v", report, err)
			}
			manifestFiles, globErr := filepath.Glob("data/research/research-run-*.json")
			if globErr != nil || len(manifestFiles) != 1 {
				t.Fatalf("expected one comparison manifest: %v, %v", manifestFiles, globErr)
			}
			manifestRaw, err := os.ReadFile(manifestFiles[0])
			var manifest struct {
				Command    string `json:"command"`
				InputSHA   string `json:"input_sha256"`
				ReportSHA  string `json:"report_sha256"`
				ReportFile string `json:"report_file"`
				Settings   struct {
					ReferenceFile   string
					ReferenceSHA256 string
				} `json:"settings"`
			}
			if err != nil || json.Unmarshal(manifestRaw, &manifest) != nil ||
				manifest.Command != "compare-bars" || manifest.InputSHA != hash(inputRaw) ||
				manifest.ReportSHA != hash(reportRaw) || manifest.ReportFile != filepath.Base(reportFiles[0]) ||
				manifest.Settings.ReferenceFile != "reference.json" || manifest.Settings.ReferenceSHA256 != hash(referenceRaw) {
				t.Fatalf("comparison lost input or output provenance: %+v, %v", manifest, err)
			}
		})
	}
}
