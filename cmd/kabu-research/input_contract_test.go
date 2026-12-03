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
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestBuildBarsArchivesRetainSourceFormatAndObservationTime(t *testing.T) {
	for _, tc := range []struct {
		format, sourceFormat, body string
		args                       []string
	}{
		{"history", "kabu-timeandsales", `{"schema_version":1,"environment":"test","symbol":"0000@1","complete":true,"started_at":"2026-06-22T00:01:00Z","history_received_at":"2026-06-22T00:01:00Z","finished_at":"2026-06-22T00:01:01Z","time_and_sales":{"Symbol":"0000","Exchange":1,"TradingPriceCount":1,"TradingPrice":[{"Time":"2026-06-22T00:00:20Z","Price":100,"Volume":10}]}}`, nil},
		{"jquants", "jquants-cli-minute-v1.6.0", `{"version":"jquants-cli-capture-v0.1","provider":"jquants","cli_version":"1.6.0","request_stats":{},"complete":true,"results":[{"code":"0000","from":"2026-06-22","to":"2026-06-22","started_at":"2026-06-22T00:01:00Z","captured_at":"2026-06-22T00:01:00Z","data":[{"Date":"2026-06-22","Time":"09:00","Code":"00000","O":100,"H":100,"L":100,"C":100,"Vo":10,"Va":1000}]}]}`, []string{"-symbol", "0000@1"}},
	} {
		t.Run(tc.format, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("archive.json", []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			args := append([]string{"build-bars", "-input", "archive.json", "-format", tc.format}, tc.args...)
			if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), "days=1 / bars=1 / quality_pending_days=1") {
				t.Fatalf("conversion returned %q, %v", &out, err)
			}
			files, err := filepath.Glob("data/research/bars-*.json")
			if err != nil || len(files) != 1 {
				t.Fatalf("conversion artifacts = %v, %v", files, err)
			}
			raw, err := os.ReadFile(files[0])
			var result marketdata.Dataset
			if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Days) != 1 || len(result.Days[0].Bars) != 1 ||
				result.Source.Format != tc.sourceFormat || result.Source.SHA256 != hash([]byte(tc.body)) ||
				result.Source.ReceivedAt.UTC().Format(time.RFC3339) != "2026-06-22T00:01:00Z" || result.Origin != "observed" {
				t.Fatalf("conversion lost archive provenance: %+v, %v", result, err)
			}
			bar := result.Days[0].Bars[0]
			if bar.Open != 100*marketdata.PriceScale || bar.Volume == nil || *bar.Volume != 10 || len(result.Days[0].Issues) == 0 {
				t.Fatalf("conversion changed the source data or marked it verified: %+v", result.Days[0])
			}
		})
	}
}

func TestResearchInputRejectionDoesNotPublishReports(t *testing.T) {
	t.Chdir(t.TempDir())
	writeS01FixtureJSON(t, "bars.json", backtest.Synthetic(r001.Long))
	reference := backtest.Synthetic(r001.Long)
	reference.Symbol = "9999@1"
	writeS01FixtureJSON(t, "another-symbol.json", reference)
	if err := os.WriteFile("invalid.json", []byte(`{"fixture-private-field":`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		args       []string
	}{
		{"unknown_flag", "flag provided", []string{"build-bars", "-unknown"}},
		{"unexpected_arg", "不要な引数", []string{"build-bars", "extra"}},
		{"invalid_variant", "variantはAまたはB", []string{"backtest", "-variant", "invalid"}},
		{"quote_reference_override", "スナップショットのinputだけ", []string{"quote-check", "-reference", "bars.json"}},
		{"no_source", "入力ファイルを指定", []string{"build-bars"}},
		{"missing_source", "通常ファイル", []string{"build-bars", "-input", "absent.json"}},
		{"unknown_format", "formatはhistory/csv/jquants", []string{"build-bars", "-input", "bars.json", "-format", "invalid"}},
		{"wrong_jquants_environment", "CSV指定を受け付けません", []string{"build-bars", "-input", "bars.json", "-format", "jquants", "-environment", "test"}},
		{"wrong_history_schema", "完了した履歴アーカイブ", []string{"build-bars", "-input", "bars.json", "-format", "history"}},
		{"invalid_source_json", "分足JSONを読み取れません", []string{"backtest", "-input", "invalid.json"}},
		{"comparison_needs_reference", "照合先の分足JSON", []string{"compare-bars", "-input", "bars.json"}},
		{"reference_missing", "通常ファイル", []string{"compare-bars", "-input", "bars.json", "-reference", "absent.json"}},
		{"reference_json_invalid", "照合先の分足JSONを読み取れません", []string{"compare-bars", "-input", "bars.json", "-reference", "invalid.json"}},
		{"reference_identity_mismatch", "データ種別が一致しません", []string{"compare-bars", "-input", "bars.json", "-reference", "another-symbol.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run(t.Context(), tc.args, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error()+out.String(), "fixture-private-field") {
				t.Fatalf("invalid input returned %q, %v (want %s)", &out, err, tc.want)
			}
			if _, err := os.Stat("data/research"); !os.IsNotExist(err) {
				t.Fatalf("invalid input reached report publication: %v", err)
			}
		})
	}
}

func TestResearchArtifactKeepsExistingBytesWhenContentHashConflicts(t *testing.T) {
	t.Chdir(t.TempDir())
	value := struct {
		Fixture bool `json:"fixture"`
	}{true}
	path, raw, err := saveContentAddressed("fixture", value)
	if err != nil || filepath.Base(path) != "fixture-"+hash(raw)+".json" {
		t.Fatalf("unexpected content-addressed file: %q, %v", path, err)
	}
	changed := []byte(`{"fixture":false}`)
	if err := os.WriteFile(path, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if saved, _, err := saveContentAddressed("fixture", value); saved != "" || err == nil || !strings.Contains(err.Error(), "保存済み研究データのhash") {
		t.Fatalf("conflicting content-addressed file returned %q, %v", saved, err)
	}
	if existing, err := os.ReadFile(path); err != nil || !bytes.Equal(existing, changed) {
		t.Fatalf("mismatched artifact was overwritten: %v", err)
	}
}

func TestBuildBarsKeepsReportIfConsoleOutputFails(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("bars.csv", []byte("date,time,open,high,low,close,volume\n2026-06-22,09:00,100,101,99,100,10\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"build-bars", "-format", "csv", "-input", "bars.csv", "-symbol", "0000@1", "-csv-label", "start", "-captured-at", "2026-06-22T09:01:00+09:00"}
	if err := run(t.Context(), args, lostRecoveryOutput{err: io.ErrClosedPipe}); err == nil || !strings.Contains(err.Error(), "変換結果を出力できません") {
		t.Fatalf("console failure was not reported: %v", err)
	}
	for _, pattern := range []string{"bars-*.json", "research-run-*.json"} {
		files, err := filepath.Glob(filepath.Join("data", "research", pattern))
		if err != nil || len(files) != 1 {
			t.Fatalf("console failure changed saved evidence %s: %v, %v", pattern, files, err)
		}
	}
}
