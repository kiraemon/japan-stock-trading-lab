package marketdata

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestTurnoverSourceRejectsUnsupportedCaptureAndExtraRows(t *testing.T) {
	t.Run("source environment", func(t *testing.T) {
		d, _ := turnoverWindowFixture()
		d.Environment = "test"
		assertTurnoverContractError(t, d)
	})
	t.Run("extra source exclusion", func(t *testing.T) {
		d, _ := turnoverWindowFixture()
		excluded := SourceExclusion{Date: "2024-11-01", Rows: 100, Reason: "session_before_supported_20241105"}
		d.ExcludedRows = []SourceExclusion{excluded}
		if err := Validate(d); err != nil {
			t.Fatalf("valid exclusion was rejected: %v", err)
		}
		d.ExcludedRows = append(d.ExcludedRows, excluded)
		assertTurnoverContractError(t, d)
	})
	t.Run("extra auction event", func(t *testing.T) {
		d, daily := turnoverWindowFixture()
		day := &d.Days[0]
		opening := day.Events[0]
		opening.Time = Clock(daily.Date, 11, 30)
		day.Events = append([]Event{opening}, day.Events...)
		if err := Validate(d); err != nil {
			t.Fatalf("two supported auctions were rejected: %v", err)
		}
		day.Events = append(day.Events, opening)
		assertTurnoverContractError(t, d)
	})
}

func assertTurnoverContractError(t *testing.T, d Dataset) {
	t.Helper()
	if err := Validate(d); err == nil || !strings.Contains(err.Error(), "売買代金付き分足の出典") {
		t.Fatalf("wrong turnover validation result: %v", err)
	}
}

func TestLegacyWindowKeepsInvalidAuctionHistoryUnevaluable(t *testing.T) {
	d, daily := windowFixture()
	day := &d.Days[0]
	auction := day.Events[0]
	day.Events = append(day.Events, auction, auction)
	got, err := CheckJQuantsWindow(t.Context(), d, daily.Date, daily)
	if err != nil || got.DailyMatch || got.Eligible || got.QualityPromoted || got.TradingEligible ||
		got.Observed != got.Required || !slices.Contains(got.Reasons, "same_provider_daily_ohlcv_mismatch") {
		t.Fatalf("invalid auctions were not rejected independently of window completeness: %+v, %v", got, err)
	}
}

// Cancel just after a successful admission check to exercise the next check
// deterministically with a real canceled context, without timers or goroutines.
type cancelAfterAdmission struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelAfterAdmission) Err() error {
	err := c.Context.Err()
	c.cancel()
	return err
}

func TestJQuantsDiagnosticsPropagateCancellationAfterAdmission(t *testing.T) {
	tests := []struct {
		name, want string
		check      func(context.Context) (bool, error)
	}{
		{"historical daily aggregation", "日次集計の照合を中断", func(ctx context.Context) (bool, error) {
			d, daily := turnoverWindowFixture()
			r, err := CheckJQuantsTurnoverDay(ctx, d, daily.Date, daily)
			return r.DailyMatch || r.TurnoverMatch || r.Quality, err
		}},
		{"fixed window daily aggregation", "日次集計の照合を中断", func(ctx context.Context) (bool, error) {
			d, daily := windowFixture()
			r, err := CheckJQuantsWindow(ctx, d, daily.Date, daily)
			return r.DailyMatch || r.Eligible || r.Observed != 0, err
		}},
		{"fixed window with no daily reference", "価格診断を中断", func(ctx context.Context) (bool, error) {
			d, daily := windowFixture()
			r, err := CheckJQuantsWindow(ctx, d, daily.Date, DailyBar{})
			return r.Eligible || r.Observed != 0, err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			accepted, err := tc.check(cancelAfterAdmission{ctx, cancel})
			if accepted || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("cancellation lost or partial data accepted: %t, %v, want %q", accepted, err, tc.want)
			}
		})
	}
}

func TestJQuantsDailyAggregationIncludesLaterPriceExtremes(t *testing.T) {
	d, daily := windowFixture()
	day := &d.Days[0]
	day.Bars[1].High = 1200
	day.Bars[2].Low = 800
	daily.High, daily.Low = 1200, 800

	got, err := CheckJQuantsWindow(t.Context(), d, daily.Date, daily)
	if err != nil || !got.DailyMatch || !got.Eligible {
		t.Fatalf("daily high and low from later minutes did not reconcile: %+v, %v", got, err)
	}
	daily.Low = day.Bars[0].Low
	got, err = CheckJQuantsWindow(t.Context(), d, daily.Date, daily)
	if err != nil || got.DailyMatch || got.Eligible {
		t.Fatalf("first-minute low was accepted as the daily low: %+v, %v", got, err)
	}
}
