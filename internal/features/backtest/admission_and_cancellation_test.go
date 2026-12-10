package backtest

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestJQuantsDiagnosticPropagatesProviderAndReplayAdmissionErrors(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"unsupported provider", "J-Quants一括分足"},
		{"invalid replay direction", "directionはlongまたはshort"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, daily := jqFixture(r001.Long)
			direction := r001.Long
			if tc.name == "unsupported provider" {
				d.Source.Format = "unrelated-provider"
			} else {
				direction = "invalid"
			}
			got, err := DiagnoseJQuants(t.Context(), d, daily.Date, daily, direction, r001.A)
			if err == nil || !strings.Contains(err.Error(), tc.want) ||
				len(got.Days) != 0 || len(got.Costs) != 0 || got.JQuantsDiagnostic != nil {
				t.Fatalf("failed admission reported a completed diagnostic: %+v, %v", got, err)
			}
		})
	}
}

func TestJQuantsDiagnosticKeepsMissingDateExplicitlyUnevaluable(t *testing.T) {
	d, daily := jqFixture(r001.Long)
	date := marketdata.Date(d.Days[0].Bars[0].Start.AddDate(0, 0, 1))
	daily.Date = date
	got, err := DiagnoseJQuants(t.Context(), d, date, daily, r001.Long, r001.A)
	if err != nil || got.JQuantsDiagnostic == nil || got.JQuantsDiagnostic.Eligible ||
		len(got.Days) != 1 || got.Days[0].Date != date || got.Days[0].Status != "unevaluable" ||
		got.Days[0].Trade != nil || got.Days[0].Baseline != nil ||
		!slices.Contains(got.Days[0].Reasons, "target_minute_day_missing") {
		t.Fatalf("missing requested date did not remain an explicit unknown: %+v, %v", got, err)
	}
}

func TestBacktestCancellationWithinMinuteScanDoesNotSettleARun(t *testing.T) {
	d := Synthetic(r001.Long)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Admit the day and its first minute, then cancel during the same scan.
	controlled := &cancelDuringMinuteComparison{Context: ctx, cancel: cancel}
	got, err := RunVariant(controlled, d, r001.Long, r001.A)
	if err == nil || err.Error() != "バックテストを中断しました" || controlled.checks != 3 ||
		len(got.Days) != 0 || len(got.Costs) != 0 || len(got.BaselineCosts) != 0 {
		t.Fatalf("canceled scan returned a settled day or cost summary: %+v, %v", got, err)
	}
}
