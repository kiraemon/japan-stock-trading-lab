package streamsignals_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streamsignals"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

type evaluatorFunc func(time.Time, marketdata.Bar) (*strategy.Decision, error)

func (f evaluatorFunc) Observe(now time.Time, bar marketdata.Bar) (*strategy.Decision, error) {
	return f(now, bar)
}

func TestEvaluatorFailureStopsBeforeCommittingMinute(t *testing.T) {
	_, d := fixture()
	day := d.Days[0]
	config := streamsignals.Config{Date: day.Date, Symbol: d.Symbol, Origin: d.Origin, Direction: strategy.Long}
	var calls int
	f, err := streamsignals.New(config, "test", evaluatorFunc(func(time.Time, marketdata.Bar) (*strategy.Decision, error) {
		calls++
		return nil, errors.New("cannot evaluate the completed minute")
	}))
	if err != nil {
		t.Fatal(err)
	}
	bar := day.Bars[0]
	now := bar.Start.Add(time.Minute + streamsignals.SyntheticCloseLag)
	input := streamsignals.Observation{Bar: bar, ReceivedAt: now}
	for range 2 {
		out := f.Offer(now, input)
		if out.Accepted || out.Reason != "scanner_input_rejected" {
			t.Fatalf("evaluator failure was not terminal: %+v", out)
		}
	}
	s := f.Snapshot()
	if calls != 1 || !s.Halted || s.Observed != 0 || len(s.Signals) != 0 || !s.NextStart.Equal(bar.Start) {
		t.Fatalf("rejected minute advanced the feed: calls=%d state=%+v", calls, s)
	}
}

func TestCompletedWindowRejectsNewMinuteAndKeepsHistory(t *testing.T) {
	f, d := fixture()
	bars := d.Days[0].Bars
	for _, bar := range bars {
		now := bar.Start.Add(time.Minute + streamsignals.SyntheticCloseLag)
		if out := f.Offer(now, streamsignals.Observation{Bar: bar, ReceivedAt: now}); !out.Accepted {
			t.Fatalf("historical minute rejected: %+v", out)
		}
	}
	before := f.Snapshot()
	if !before.Complete || before.Observed != 111 {
		t.Fatalf("expected complete window, got %+v", before)
	}
	newBar := bars[len(bars)-1]
	newBar.Start = before.NextStart
	now := newBar.Start.Add(time.Minute + streamsignals.SyntheticCloseLag)
	if out := f.Offer(now, streamsignals.Observation{Bar: newBar, ReceivedAt: now}); out.Accepted || out.Reason != "outside_research_window" {
		t.Fatalf("out of window minute was not rejected: %+v", out)
	}
	after := f.Snapshot()
	if !after.Complete || !after.Halted || after.Observed != before.Observed || len(after.Signals) != len(before.Signals) || !after.NextStart.Equal(before.NextStart) {
		t.Fatalf("extra minute changed the completed history: %+v", after)
	}
}

func TestUpstreamFaultPreservesFirstStopReason(t *testing.T) {
	f, d := fixture()
	start := d.Days[0].Bars[0].Start
	for _, reason := range []string{"unrecognized-provider-code", "transport_failure"} {
		out := f.Fault(start, reason)
		if out.Accepted || out.Reason != "unknown_source_failure" {
			t.Fatalf("fault changed the stop reason: %+v", out)
		}
	}
	if state := f.Snapshot(); !state.Halted || state.StopReason != "unknown_source_failure" || state.Observed != 0 {
		t.Fatalf("unexpected state after faults: %+v", state)
	}
}
