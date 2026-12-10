package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func writeFabricatedBars(t *testing.T, path, symbol string) []byte {
	t.Helper()
	dataset := backtest.Synthetic(r001.Long)
	dataset.Symbol = symbol
	raw, err := json.Marshal(dataset)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestBarComparisonRejectsUnreadableOrIncompatibleReference(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"missing", "通常ファイル"},
		{"malformed", "照合先の分足JSON"},
		{"different symbol", "照合する銘柄・市場・環境・データ種別が一致しません"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			input := writeFabricatedBars(t, "input.json", "0000@1")
			switch tc.name {
			case "malformed":
				if err := os.WriteFile("reference.json", []byte(`{"truncated"`), 0600); err != nil {
					t.Fatal(err)
				}
			case "different symbol":
				writeFabricatedBars(t, "reference.json", "0001@1")
			}
			var out bytes.Buffer
			err := run(t.Context(), []string{"compare-bars", "-input", "input.json", "-reference", "reference.json"}, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
				t.Fatalf("rejected comparison produced output: %q, %v", out.String(), err)
			}
			if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected comparison created artifacts: %v", err)
			}
			if got, err := os.ReadFile("input.json"); err != nil || !bytes.Equal(got, input) {
				t.Fatalf("comparison changed its input: %v", err)
			}
		})
	}
}

func TestResearchCommandsRejectBlockedResultStorage(t *testing.T) {
	for _, args := range [][]string{
		{"demo"},
		{"backtest", "-input", "input.json"},
		{"compare-bars", "-input", "input.json", "-reference", "input.json"},
		{"build-bars", "-format", "csv", "-input", "input.csv", "-symbol", "0000@1", "-csv-label", "start", "-captured-at", "2026-10-14T16:00:00+09:00"},
	} {
		t.Run(args[0], func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeFabricatedBars(t, "input.json", "0000@1")
			if err := os.WriteFile("input.csv", []byte("date,time,open,high,low,close,volume\n2026-10-14,09:00,100,101,99,100,100\n"), 0600); err != nil {
				t.Fatal(err)
			}
			original := []byte("preserved")
			if err := os.WriteFile("data", original, 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "研究保存先") || out.Len() != 0 {
				t.Fatalf("unsaved result was reported: %q, %v", out.String(), err)
			}
			if got, err := os.ReadFile("data"); err != nil || !bytes.Equal(got, original) {
				t.Fatalf("failed save changed the occupying file: %q, %v", got, err)
			}
		})
	}
}

func TestSavedResearchResultsSurviveTerminalWriteFailure(t *testing.T) {
	for _, tc := range []struct{ command, prefix, artifact, errorText string }{
		{"backtest", "研究結果:", "backtest", "研究結果を出力できません"},
		{"compare-bars", "分足照合:", "bar-comparison", "照合結果を出力できません"},
		{"compare-bars", "保存:", "bar-comparison", ""},
	} {
		t.Run(tc.command+tc.prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			input := writeFabricatedBars(t, "input.json", "0000@1")
			args := []string{tc.command, "-input", "input.json"}
			if tc.command == "compare-bars" {
				args = append(args, "-reference", "input.json")
			}
			err := run(t.Context(), args, researchOutputFailure{prefix: tc.prefix})
			if err == nil || tc.errorText != "" && err.Error() != tc.errorText ||
				tc.errorText == "" && !errors.Is(err, io.ErrClosedPipe) {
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
			var record struct {
				InputHash  string `json:"input_sha256"`
				ReportHash string `json:"report_sha256"`
			}
			report := read(tc.artifact)
			if err := json.Unmarshal(read("research-run"), &record); err != nil || !json.Valid(report) ||
				record.InputHash != hash(input) || record.ReportHash != hash(report) {
				t.Fatalf("output failure broke saved provenance: %v", err)
			}
		})
	}
}
