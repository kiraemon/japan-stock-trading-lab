package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/assesscapital"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func capitalFixture(t *testing.T) (backtest.Report, assesscapital.Assumptions) {
	t.Helper()
	r, err := backtest.Run(context.Background(), backtest.Synthetic(r001.Long), r001.Long)
	if err != nil {
		t.Fatal(err)
	}
	return r, assesscapital.Assumptions{CapitalJPY: 400000, Quantity: 100, LotSize: 100, Mode: "cash", InitialMarginBPS: 10000, FrictionBPS: 10}
}

func TestCapitalCLIRecordsAssumptionsAndPreservesSource(t *testing.T) {
	t.Chdir(t.TempDir())
	source, a := capitalFixture(t)
	raw, _ := json.Marshal(source)
	assumptionRaw, _ := json.Marshal(a)
	if os.WriteFile("source.json", raw, 0600) != nil || os.WriteFile("assumptions.json", assumptionRaw, 0600) != nil {
		t.Fatal("fixture")
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"capital-check", "-input", "source.json", "-assumptions", "assumptions.json"}, &out); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("data/research/capital-assessment-*.json")
	manifests, _ := filepath.Glob("data/research/research-run-*.json")
	if len(files) != 1 || len(manifests) != 1 {
		t.Fatal("missing outputs")
	}
	resultRaw, _ := os.ReadFile(files[0])
	var r capitalReport
	if json.Unmarshal(resultRaw, &r) != nil || r.InputSHA256 != hash(raw) || r.AssumptionsSHA256 != hash(assumptionRaw) || len(r.Days) != 1 || r.Days[0].Assessment == nil || r.TradingEligible || r.StrategyAdopted || r.PortfolioMode {
		t.Fatal("provenance or scope")
	}
	after, _ := os.ReadFile("source.json")
	if !bytes.Equal(after, raw) {
		t.Fatal("source changed")
	}
	if !strings.Contains(out.String(), "trading_eligible=false") {
		t.Fatal("missing boundary")
	}
	t.Log("synthetic=true / source_and_assumptions_hashes=recorded / independent_trades=true / trading_eligible=false")
}

func TestCapitalAssumptionsRequireExplicitZeroCosts(t *testing.T) {
	_, a := capitalFixture(t)
	raw, _ := json.Marshal(a)
	for _, changed := range [][]byte{bytes.Replace(raw, []byte(`"round_trip_credit_cost_jpy":0`), []byte(`"round_trip_credit_cost_jpy":null`), 1), bytes.Replace(raw, []byte(`,"round_trip_credit_cost_jpy":0`), nil, 1), append([]byte(`{"unknown":1,`), raw[1:]...)} {
		if _, err := decodeCapitalAssumptions(changed); err == nil {
			t.Fatal("implicit/unknown costs accepted")
		}
	}
}

func TestCapitalCheckDoesNotConvertUnknownDaysToZeroTrades(t *testing.T) {
	source, a := capitalFixture(t)
	source.Days[0].Status = "unevaluable"
	source.Days[0].Reasons = []string{"missing_data"}
	source.Days[0].Trade = nil
	r, err := assessResearchCapital(context.Background(), source, a)
	if err != nil || len(r.Days) != 1 || r.Days[0].Assessment != nil || r.Days[0].Source.Status != "unevaluable" || r.Days[0].Source.Reasons[0] != "missing_data" {
		t.Fatal("unknown day erased")
	}
	source.Scope = "price_pattern_only"
	if _, err := assessResearchCapital(context.Background(), source, a); err == nil {
		t.Fatal("unverified source scope accepted")
	}
}

