package backtests01

import (
	"context"
	"strings"
	"testing"
)

type cancelAfterS01Candidate struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelAfterS01Candidate) Err() error {
	c.checks++
	if c.checks == 4 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestS01ReplayStopsAfterCandidateIfExitSimulationIsCanceled(t *testing.T) {
	input, opening := fixture(false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Pass admission, entry admission, and the first breakout-minute check.
	controlled := &cancelAfterS01Candidate{Context: ctx, cancel: cancel}
	report, err := Run(controlled, input, input.Days[0].Date, opening, 100)
	if err == nil || !strings.Contains(err.Error(), "仮想退出を中断") || report.Decision == nil ||
		report.Decision.Status != "candidate" || report.Trade != nil || report.Status == "traded" || controlled.checks != 4 {
		t.Fatalf("canceled exit advanced the candidate: %+v, err=%v", report, err)
	}
}
