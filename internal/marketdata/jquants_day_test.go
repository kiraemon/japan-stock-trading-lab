package marketdata

import (
	"context"
	"reflect"
	"testing"
)

func TestHistoricalTurnoverDayChecksDailyReferenceWithoutPromotingQuality(t *testing.T) {
	for _, tc := range []struct {
		name        string
		change      func(*Dataset, *DailyBar, *string)
		ohlcv       bool
		turnover    bool
		wantReasons []string
	}{
		{
			name: "same_raw_basis_even_on_prior_corporate_action_day",
			change: func(_ *Dataset, daily *DailyBar, _ *string) {
				daily.AdjustmentFactor = "1/2"
			},
			ohlcv: true, turnover: true, wantReasons: []string{},
		},
		{
			name: "missing_minute_day",
			change: func(_ *Dataset, _ *DailyBar, day *string) {
				*day = "2026-06-29"
			},
			wantReasons: []string{"historical_minute_day_missing"},
		},
		{
			name: "wrong_daily_symbol",
			change: func(_ *Dataset, daily *DailyBar, _ *string) {
				daily.Code = "99990"
			},
			wantReasons: []string{"historical_daily_reference_unavailable"},
		},
		{
			name: "price_volume_and_turnover_are_checked_separately",
			change: func(_ *Dataset, daily *DailyBar, _ *string) {
				daily.Volume++
			},
			turnover: true, wantReasons: []string{"historical_daily_ohlcv_mismatch"},
		},
		{
			name: "missing_turnover",
			change: func(_ *Dataset, daily *DailyBar, _ *string) {
				daily.Turnover = ""
			},
			ohlcv: true, wantReasons: []string{"historical_daily_turnover_mismatch"},
		},
		{
			name: "daily_match_keeps_unverified_inputs_visible",
			change: func(data *Dataset, daily *DailyBar, _ *string) {
				day := &data.Days[0]
				day.Issues = append(day.Issues, "unverified_source_change")
				day.Bars[0].Issues = []string{"abnormal_tick"}
				data.Source.ReceivedAt = Clock(daily.Date, 11, 0)
			},
			ohlcv: true, turnover: true, wantReasons: []string{
				"historical_day_quality_unverified", "historical_minute_quality_or_close_unverified", "historical_boundary_unclosed",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, daily := turnoverWindowFixture()
			day := daily.Date
			tc.change(&data, &daily, &day)
			got, err := CheckJQuantsTurnoverDay(t.Context(), data, day, daily)
			if err != nil || got.Date != day || got.Source != data.Source || got.Quality ||
				got.DailyMatch != tc.ohlcv || got.TurnoverMatch != tc.turnover || !reflect.DeepEqual(got.Reasons, tc.wantReasons) {
				t.Fatalf("historical match = %+v, %v", got, err)
			}
		})
	}
}

func TestHistoricalTurnoverDayRejectsUnsupportedSourceAndDate(t *testing.T) {
	data, daily := turnoverWindowFixture()
	if _, err := CheckJQuantsTurnoverDay(t.Context(), data, "2026-06-31", daily); err == nil {
		t.Fatal("impossible date was accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := CheckJQuantsTurnoverDay(ctx, data, daily.Date, daily); err == nil {
		t.Fatal("canceled verification was accepted")
	}
	legacy, daily := windowFixture()
	if _, err := CheckJQuantsTurnoverDay(t.Context(), legacy, daily.Date, daily); err == nil {
		t.Fatal("a source without recorded turnover was accepted")
	}
}
