package backtests01

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestProviderReplayUsesExtremaAcrossOnlyTheTargetOpening(t *testing.T) {
	d, _, opening := jqFixture(false)
	target := &d.Days[0]
	opening.High, opening.Low = 1200, 850
	target.Bars[1].High = opening.High
	target.Bars[3].Low = opening.Low
	daily := jqDaily(d)
	previousDate := "2026-06-29"
	prior := target.Bars[0]
	prior.Start = marketdata.Clock(previousDate, 9, 0)
	prior.High, prior.Low = 2000, 500
	d.Days = append([]marketdata.Day{{Date: previousDate, Bars: []marketdata.Bar{prior}}}, d.Days...)
	r, err := DiagnoseJQuants(t.Context(), d, daily.Date, daily, opening, 100, "1")
	const reason = "no_directional_close_breakout"
	if err != nil || r.Diagnostic == nil || !r.Diagnostic.Eligible || r.Status != "no_trade" ||
		r.Trade != nil || r.Decision == nil || r.Decision.Reason != reason || !slices.Equal(r.Reasons, []string{reason}) {
		t.Fatalf("target-only opening contract did not hold: %+v, %v", r, err)
	}
}

func TestReplayRetainsNoEntryReasonWithKnownAndUnknownWindows(t *testing.T) {
	for _, tc := range []struct{ name, status, reason string }{
		{"doji", "no_trade", "opening_doji"},
		{"missing first minute", "unevaluable", "missing_or_invalid_signal_minute"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, opening := fixture(false)
			if tc.name == "doji" {
				opening.Close = opening.Open
			} else {
				d.Days[0].Bars = d.Days[0].Bars[1:]
			}
			r, err := Run(t.Context(), d, d.Days[0].Date, opening, 100)
			if err != nil || r.Status != tc.status || r.Trade != nil || r.Decision == nil ||
				r.Decision.SignalAt != nil || !slices.Equal(r.Reasons, []string{tc.reason}) {
				t.Fatalf("unexpected replay report: %+v, %v", r, err)
			}
		})
	}
}

func TestReplayRejectsInvalidPriceDatasetOrOpening(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"dataset", "分足データ"},
		{"opening", "寄り5分レンジ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, opening := fixture(false)
			if tc.name == "dataset" {
				d.PriceScale = 0
			} else {
				opening.High = opening.Low - 1
			}
			r, err := Run(t.Context(), d, d.Days[0].Date, opening, 100)
			if err == nil || !strings.Contains(err.Error(), tc.want) || r.Trade != nil || r.Decision != nil {
				t.Fatalf("invalid input reached the replay: %+v, %v", r, err)
			}
		})
	}
}
