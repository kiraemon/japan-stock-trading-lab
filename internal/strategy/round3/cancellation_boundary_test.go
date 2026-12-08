package round3

import (
	"context"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

type cancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	after  int
	checks int
}

func (c *cancelOnCheck) Err() error {
	c.checks++
	if c.checks > c.after {
		c.cancel()
	}
	return c.Context.Err()
}

func TestNoiseMorningRejectsInvalidRequestAndOversizedHistoricalDay(t *testing.T) {
	date, previous, past, current := noiseFixture()
	if r, err := NoiseArea(t.Context(), date, previous[1:], past, current, 1000000); err == nil || !strings.Contains(err.Error(), "参照14日") || r.Decision.Status != "unevaluable" || r.Sigma != "" {
		t.Fatalf("missing reference date returned a decision: %+v, %v", r, err)
	}
	past[0].Bars = make([]marketdata.Bar, 326)
	if r, err := NoiseArea(t.Context(), date, previous, past, current, 1000000); err == nil || !strings.Contains(err.Error(), "分足件数") || r.Decision.Status != "unevaluable" || r.Sigma != "" || r.VWAP != "" {
		t.Fatalf("oversized historical day returned a decision: %+v, %v", r, err)
	}
}

func TestNoiseCancellationInCurrentWindowWithholdsThresholds(t *testing.T) {
	date, previous, past, current := noiseFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// One initial cancellation check and one check for each historical bar.
	beforeCurrent := 1
	for _, history := range past {
		beforeCurrent += len(history.Bars)
	}
	controlled := &cancelOnCheck{Context: ctx, cancel: cancel, after: beforeCurrent + 1}
	r, err := NoiseArea(controlled, date, previous, past, current, 1000000)
	if err == nil || !strings.Contains(err.Error(), "中断") || ctx.Err() != context.Canceled ||
		r.Decision.Status != "unevaluable" || r.Sigma != "" || r.VWAP != "" || r.Upper != "" || r.Lower != "" {
		t.Fatalf("canceled calculation exposed partial thresholds: %+v, %v", r, err)
	}
}

func TestGapValidationAndCancellationBeforeDecision(t *testing.T) {
	date, _, _, current := noiseFixture()
	current.Bars[0].Open = 1030000
	if r, err := GapReversal(t.Context(), date, current, 0); err == nil || !strings.Contains(err.Error(), "前日終値") ||
		r.Decision.Status != "unevaluable" || r.Gap != "" {
		t.Fatalf("invalid prior close returned a gap: %+v, %v", r, err)
	}
	for _, after := range []int{0, 2} {
		ctx, cancel := context.WithCancel(t.Context())
		controlled := &cancelOnCheck{Context: ctx, cancel: cancel, after: after}
		r, err := GapReversal(controlled, date, current, 1000000)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "中断") || r.Decision.Status != "unevaluable" || r.Gap != "" {
			t.Fatalf("cancellation after %d checks returned a gap: %+v, %v", after, r, err)
		}
	}
}
