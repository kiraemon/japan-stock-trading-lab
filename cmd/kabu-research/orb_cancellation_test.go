package main

import (
	"context"
	"testing"
)

// Advance cancellation at an Err checkpoint while keeping Done and Err tied
// to a standard context. This avoids timing a cancellation against file I/O.
type cancelAtResearchCheck struct {
	context.Context
	cancel context.CancelFunc
	skip   int
}

func (c *cancelAtResearchCheck) Err() error {
	if c.skip == 0 {
		c.cancel()
	} else {
		c.skip--
	}
	return c.Context.Err()
}

func TestORBDoesNotPublishWhenCanceledAfterSourceAdmission(t *testing.T) {
	for _, stage := range []string{"during opening check", "before saving results"} {
		t.Run(stage, func(t *testing.T) {
			t.Chdir(t.TempDir())
			manifest, _, _ := writeORBV2Fixture(t)
			// Normalized input has one CLI check before prepareorb checks
			// the target and each of the fourteen historical openings.
			skip := 1
			if stage == "before saving results" {
				skip += 1 + len(manifest.Previous)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			assertORBNoResult(t, &cancelAtResearchCheck{Context: ctx, cancel: cancel, skip: skip}, "ORB入力検査を中断")
		})
	}
}
