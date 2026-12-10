package backtest

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestReplayDoesNotTreatMissingEvidenceAsSignalOrBaselineFill(t *testing.T) {
	for _, tc := range []struct {
		name, reason, baselineReason string
		index                        int
	}{
		{"missing entry after candidate", "entry:required_minute_missing", "", 16},
		{"missing baseline entry", "exit:required_minute_missing", "baseline_entry:required_minute_missing", 30},
		{"missing baseline exit", "", "baseline_exit:required_minute_missing", 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := Synthetic(r001.Long)
			bars := input.Days[0].Bars
			input.Days[0].Bars = slices.Delete(bars, tc.index, tc.index+1)
			r, err := Run(t.Context(), input, r001.Long)
			if err != nil || len(r.Days) != 1 {
				t.Fatalf("missing-minute result was not reported: %+v, %v", r, err)
			}
			day := r.Days[0]
			if day.CandidateAt == nil || day.BaselineReason != tc.baselineReason {
				t.Fatalf("signal time or fixed-time baseline evidence lost: %+v", day)
			}
			if tc.reason != "" {
				if day.Status != "unevaluable" || day.Trade != nil || !slices.Contains(day.Reasons, tc.reason) ||
					r.Costs[0].Trades != 0 || r.BaselineCosts[0].Trades != 0 {
					t.Fatalf("unevaluable day entered the comparison: %+v", r)
				}
			} else if day.Trade == nil || day.Baseline != nil || r.Costs[0].Trades != 1 || r.BaselineCosts[0].Trades != 0 {
				t.Fatalf("missing baseline exit changed a completed trade: %+v", r)
			}
		})
	}
}

func TestReplayRejectsUnknownVariantAndLeavesUnassessedDayUnverified(t *testing.T) {
	input := Synthetic(r001.Long)
	if r, err := RunVariant(t.Context(), input, r001.Long, "unknown"); err == nil ||
		!strings.Contains(err.Error(), "variant") || len(r.Days) != 0 {
		t.Fatalf("unknown variant reached replay: %+v, %v", r, err)
	}
	r, err := run(t.Context(), input, r001.Long, r001.A, map[string][]string{})
	if err != nil || len(r.Days) != 1 || r.Days[0].Status != "unevaluable" || r.Days[0].Trade != nil ||
		!slices.Equal(r.Days[0].Reasons, []string{"diagnostic_evidence_missing"}) {
		t.Fatalf("unassessed day entered diagnostics: %+v, %v", r, err)
	}
}

func TestAggregateEvenMedianUsesOnlyEvaluableDaysAndSubtractsRoundTripCost(t *testing.T) {
	p := int64(marketdata.PriceScale)
	days := []Result{
		{Status: "trade", Trade: &Trade{EntryPrice: 100 * p, ExitPrice: 103 * p}, Baseline: &Trade{EntryPrice: 100 * p, ExitPrice: 101 * p}},
		{Status: "trade", Trade: &Trade{EntryPrice: 100 * p, ExitPrice: 99 * p}, Baseline: &Trade{EntryPrice: 100 * p, ExitPrice: 100 * p}},
		{Status: "unevaluable", Baseline: &Trade{EntryPrice: 100 * p, ExitPrice: 150 * p}},
	}
	for _, tc := range []struct {
		baseline bool
		want     string
	}{{false, "90.000000"}, {true, "40.000000"}} {
		c := aggregate(days, 10, tc.baseline, r001.Long)
		if c.RoundTripBPS != 10 || c.Trades != 2 || c.Winners != 1 ||
			c.MeanBPS == nil || *c.MeanBPS != tc.want || c.MedianBPS == nil || *c.MedianBPS != tc.want {
			t.Fatalf("unevaluable evidence or cost changed the estimate: baseline=%t, %+v", tc.baseline, c)
		}
	}
}
