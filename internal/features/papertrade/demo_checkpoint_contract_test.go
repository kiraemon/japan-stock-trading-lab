package papertrade

import (
	"context"
	"errors"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestDemoStopsBeforeCertifyingIncompleteCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name        string
		write, read int
	}{
		{"save during replay", 1, 0},
		{"restore during replay", 0, 1},
		{"save before certification", 2, 0},
		{"restore before certification", 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fault := errors.New("synthetic checkpoint failure")
			var writes, reads int
			r, err := demoWithCheckpoint(t.Context(), func(s *Simulator) ([]byte, error) {
				writes++
				if writes == tc.write {
					return nil, fault
				}
				return s.Checkpoint()
			}, func(raw []byte) (*Simulator, error) {
				reads++
				if reads == tc.read {
					return nil, fault
				}
				return Restore(raw)
			})
			if !errors.Is(err, fault) || len(r.Cases) != 0 {
				t.Fatalf("failed checkpoint produced a scenario result: %+v, %v", r, err)
			}
			if tc.write != 0 && (writes != tc.write || reads != writes-1) ||
				tc.read != 0 && (reads != tc.read || writes != reads) {
				t.Fatalf("the demo issued checkpoint calls after failure: writes=%d reads=%d", writes, reads)
			}
		})
	}
}

func TestDemoRetainsFailedScenarioWhenCheckpointRestoresDifferentLedger(t *testing.T) {
	for _, tc := range []struct {
		name     string
		call     int
		verified bool
	}{
		{"during replay", 1, true},
		{"before certification", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			r, err := demoWithCheckpoint(t.Context(), (*Simulator).Checkpoint, func(raw []byte) (*Simulator, error) {
				calls++
				if calls == tc.call {
					return New(r001.Long)
				}
				return Restore(raw)
			})
			if err != nil || len(r.Cases) < 2 || r.Cases[0].Passed ||
				r.Cases[0].CheckpointVerified != tc.verified || !r.Cases[1].Passed {
				t.Fatalf("the demo did not distinguish the failed fixture from the next one: %+v, %v", r, err)
			}
		})
	}
}

func TestCanceledDemoDoesNotReturnCertifiedScenarios(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r, err := Demo(ctx); err == nil || len(r.Cases) != 0 {
		t.Fatalf("the canceled demo returned scenario results: %+v, %v", r, err)
	}
}
