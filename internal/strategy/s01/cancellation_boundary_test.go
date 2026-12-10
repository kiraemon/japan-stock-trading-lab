package s01

import (
	"context"
	"testing"
)

type contextWithCancellationCheck struct {
	context.Context
	cancel          context.CancelFunc
	remainingChecks int
}

func (c *contextWithCancellationCheck) Err() error {
	c.remainingChecks--
	if c.remainingChecks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestATRCancellationKeepsPartialRangesWithoutPublishingIndicator(t *testing.T) {
	rows, date, previous := atrFixture()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// Cancel on the second range, after the first was computed.
	inProgress := &contextWithCancellationCheck{Context: ctx, cancel: cancel, remainingChecks: len(rows) + 2}
	r, err := ATR(inProgress, rows, "0000@1", date, previous)
	if err == nil || ctx.Err() != context.Canceled || len(r.Ranges) != 1 || r.Ranges[0].Date != previous[1] || r.Available || r.Value != nil || r.StopDistance != nil {
		t.Fatalf("canceled ATR produced an unexpected report: %+v, err=%v", r, err)
	}
}

func TestBreakoutCancellationBeforeCandidateDoesNotPublishEntry(t *testing.T) {
	bars := entryBars()
	bars[1].Close, bars[1].High = 111, 111
	opening := Range{100, 110, 90, 105}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// Cancel after the initial check and the first evaluation minute.
	inProgress := &contextWithCancellationCheck{Context: ctx, cancel: cancel, remainingChecks: 3}
	r, err := FirstBreakout(inProgress, "2026-06-30", opening, bars)
	if err == nil || ctx.Err() != context.Canceled || r.Status != "no_trade" || r.CandidateAt != nil || r.SignalAt != nil || r.EntryAt != nil {
		t.Fatalf("canceled scan produced a candidate: %+v, err=%v", r, err)
	}
}
