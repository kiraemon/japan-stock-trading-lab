package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultResearchRecorderBindsSavedReportAndInput(t *testing.T) {
	t.Chdir(t.TempDir())
	input := []byte("synthetic input bytes")
	sourceSHA := hash([]byte("synthetic original archive"))
	settings := struct {
		Mode string `json:"mode"`
	}{"standalone"}
	reportPath, report, err := save("fabricated-report", map[string]bool{"synthetic": true})
	if err != nil {
		t.Fatal(err)
	}
	path, err := recordRun("fabricated-command", "synthetic.input", input, sourceSHA, reportPath, report, settings)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Command     string          `json:"command"`
		InputFile   string          `json:"input_file"`
		InputSHA    string          `json:"input_sha256"`
		SourceSHA   string          `json:"source_sha256"`
		ReportFile  string          `json:"report_file"`
		ReportSHA   string          `json:"report_sha256"`
		Settings    json.RawMessage `json:"settings"`
		SettingsSHA string          `json:"settings_sha256"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil || manifest.Command != "fabricated-command" ||
		manifest.InputFile != "synthetic.input" || manifest.InputSHA != hash(input) || manifest.SourceSHA != sourceSHA ||
		manifest.ReportFile != filepath.Base(reportPath) || manifest.ReportSHA != hash(report) ||
		string(manifest.Settings) != `{"mode":"standalone"}` || manifest.SettingsSHA != hash(manifest.Settings) {
		t.Fatalf("default recorder lost its inputs or settings: %+v, error=%v", manifest, err)
	}
}

func TestHistoryFeedRejectsZeroCompletionEvenWhenRelativeOrderAllowsIt(t *testing.T) {
	t.Chdir(t.TempDir())
	// Times before the time.Time zero value make a missing finish appear to
	// follow the receipt. The archive feed still requires a known finish.
	const raw = `{"schema_version":1,"environment":"test","symbol":"0000@1","complete":true,"started_at":"0000-06-22T00:01:00Z","history_received_at":"0000-06-22T00:01:30Z","time_and_sales":{"Symbol":"0000","Exchange":"1","TradingPriceCount":1,"TradingPrice":[{"Time":"0000-06-22T00:00:10Z","Price":100,"Volume":10}]}}`
	if err := os.WriteFile("synthetic-history.json", []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := historyFeedCheckWithSaver(t.Context(), &out, "synthetic-history.json", "synthetic-history.json", "0000@1", "test",
		func(string, any) (string, []byte, error) {
			t.Fatal("history without a known finish attempted to publish a report")
			return "", nil, nil
		})
	if err == nil || !strings.Contains(err.Error(), "履歴の完了時刻を確認") || out.Len() != 0 {
		t.Fatalf("unknown finish was treated as verifiable: %q, error=%v", out.String(), err)
	}
}
