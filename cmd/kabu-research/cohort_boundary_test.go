package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCohortRejectsUnusableOrMismatchedSourcesBeforePublishing(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(*testing.T, *cohortManifest)
		corrupt      bool
	}{
		{"invalid manifest", "比較manifestの版", nil, true},
		{"missing chart", "通常ファイル", func(_ *testing.T, m *cohortManifest) { m.Sources[0].CSV = "missing.csv" }, false},
		{"missing history", "通常ファイル", func(_ *testing.T, m *cohortManifest) { m.Sources[0].History = "missing.json" }, false},
		{"chart lacks required columns", "CSVの必要列", func(t *testing.T, _ *cohortManifest) {
			if err := os.WriteFile("inputs/chart.csv", []byte("synthetic malformed chart"), 0600); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"invalid history", "完了した履歴アーカイブ", func(t *testing.T, _ *cohortManifest) {
			writeS01FixtureJSON(t, "inputs/history.json", []string{"synthetic malformed history"})
		}, false},
		{"different symbol", "manifestと履歴の銘柄/環境", func(_ *testing.T, m *cohortManifest) { m.Sources[0].Symbol = "0001@1" }, false},
		{"different environment", "manifestと履歴の銘柄/環境", func(_ *testing.T, m *cohortManifest) { m.Environment = "production" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := writeCohortFixture(t)
			if tc.change != nil {
				tc.change(t, &m)
			}
			file := "inputs/cohort.json"
			if tc.corrupt {
				writeS01FixtureJSON(t, file, []string{"synthetic malformed manifest"})
			} else {
				writeS01FixtureJSON(t, file, m)
			}
			var out bytes.Buffer
			err := run(t.Context(), []string{"cohort-check", "-input", file}, &out)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || out.Len() != 0 ||
				strings.Contains(err.Error(), "synthetic malformed") {
				t.Fatalf("wrong rejection: %q, %v, want %q", &out, err, tc.reason)
			}
			if _, err := os.Stat("data"); !os.IsNotExist(err) {
				t.Fatalf("invalid cohort produced artifacts: %v", err)
			}
		})
	}
}

func TestCohortStopsBeforeReadingSourcesWhenContextIsCanceled(t *testing.T) {
	t.Chdir(t.TempDir())
	m := writeCohortFixture(t)
	m.Sources[0].CSV = "missing.csv"
	writeS01FixtureJSON(t, "inputs/cohort.json", m)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	err := runCohort(ctx, []string{"-input", "inputs/cohort.json"}, &out)
	if err == nil || !strings.Contains(err.Error(), "戦略比較を中断") || out.Len() != 0 {
		t.Fatalf("canceled cohort touched its source: %q, %v", &out, err)
	}
}

func TestCohortBlockedPublicationDoesNotPresentResults(t *testing.T) {
	t.Chdir(t.TempDir())
	m := writeCohortFixture(t)
	writeS01FixtureJSON(t, "inputs/cohort.json", m)
	if err := os.WriteFile("data", []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(t.Context(), []string{"cohort-check", "-input", "inputs/cohort.json"}, &out)
	if err == nil || !strings.Contains(err.Error(), "保存先を作成できません") || out.Len() != 0 {
		t.Fatalf("failed publication reported a result: %q, %v", &out, err)
	}
	if raw, err := os.ReadFile("data"); err != nil || string(raw) != "preserve" {
		t.Fatalf("existing file changed: %v", err)
	}
}

func TestCohortOutputFailureKeepsReportAndSourceProvenance(t *testing.T) {
	for _, prefix := range []string{"固定戦略比較:", "variant="} {
		t.Run(prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := writeCohortFixture(t)
			chart, err := filepath.Abs("inputs/chart.csv")
			if err != nil {
				t.Fatal(err)
			}
			m.Sources[0].CSV = chart
			manifest := writeS01FixtureJSON(t, "inputs/cohort.json", m)
			csvRaw, err := os.ReadFile(chart)
			if err != nil {
				t.Fatal(err)
			}
			historyRaw, err := os.ReadFile("inputs/history.json")
			if err != nil {
				t.Fatal(err)
			}
			err = run(t.Context(), []string{"cohort-check", "-input", "inputs/cohort.json"}, researchOutputFailure{prefix: prefix})
			if err == nil || !strings.Contains(err.Error(), "研究結果を出力できません") {
				t.Fatalf("terminal failure lost: %v", err)
			}
			files, err := filepath.Glob("data/research/cohort-review-*.json")
			if err != nil || len(files) != 1 {
				t.Fatalf("saved review missing: %v, %v", files, err)
			}
			raw, err := os.ReadFile(files[0])
			var report cohortReport
			if err != nil || json.Unmarshal(raw, &report) != nil || report.ManifestSHA256 != hash(manifest) ||
				len(report.Sources) != 1 || report.Sources[0].CSVFile != filepath.Base(chart) ||
				report.Sources[0].CSVSHA256 != hash(csvRaw) || report.Sources[0].HistorySHA256 != hash(historyRaw) ||
				len(report.Diagnostics) != 4 || report.Summary.UnseenHoldout {
				t.Fatalf("saved comparison lost its input evidence: %+v, %v", report, err)
			}
			records, err := filepath.Glob("data/research/research-run-*.json")
			if err != nil || len(records) != 1 {
				t.Fatalf("run record missing: %v, %v", records, err)
			}
		})
	}
}
