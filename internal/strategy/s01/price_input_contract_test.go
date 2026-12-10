package s01

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestATRUsesPriorCloseWhenItExceedsIntradayRange(t *testing.T) {
	rows, date, previous := atrFixture()
	rows[1].Open, rows[1].Close = 1_200_000, 1_200_000
	rows[1].High, rows[1].Low = 1_220_000, 1_180_000
	r, err := ATR(t.Context(), rows, "0000@1", date, previous)
	if err != nil || !r.Available || len(r.Ranges) != 14 || r.Ranges[0].Value != "220000" ||
		r.Ranges[1].Value != "220000" || r.Value == nil || *r.Value != "460000/7" ||
		r.StopDistance == nil || *r.StopDistance != 6572 {
		t.Fatalf("prior close gaps or exact rounding were lost: %+v, %v", r, err)
	}
}

func TestATRKeepsExactIndicatorWithoutOutOfRangeStop(t *testing.T) {
	rows, date, previous := atrFixture()
	rows[len(rows)-1].AdjustmentFactor = "100000000000000000000"
	r, err := ATR(t.Context(), rows, "0000@1", date, previous)
	if err != nil || !r.Available || r.Value == nil || len(r.Ranges) != ATRPeriod || r.StopDistance != nil ||
		!slices.Equal(r.Problems, []string{"stop_distance_out_of_range"}) {
		t.Fatalf("oversized stop was made usable or discarded its ATR: %+v, %v", r, err)
	}
}

func TestATRRejectsInvalidPriorDateOrPriceBeforeCalculating(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"duplicate calendar date", "直前15営業日"},
		{"invalid OHLC", "過去OHLC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, date, previous := atrFixture()
			if tc.name == "duplicate calendar date" {
				previous[1] = previous[0]
			} else {
				rows[1].High = rows[1].Low - 1
			}
			r, err := ATR(t.Context(), rows, "0000@1", date, previous)
			if err == nil || !strings.Contains(err.Error(), tc.want) || r.Available || r.Value != nil || len(r.Ranges) != 0 {
				t.Fatalf("invalid history produced an indicator: %+v, %v", r, err)
			}
		})
	}
}

func TestBreakoutRejectsDuplicateBarAcrossTimeZones(t *testing.T) {
	bars := entryBars()
	duplicate := bars[0]
	duplicate.Start = duplicate.Start.UTC()
	bars = append(bars, duplicate)
	r, err := FirstBreakout(t.Context(), "2026-06-30", Range{100, 110, 90, 105}, bars)
	if err == nil || !strings.Contains(err.Error(), "重複") || r.EntryAt != nil {
		t.Fatalf("a duplicated minute participated in the decision: %+v, %v", r, err)
	}
}

func TestRound2StopDistanceAtFixedInputBounds(t *testing.T) {
	for _, tc := range []struct {
		id      string
		divisor int64
	}{{"R2-P0", 10}, {"R2-P1", 5}, {"R2-P2", 10}} {
		t.Run(tc.id, func(t *testing.T) {
			max := strconv.FormatInt(marketdata.MaxPrice, 10)
			if got, err := Round2StopDistance(tc.id, max); err != nil || got != marketdata.MaxPrice/tc.divisor {
				t.Fatalf("upper bound returned %d, %v", got, err)
			}
			if got, err := Round2StopDistance(tc.id, "1/1000000"); err != nil || got != 1 {
				t.Fatalf("small positive ATR returned %d, %v", got, err)
			}
		})
	}
	if _, err := Round2StopDistance("R2-P1+P2", "1"); err == nil {
		t.Fatal("undeclared stop policy was accepted")
	}
}