func TestCapitalCheckRequiresCompleteEvidenceBeforeAssessingDiagnosticTrade(t *testing.T) {
	for _, tc := range []struct {
		name, failure string
		change        func(*backtest.Report)
	}{
		{name: "complete_111_minute_window"},
		{"missing_evidence", "照合根拠を確認", func(r *backtest.Report) { r.Diagnostic = nil }},
		{"wrong_diagnostic_version", "照合根拠を確認", func(r *backtest.Report) { r.Diagnostic.Version = "unknown" }},
		{"evidence_wrong_day", "日付・範囲を確認", func(r *backtest.Report) { r.Diagnostic.Days[0].Date = "2025-01-01" }},
		{"incomplete_window", "日付・範囲を確認", func(r *backtest.Report) { r.Diagnostic.Days[0].Matched = 110 }},
		{"ineligible_window", "日付・範囲を確認", func(r *backtest.Report) { r.Diagnostic.Days[0].Eligible = false }},
		{"duplicate_trade_day", "日付重複・順序", func(r *backtest.Report) {
			r.Days = append(r.Days, r.Days[0])
			r.Diagnostic.Days = append(r.Diagnostic.Days, r.Diagnostic.Days[0])
		}},
		{"unknown_day_has_trade", "非取引日", func(r *backtest.Report) { r.Days[0].Status = "unevaluable" }},
		{"unsupported_day_status", "研究結果の状態", func(r *backtest.Report) { r.Days[0].Status = "unknown" }},
		{"adopted_source", "未採用の研究結果", func(r *backtest.Report) { r.StrategyAdopted = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, assumptions := capitalFixture(t)
			source.Version = 2
			source.Scope = "crosschecked_price_pattern_diagnostic"
			const limitation = "synthetic diagnostic caveat"
			source.Diagnostic = &backtest.PriceDiagnostic{Version: backtest.DiagnosticVersion, Limitations: []string{limitation},
				Days: []backtest.PriceDayCheck{{Date: source.Days[0].Date, Required: 111, Matched: 111, Eligible: true}}}
			if tc.change != nil {
				tc.change(&source)
			}
			before, err := json.Marshal(source)
			if err != nil {
				t.Fatal(err)
			}
			result, err := assessResearchCapital(t.Context(), source, assumptions)
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("assessment returned %v, want %q", err, tc.failure)
				}
			} else if err != nil || len(result.Days) != 1 || result.Days[0].Assessment == nil ||
				!strings.Contains(strings.Join(result.SourceLimitations, ","), limitation) || result.TradingEligible || result.StrategyAdopted || result.PortfolioMode {
				t.Fatalf("valid diagnostic result lost its scope or evidence: %+v, %v", result, err)
			}
			after, err := json.Marshal(source)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("assessment changed the source: %v", err)
			}
		})
	}
}

func TestCapitalCLIReportsUnknownDayWithoutCreatingAnAssessment(t *testing.T) {
	t.Chdir(t.TempDir())
	source, assumptions := capitalFixture(t)
	source.Days[0].Status = "unevaluable"
	source.Days[0].Reasons = []string{"missing_data"}
	source.Days[0].Trade = nil
	writeS01FixtureJSON(t, "source.json", source)
	writeS01FixtureJSON(t, "assumptions.json", assumptions)
	args := []string{"capital-check", "-input", "source.json", "-assumptions", "assumptions.json"}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), "status=unevaluable / reasons=[missing_data]") ||
		strings.Contains(out.String(), "hypothetical_net_jpy=") {
		t.Fatalf("unknown day returned %q, %v", &out, err)
	}
	if err := run(t.Context(), args, lostRecoveryOutput{err: io.ErrClosedPipe}); err == nil || !strings.Contains(err.Error(), "資金検査結果を出力できません") {
		t.Fatalf("output failure returned %v", err)
	}
	files, err := filepath.Glob("data/research/capital-assessment-*.json")
	if err != nil || len(files) != 2 {
		t.Fatalf("saved results after two runs = %v, %v", files, err)
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		var report capitalReport
		if err != nil || json.Unmarshal(raw, &report) != nil || len(report.Days) != 1 || report.Days[0].Assessment != nil || report.Days[0].Source.Status != "unevaluable" {
			t.Fatalf("saved result treated the unevaluable day as assessed: %+v, %v", report, err)
		}
	}
}
