package round4

import (
	"context"
	"fmt"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSelectCausalDenominatorTiesAndInputOrder(t *testing.T) {
	input := []Opening{}
	for i := 1; i <= 30; i++ {
		input = append(input, Opening{Symbol: fmt.Sprintf("%04d@1", i), LiquidityRank: i, Available: true, RVOL: "2"})
	}
	// Let lexicographical symbol order disagree with the liquidity tie break.
	input[2].Symbol, input[3].Symbol = input[3].Symbol, input[2].Symbol
	input[0].Available = false
	input[0].RVOL = ""
	input[1].RVOL = "1/2"
	input[29].RVOL = "3"
	before := append([]Opening{}, input...)
	p, e := Select(context.Background(), input)
	if e != nil {
		t.Fatal(e)
	}
	n := 0
	for _, v := range p {
		if v.Selected {
			n++
		}
	}
	if n != 20 || p[0].Selected || p[1].Selected || !p[29].Selected || p[29].RVOLRank != 1 || p[2].RVOLRank != 2 || p[21].Selected {
		t.Fatal("rank, missing, threshold or tie")
	}
	if !reflect.DeepEqual(input, before) {
		t.Fatal("mutated input")
	}
	input[0], input[29] = input[29], input[0]
	q, e := Select(context.Background(), input)
	if e != nil || q[0].RVOLRank != 1 || q[29].Selected {
		t.Fatal("order dependency")
	}
	input[0].Symbol = input[1].Symbol
	if _, e := Select(context.Background(), input); e == nil {
		t.Fatal("duplicate admitted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Select(ctx, before); e == nil {
		t.Fatal("cancel ignored")
	}
}

func exitDay() marketdata.Day {
	d := marketdata.Day{Date: "2025-11-04"}
	v := int64(1)
	for i := 0; i <= 60; i++ {
		d.Bars = append(d.Bars, marketdata.Bar{Start: marketdata.Clock(d.Date, 9, 0).Add(time.Duration(i) * time.Minute), Open: 1000000, Close: 1000000, Low: 900000, High: 1100000, Volume: &v, TurnoverJPY: "100"})
	}
	return d
}
func TestVWAPExitNextOpenEqualityBothDirectionsAndNoFutureLeak(t *testing.T) {
	for _, direction := range []string{"long", "short"} {
		d := exitDay()
		d.Bars[31].Open = 1050000
		got, e := VWAPExit(context.Background(), d, direction)
		if e != nil || !got.At.Equal(marketdata.Clock(d.Date, 9, 31)) || got.Price != 1050000 || got.VWAP != "100" {
			t.Fatal(direction, got, e)
		}
		// Future bar close cannot affect the earlier choice; the fixed-window
		// source gate is deliberately a caller responsibility, not this rule.
		d.Bars[31].Close = 900000
		d.Bars[32].Volume = nil
		other, e := VWAPExit(context.Background(), d, direction)
		if e != nil || !reflect.DeepEqual(got, other) {
			t.Fatal("future input leaked", e)
		}
	}
	d := exitDay()
	d.Bars = append(d.Bars[:31], d.Bars[32:]...)
	if _, e := VWAPExit(context.Background(), d, "long"); e == nil {
		t.Fatal("missing following open admitted")
	}
}
func TestVWAPNoCrossDeadlineMissingAndPrefix(t *testing.T) {
	for _, direction := range []string{"long", "short"} {
		d := exitDay()
		for i := 30; i < 60; i++ {
			d.Bars[i].Close = 1010000
			if direction == "short" {
				d.Bars[i].Close = 990000
			}
		}
		got, e := VWAPExit(context.Background(), d, direction)
		if e != nil || !got.At.Equal(marketdata.Clock(d.Date, 10, 0)) || got.Reason != "fixed_morning_time_exit" {
			t.Fatal(got, e)
		}
		d.Bars = d.Bars[4:]
		if _, e := VWAPExit(context.Background(), d, direction); e != nil {
			t.Fatal("valid delayed opening rejected", e)
		}
		d.Bars = d.Bars[1:]
		if _, e := VWAPExit(context.Background(), d, direction); e == nil {
			t.Fatal("late open admitted")
		}
	}
	d := exitDay()
	d.Bars[10].TurnoverJPY = "0"
	if _, e := VWAPExit(context.Background(), d, "long"); e == nil {
		t.Fatal("invalid turnover admitted")
	}
}

func TestRVOLSelectionRejectsIncompleteAndInconsistentInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func([]Opening) []Opening
	}{
		{"incomplete_universe", func(o []Opening) []Opening { return o[:29] }},
		{"duplicated_liquidity_rank", func(o []Opening) []Opening { o[1].LiquidityRank = o[0].LiquidityRank; return o }},
		{"missing_opening_with_ratio", func(o []Opening) []Opening { o[0].Available = false; return o }},
		{"unknown_ratio", func(o []Opening) []Opening { o[0].RVOL = "unknown"; return o }},
		{"negative_ratio", func(o []Opening) []Opening { o[0].RVOL = "-1/2"; return o }},
		{"ratio_exceeds_representation_limit", func(o []Opening) []Opening { o[0].RVOL = strings.Repeat("1", 129); return o }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			openings := make([]Opening, 30)
			for i := range openings {
				openings[i] = Opening{Symbol: fmt.Sprintf("%04d@1", i), LiquidityRank: i + 1, Available: true, RVOL: "1"}
			}
			if got, err := Select(t.Context(), tc.change(openings)); err == nil || got != nil {
				t.Fatalf("invalid openings produced %d selections, err=%v", len(got), err)
			}
		})
	}
}

func TestVwapExitRejectsDuplicateTimestampAndInvalidOpen(t *testing.T) {
	for _, tc := range []struct {
		name      string
		direction string
		change    func(*marketdata.Day)
	}{
		{"unknown_direction", "unknown", func(*marketdata.Day) {}},
		{"calendar_mismatch", "long", func(day *marketdata.Day) { day.Date = "2025-11-05" }},
		{"date_not_canonical", "long", func(day *marketdata.Day) { day.Date = "2025-11-4" }},
		{"duplicate_minute", "long", func(day *marketdata.Day) { day.Bars = append(day.Bars, day.Bars[0]) }},
		{"cross_with_invalid_next_open", "long", func(day *marketdata.Day) { day.Bars[31].Open = 0 }},
		{"fixed_exit_open_missing", "long", func(day *marketdata.Day) {
			for i := 30; i < 60; i++ {
				day.Bars[i].Close = 1010000
			}
			day.Bars = day.Bars[:60]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			day := exitDay()
			tc.change(&day)
			if got, err := VWAPExit(t.Context(), day, tc.direction); err == nil || got != (Exit{}) {
				t.Fatalf("invalid price path produced an exit: %+v, %v", got, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := VWAPExit(ctx, exitDay(), "short"); err == nil || got != (Exit{}) {
		t.Fatalf("canceled price path produced an exit: %+v, %v", got, err)
	}
}
