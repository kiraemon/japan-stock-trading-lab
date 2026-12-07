package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCapitalCLIRejectsInvalidFilesAndAssumptionsBeforePublishing(t *testing.T) {
	t.Chdir(t.TempDir())
	source, assumptions := capitalFixture(t)
	writeS01FixtureJSON(t, "source.json", source)
	writeS01FixtureJSON(t, "assumptions.json", assumptions)
	if err := os.WriteFile("invalid.json", []byte("synthetic-invalid-json"), 0600); err != nil {
		t.Fatal(err)
	}
	source.Version = 3
	writeS01FixtureJSON(t, "unknown-version.json", source)
	source.Version = 1
	source.Days[0].Trade.ExitAt = source.Days[0].Trade.EntryAt
	writeS01FixtureJSON(t, "invalid-exit.json", source)
	assumptions.Mode = "unsupported"
	writeS01FixtureJSON(t, "unsupported-assumptions.json", assumptions)
	var help bytes.Buffer
	if err := run(t.Context(), []string{"capital-check", "-h"}, &help); err != nil || !strings.Contains(help.String(), "-assumptions") {
		t.Fatalf("missing usage: %q, %v", &help, err)
	}
	for _, tc := range []struct {
		name, why string
		args      []string
	}{
		{"invalid argument", "flag provided", []string{"-bad"}},
		{"missing arguments", "inputとassumptions", nil},
		{"absent source", "通常ファイル", []string{"-input", "absent.json", "-assumptions", "assumptions.json"}},
		{"absent assumptions", "通常ファイル", []string{"-input", "source.json", "-assumptions", "absent.json"}},
		{"bad assumptions JSON", "資金仮定JSON", []string{"-input", "source.json", "-assumptions", "invalid.json"}},
		{"unsupported mode", "modeはcashまたはmargin", []string{"-input", "source.json", "-assumptions", "unsupported-assumptions.json"}},
		{"bad source JSON", "研究結果JSONの形式", []string{"-input", "invalid.json", "-assumptions", "assumptions.json"}},
		{"unknown source version", "合成研究結果の形式", []string{"-input", "unknown-version.json", "-assumptions", "assumptions.json"}},
		{"invalid exit time", "取得/退出時刻", []string{"-input", "invalid-exit.json", "-assumptions", "assumptions.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			args := append([]string{"capital-check"}, tc.args...)
			err := run(t.Context(), args, &output)
			if err == nil || !strings.Contains(err.Error(), tc.why) || strings.Contains(err.Error()+output.String(), "synthetic-invalid-json") {
				t.Fatalf("wrong rejection: %q, %v, want %q", &output, err, tc.why)
			}
			if _, err := os.Stat("data/research"); !os.IsNotExist(err) {
				t.Fatalf("rejected capital input reached publication: %v", err)
			}
		})
	}
}

func TestCapitalCLIKeepsSavedRowsIfTheConsoleClosesAfterItsHeader(t *testing.T) {
	for _, tc := range []struct {
		name     string
		assessed bool
	}{
		{"assessed trade", true},
		{"unevaluable day", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			source, assumptions := capitalFixture(t)
			if !tc.assessed {
				source.Days[0].Status = "unevaluable"
				source.Days[0].Trade = nil
				source.Days[0].Reasons = []string{"synthetic_missing_input"}
			}
			input := writeS01FixtureJSON(t, "source.json", source)
			a := writeS01FixtureJSON(t, "assumptions.json", assumptions)
			args := []string{"capital-check", "-input", "source.json", "-assumptions", "assumptions.json"}
			if err := run(t.Context(), args, researchOutputFailure{prefix: "date="}); err == nil || !strings.Contains(err.Error(), "資金検査結果を出力できません") {
				t.Fatalf("row output failure was ignored: %v", err)
			}
			reports, err := filepath.Glob("data/research/capital-assessment-*.json")
			if err != nil || len(reports) != 1 {
				t.Fatalf("expected one saved report: %v, %v", reports, err)
			}
			raw, err := os.ReadFile(reports[0])
			var report capitalReport
			if err != nil || json.Unmarshal(raw, &report) != nil ||
				report.InputSHA256 != hash(input) || report.AssumptionsSHA256 != hash(a) || len(report.Days) != 1 ||
				report.Days[0].Source.Status != source.Days[0].Status || (report.Days[0].Assessment != nil) != tc.assessed ||
				report.TradingEligible || report.StrategyAdopted || report.PortfolioMode {
				t.Fatalf("saved evidence lost inputs or assessment status: %+v, %v", report, err)
			}
		})
	}
}
