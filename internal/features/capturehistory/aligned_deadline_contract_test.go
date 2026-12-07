package capturehistory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestWallClockWaitsToTargetAndHonorsCancellationBetweenChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := WallClock{}
		target := clock.Now().Add(2500 * time.Millisecond)
		if err := clock.WaitUntil(t.Context(), target); err != nil || !clock.Now().Equal(target) {
			t.Fatalf("wait for target returned %v at %v, want %v", err, clock.Now(), target)
		}
		deadline := clock.Now().Add(1500 * time.Millisecond)
		ctx, cancel := context.WithDeadline(t.Context(), deadline)
		defer cancel()
		if err := clock.WaitUntil(ctx, deadline.Add(time.Hour)); !errors.Is(err, context.DeadlineExceeded) || !clock.Now().Equal(deadline) {
			t.Fatalf("wait for canceled schedule returned %v at %v, want deadline %v", err, clock.Now(), deadline)
		}
	})
}

func TestAlignedDoesNotStartWithCanceledContextOrUnknownEnvironment(t *testing.T) {
	options, _, reader := alignedOptions(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	invalid := options
	invalid.Clock = nil
	if err := RunAligned(ctx, reader, invalid, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled startup returned %v", err)
	}
	invalid = options
	invalid.Environment = "unrecognized"
	if err := RunAligned(t.Context(), reader, invalid, io.Discard); err == nil {
		t.Fatal("unknown environment started collection")
	}
	if reader.calls != 0 || len(rounds(t, options.Directory)) != 0 {
		t.Fatalf("rejected startup read or published: reads=%d", reader.calls)
	}
}

type captureSavedOutput struct {
	onSaved func()
}

func (w captureSavedOutput) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("履歴保存:")) {
		w.onSaved()
	}
	return len(p), nil
}

func TestAlignedRejectsInvalidTimingBetweenOriginalSaveAndProcessing(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		onNow      int
		advance    time.Duration
		rawOnTime  bool
	}{
		{"round completion ran past deadline", "raw_deadline_exceeded", 1, 8 * time.Second, false},
		{"processing starts at deadline", "processing_deadline_exceeded", 2, 7250 * time.Millisecond, true},
		{"clock reverses before processing", "observation_clock_reversed", 2, -time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, clock, reader := alignedOptions(t)
			options.Symbols = options.Symbols[:1]
			processCalls, normalCalls := 0, 0
			options.ProcessRound = func(context.Context, AlignedRound) (string, error) {
				processCalls++
				return "", nil
			}
			options.AfterRound = func(context.Context) error {
				normalCalls++
				return nil
			}
			afterSave := captureSavedOutput{onSaved: func() {
				remaining := tc.onNow
				clock.onNow = func(c *alignedTestClock) {
					remaining--
					if remaining == 0 {
						c.at = c.at.Add(tc.advance)
					}
				}
			}}
			err := RunAligned(t.Context(), reader, options, afterSave)
			if err == nil || reader.calls != 3 || len(clock.waits) != 1 || processCalls != 0 || normalCalls != 0 {
				t.Fatalf("invalid timing continued: err=%v, reads=%d, waits=%d, process=%d, normal=%d", err, reader.calls, len(clock.waits), processCalls, normalCalls)
			}
			saved := rounds(t, options.Directory)
			if len(saved) != 1 {
				t.Fatalf("expected one saved round: %+v", saved)
			}
			r := saved[0]
			if r.ErrorCode != tc.code || r.RawCompleted != tc.rawOnTime || r.RawOnTime != tc.rawOnTime || r.ProcessingOnTime || len(r.Captures) != 1 {
				t.Fatalf("wrong timing evidence: %+v", r)
			}
			archive, err := os.ReadFile(filepath.Join(options.Directory, r.Captures[0].File))
			if err != nil || len(archive) == 0 || !r.Captures[0].Complete {
				t.Fatalf("original response missing after deadline rejection: %v", err)
			}
		})
	}
}

type blockedHistoryRequest struct {
	calls int
}

func (r *blockedHistoryRequest) Board(ctx context.Context, _ string) (json.RawMessage, error) {
	r.calls++
	<-ctx.Done()
	return nil, ctx.Err()
}

func (*blockedHistoryRequest) TimeAndSales(context.Context, string) (json.RawMessage, error) {
	return nil, errors.New("unexpected history request")
}

func TestAlignedRecordsExhaustedRequestBudgetAndKeepsPartialArchive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		options, clock, _ := alignedOptions(t)
		reader := &blockedHistoryRequest{}
		err := RunAligned(t.Context(), reader, options, io.Discard)
		if !errors.Is(err, context.DeadlineExceeded) || reader.calls != 1 || len(clock.waits) != 1 {
			t.Fatalf("request budget failure returned %v, reads=%d, waits=%d", err, reader.calls, len(clock.waits))
		}
		saved := rounds(t, options.Directory)
		if len(saved) != 1 || saved[0].ErrorCode != "raw_deadline_exceeded" || saved[0].RawOnTime || len(saved[0].Captures) != 1 {
			t.Fatalf("timeout evidence lost: %+v", saved)
		}
		record := saved[0].Captures[0]
		raw, err := os.ReadFile(filepath.Join(options.Directory, record.File))
		var archive Archive
		if err != nil || json.Unmarshal(raw, &archive) != nil || archive.Complete || archive.Error == "" || record.Complete {
			t.Fatalf("partial original was discarded or marked complete: %+v, %v", archive, err)
		}
	})
}
