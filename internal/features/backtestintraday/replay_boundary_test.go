package backtestintraday

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/round3"
)

type cancelAtReplayCheck struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelAtReplayCheck) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestMorningReplayCancellationStopsAtEachEvidenceBoundary(t *testing.T) {
	data, previous, refs, date := fixture()
	current := data.Days[len(data.Days)-1]
	// Admission, window admission, each daily input, then each fixed-window minute.
	checksThroughWindow := 2 + len(current.Bars) + len(current.Events) + 111
	checksThroughHistory := checksThroughWindow
	for _, day := range data.Days[:len(previous)] {
		checksThroughHistory += 1 + len(day.Bars) + len(day.Events)
	}
	for _, tc := range []struct {
		name, rule, wantError      string
		cancelAt, completedHistory int
	}{
		{"historical_reconciliation", round3.NoiseRule, "履歴日の照合を中断", checksThroughWindow + 1, 0},
		{"noise_model", round3.NoiseRule, "固定仮説の計算を中断", checksThroughHistory + 1, len(previous)},
		{"gap_model", round3.GapRule, "固定仮説の計算を中断", checksThroughWindow + 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			controlled := &cancelAtReplayCheck{Context: ctx, cancel: cancel, remaining: tc.cancelAt}
			r, err := Diagnose(controlled, data, date, previous, refs, tc.rule)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) || !r.Window.Eligible ||
				len(r.History) != tc.completedHistory || r.Status != "unevaluable" || r.Trade != nil ||
				r.Noise != nil || r.Gap != nil || r.Quality || r.Trading {
				t.Fatalf("canceled replay produced an unexpected result: status=%s window=%t history=%d trade=%v error=%v",
					r.Status, r.Window.Eligible, len(r.History), r.Trade, err)
			}
		})
	}
}

func TestCandidatePricingRequiresBothUsableExecutionMinutes(t *testing.T) {
	data, _, _, date := fixture()
	bars := data.Days[len(data.Days)-1].Bars
	decision := round3.Decision{
		Status: "candidate", Direction: "long",
		SignalAt: marketdata.Clock(date, 9, 30), EntryAt: marketdata.Clock(date, 9, 30),
		ExitAt: marketdata.Clock(date, 10, 0),
	}
	entry, exit := bars[30], bars[60]
	unfinished := entry
	unfinished.Issues = []string{"unfinished_minute"}
	invalidExit := exit
	invalidExit.Issues = []string{"unfinished_minute"}
	for _, tc := range []struct {
		name      string
		execution []marketdata.Bar
	}{
		{"missing_entry", []marketdata.Bar{exit}},
		{"missing_exit", []marketdata.Bar{entry}},
		{"unfinished_entry", []marketdata.Bar{unfinished, exit}},
		{"unfinished_exit", []marketdata.Bar{entry, invalidExit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Report{Status: "candidate"}
			r.recordTrade(decision, tc.execution)
			if r.Status != "unevaluable" || r.Trade != nil || !reflect.DeepEqual(r.Reasons, []string{"entry_or_time_exit_minute_unavailable"}) || r.Quality || r.Trading {
				t.Fatalf("unavailable candidate prices reached the trade report: %+v", r)
			}
		})
	}
}
