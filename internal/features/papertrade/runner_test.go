package papertrade

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestQuoteRunnerPersistsStopWhenInputOrTimerDisconnects(t *testing.T) {
	for _, source := range []string{"source", "timer"} {
		t.Run(source, func(t *testing.T) {
			session, at := testQuoteSession(t, &sessionTestGate{})
			input, ticks := make(chan SessionInput), make(chan time.Time)
			if source == "source" {
				close(input)
			} else {
				close(ticks)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var saved []SessionState
			state, err := RunQuoteSession(ctx, session, input, ticks, func() time.Time { return at }, func(s SessionState) error {
				saved = append(saved, s)
				return nil
			})
			if err != nil || len(saved) != 1 || !state.Halted || state.Complete || state.StopReason != source+"_disconnected" {
				t.Fatalf("disconnect returned %s, saves=%d, err=%v", state.StopReason, len(saved), err)
			}
			if !saved[0].Halted || saved[0].StopReason != state.StopReason || len(saved[0].Final.Records) != 1 ||
				!saved[0].Final.Records[0].Event.At.Equal(at) || len(saved[0].Final.Orders) != 0 {
				t.Fatalf("invalid saved stop: %+v", saved[0])
			}
		})
	}
}

func TestQuoteRunnerUsesObservationClockAndStopsOnStorageFailure(t *testing.T) {
	session, at := testQuoteSession(t, &sessionTestGate{})
	ticks := make(chan time.Time, 1)
	ticks <- at.Add(-24 * time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	storageError := errors.New("synthetic storage failure detail")
	saves := 0
	state, err := RunQuoteSession(ctx, session, make(chan SessionInput), ticks, func() time.Time { return at }, func(s SessionState) error {
		saves++
		if s.Halted || s.Complete || len(s.Final.Records) != 0 {
			t.Fatalf("queued ticker payload affected observation: %+v", s)
		}
		return storageError
	})
	if err == nil || errors.Is(err, storageError) || saves != 1 || !state.Halted || state.StopReason != "storage_failure" ||
		len(state.Final.Records) != 1 || !state.Final.Records[0].Event.At.Equal(at) {
		t.Fatalf("failed save returned %s, saves=%d, err=%v", state.StopReason, saves, err)
	}
}

func TestQuoteRunnerPersistsCancellationWithoutReadingInputs(t *testing.T) {
	session, at := testQuoteSession(t, &sessionTestGate{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	saves := 0
	state, err := RunQuoteSession(ctx, session, make(chan SessionInput), make(chan time.Time), func() time.Time { return at }, func(s SessionState) error {
		saves++
		if !s.Halted || s.StopReason != "context_canceled" || len(s.Final.Orders) != 0 {
			t.Fatalf("invalid cancellation snapshot: %+v", s)
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || saves != 1 || !state.Halted || state.StopReason != "context_canceled" {
		t.Fatalf("cancellation returned %s, saves=%d, err=%v", state.StopReason, saves, err)
	}
}
