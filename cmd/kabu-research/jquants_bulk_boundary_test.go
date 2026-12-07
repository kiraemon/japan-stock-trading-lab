package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

const bulkImportHeader = "Date,Time,Code,O,H,L,C,Vo,Va\n"

func writeSyntheticBulkImport(t *testing.T, month, rows string) jquantsbulk.Report {
	t.Helper()
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(z, bulkImportHeader+rows); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	raw := compressed.Bytes()
	if err := os.WriteFile("source.csv.gz", raw, 0600); err != nil {
		t.Fatal(err)
	}
	start, err := time.Parse("2006-01", month)
	if err != nil {
		t.Fatal(err)
	}
	at := start.AddDate(0, 1, 0)
	r := jquantsbulk.Report{Version: jquantsbulk.Version, Month: month, Started: at, Captured: at.Add(time.Second), Complete: true,
		Files: []jquantsbulk.File{{Local: "source.csv.gz", Size: int64(len(raw)), SHA256: hash(raw)}}}
	writeS01FixtureJSON(t, "capture.json", r)
	return r
}

func TestBulkImportRequiresExplicitInputAndValidRegularArchive(t *testing.T) {
	t.Chdir(t.TempDir())
	report := writeSyntheticBulkImport(t, "2026-06", "2026-06-22,09:00,00000,100,101,99,100,10,1000\n")
	file := report.Files[0]
	var help bytes.Buffer
	if err := run(t.Context(), []string{"import-jquants-bulk", "-h"}, &help); err != nil || !strings.Contains(help.String(), "with-turnover") {
		t.Fatalf("bulk help unavailable: %s, %v", &help, err)
	}
	invalid := []byte("not a gzip stream")
	if err := os.WriteFile("invalid.csv.gz", invalid, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		archive    jquantsbulk.File
		args       []string
	}{
		{"unknown flag", "flag provided", file, []string{"-unknown"}},
		{"missing argument", "にinputを指定", file, nil},
		{"missing manifest", "通常ファイル", file, []string{"-input", "absent.json"}},
		{"nested location", "保存先/容量", jquantsbulk.File{Local: "nested/source.csv.gz", Size: file.Size}, []string{"-input", "capture.json"}},
		{"zero size", "保存先/容量", jquantsbulk.File{Local: file.Local}, []string{"-input", "capture.json"}},
		{"over archive limit", "保存先/容量", jquantsbulk.File{Local: file.Local, Size: (512 << 20) + 1}, []string{"-input", "capture.json"}},
		{"missing archive", "原gzipを読み込めません", jquantsbulk.File{Local: "absent.csv.gz", Size: file.Size}, []string{"-input", "capture.json"}},
		{"matching hash but invalid gzip", "gzip形式", jquantsbulk.File{Local: "invalid.csv.gz", Size: int64(len(invalid)), SHA256: hash(invalid)}, []string{"-input", "capture.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report.Files[0] = tc.archive
			writeS01FixtureJSON(t, "capture.json", report)
			args := append([]string{"import-jquants-bulk"}, tc.args...)
			var out bytes.Buffer
			err := run(t.Context(), args, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(out.String(), "bulk分足保存:") {
				t.Fatalf("invalid source returned %q, %v", &out, err)
			}
			if _, err := os.Stat("data"); !os.IsNotExist(err) {
				t.Fatalf("invalid input published data: %v", err)
			}
		})
	}
	report.Files[0] = file
	writeS01FixtureJSON(t, "capture.json", report)
	if err := os.WriteFile("data", []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err := run(t.Context(), []string{"import-jquants-bulk", "-input", "capture.json", "-symbols", "0000@1"}, &output)
	if err == nil || !strings.Contains(err.Error(), "保存先を作成できません") || output.Len() != 0 {
		t.Fatalf("failed storage reported success: %q, %v", &output, err)
	}
	if raw, err := os.ReadFile("data"); err != nil || string(raw) != "preserve" {
		t.Fatalf("existing storage obstruction changed: %v", err)
	}
}

func TestBulkImportTurnoverRecordsOnlySelectedExcludedRows(t *testing.T) {
	for _, prefix := range []string{"", "bulk分足保存:", "turnover_contract="} {
		t.Run("output "+prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			report := writeSyntheticBulkImport(t, "2024-11", ""+
				"2024-11-01,15:00,00000,unused,unused,unused,unused,unused,unused\n"+
				"2024-11-01,15:01,00000,unused,unused,unused,unused,unused,unused\n"+
				"2024-11-01,15:00,11110,unused,unused,unused,unused,unused,unused\n"+
				"2024-11-05,09:00,00000,100,102,99,101,10,1000.25\n")
			var out bytes.Buffer
			var writer io.Writer = &out
			if prefix != "" {
				writer = researchOutputFailure{prefix: prefix}
			}
			args := []string{"import-jquants-bulk", "-input", "capture.json", "-symbols", "0000@1", "-with-turnover"}
			err := run(t.Context(), args, writer)
			if prefix == "" {
				if err != nil || !strings.Contains(out.String(), "excluded_selected_symbol_rows=2 / original_gzip_retained=true") {
					t.Fatalf("exclusion count lost in output: %q, %v", &out, err)
				}
			} else if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("terminal failure lost: %v", err)
			}

			files, err := filepath.Glob("data/research/bars-turnover-*.json")
			if err != nil || len(files) != 1 {
				t.Fatalf("expected one saved result: %v, %v", files, err)
			}
			raw, err := os.ReadFile(files[0])
			var bars marketdata.Dataset
			if err != nil || json.Unmarshal(raw, &bars) != nil || bars.Source.SHA256 != report.Files[0].SHA256 ||
				len(bars.ExcludedRows) != 1 || bars.ExcludedRows[0].Rows != 2 ||
				len(bars.Days) != 1 || len(bars.Days[0].Bars) != 1 || bars.Days[0].Bars[0].TurnoverJPY != "4001/4" {
				t.Fatalf("incorrect saved turnover evidence: %+v, %v", bars, err)
			}
			logs, err := filepath.Glob("data/research/research-run-*.json")
			if err != nil || len(logs) != 1 {
				t.Fatalf("execution evidence lost: %v, %v", logs, err)
			}
			if raw, err := os.ReadFile(report.Files[0].Local); err != nil || hash(raw) != report.Files[0].SHA256 {
				t.Fatalf("original gzip changed: %v", err)
			}
		})
	}
}
