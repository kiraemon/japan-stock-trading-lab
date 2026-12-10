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
)

func TestUniverseRejectsMissingInputsAndNonTradingEvaluationDate(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"missing calendar record", "通常ファイル"},
		{"missing fixed rule", "通常ファイル"},
		{"evaluation ends on a weekend", "公式営業日"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := universeFixture(t)
			switch tc.name {
			case "missing calendar record":
				m.CalendarFiles[0] = "missing-calendar.json"
			case "missing fixed rule":
				m.RuleFile = "missing-rule.json"
			case "evaluation ends on a weekend":
				raw, err := os.ReadFile("inputs/rule.json")
				var rule map[string]any
				if err != nil || json.Unmarshal(raw, &rule) != nil {
					t.Fatalf("invalid rule fixture: %v", err)
				}
				rule["evaluation_from"] = "2026-06-27"
				rule["evaluation_to"] = "2026-06-27"
				m.RuleSHA = hash(writeS01FixtureJSON(t, "inputs/rule.json", rule))
			}
			writeS01FixtureJSON(t, "inputs/manifest.json", m)
			assertUniverseInputRejected(t, tc.reason)
		})
	}
}

func TestUniverseReportsInsufficientWarmupAndKeepsCatalogOnOutputFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	m := universeFixture(t)
	raw, err := os.ReadFile("inputs/rule.json")
	var rule map[string]any
	if err != nil || json.Unmarshal(raw, &rule) != nil {
		t.Fatalf("invalid rule fixture: %v", err)
	}
	rule["evaluation_from"] = "2026-06-01"
	rule["evaluation_to"] = "2026-06-01"
	m.RuleSHA = hash(writeS01FixtureJSON(t, "inputs/rule.json", rule))
	writeS01FixtureJSON(t, "inputs/manifest.json", m)
	args := []string{"select-universe", "-input", "inputs/manifest.json"}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), "days=1 / unique_codes=0") ||
		!strings.Contains(out.String(), "problem_days=1") {
		t.Fatalf("warmup shortage was not reported: %q, %v", out.String(), err)
	}
	if err := run(t.Context(), args, researchOutputFailure{prefix: "母集団:"}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("display failure did not propagate: %v", err)
	}
	catalogs, _ := filepath.Glob("data/research/daily-catalog-*.json")
	reports, _ := filepath.Glob("data/research/universe-*.json")
	records, _ := filepath.Glob("data/research/research-run-*.json")
	if len(catalogs) != 1 || len(reports) != 2 || len(records) != 2 {
		t.Fatalf("display failure left %d catalogs, %d reports and %d records", len(catalogs), len(reports), len(records))
	}
	catalog, err := os.ReadFile(catalogs[0])
	var data universeDailyCatalog
	if err != nil || json.Unmarshal(catalog, &data) != nil || len(data.Bars) != 0 || len(data.Sources) != 3 {
		t.Fatalf("catalog filled absent warmup evidence: %+v, %v", data, err)
	}
	for _, path := range reports {
		report, err := os.ReadFile(path)
		var result universeOutput
		if err != nil || json.Unmarshal(report, &result) != nil || filepath.Clean(result.DailyCatalog) != filepath.Clean(catalogs[0]) ||
			result.DailySHA != hash(catalog) || len(result.Universe.Days) != 1 ||
			len(result.Universe.Days[0].Picks) != 0 || len(result.Universe.Days[0].Problems) != 1 ||
			result.Universe.Days[0].Problems[0] != "calendar_warmup_short" {
			t.Fatalf("stored warmup evidence did not match its catalog: %+v, %v", result, err)
		}
	}
}

func TestUniverseSaveFailureKeepsDestinationAndSkipsReport(t *testing.T) {
	t.Chdir(t.TempDir())
	universeFixture(t)
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("data", "research")
	const original = "synthetic existing output"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(t.Context(), []string{"select-universe", "-input", "inputs/manifest.json"}, &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("failed catalog save reported completion: %q, %v", out.String(), err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
		t.Fatalf("catalog save altered the existing destination: %q, %v", raw, err)
	}
}
