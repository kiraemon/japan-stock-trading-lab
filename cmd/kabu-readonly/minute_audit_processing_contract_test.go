package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/capturehistory"
	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func captureOneAuditFixture(t *testing.T, directory string) capturehistory.AlignedRound {
	t.Helper()
	const date = "2026-06-22"
	clock := &cliAlignedClock{at: marketdata.Clock(date, 9, 0)}
	reader := &minuteAuditSession{cliAlignedSession: cliAlignedSession{clock: clock}}
	stop := errors.New("stop synthetic fixture after one round")
	var captured capturehistory.AlignedRound
	err := capturehistory.RunAligned(t.Context(), reader, capturehistory.AlignedOptions{
		Date: date, Environment: kabu.Test, Symbols: []string{"0000@1"}, Directory: directory, Clock: clock,
		ProcessRound: func(_ context.Context, round capturehistory.AlignedRound) (string, error) {
			captured = round
			return "", nil
		},
		AfterRound: func(context.Context) error { return stop },
	}, io.Discard)
	if !errors.Is(err, stop) || !captured.RawCompleted || len(captured.Captures) != 1 {
		t.Fatalf("could not capture the synthetic original: %+v, %v", captured, err)
	}
	return captured
}

func TestMinuteAuditStopsAndRetainsEvidenceAcrossProcessingClockBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		frames       int
		cancelAt     int
		change       func(*capturehistory.AlignedRound, *[3]time.Time)
	}{
		{"canceled before reading", "processing_interrupted", 0, 0, nil},
		{"clock reverses before offering candidate", "observation_clock_reversed", 0, -1, func(r *capturehistory.AlignedRound, at *[3]time.Time) {
			at[1] = r.RawCompletedAt.Add(-time.Nanosecond)
		}},
		{"late candidate", "processing_deadline_exceeded", 1, -1, func(r *capturehistory.AlignedRound, at *[3]time.Time) {
			at[1] = r.Deadline.Add(time.Nanosecond)
			at[2] = at[1]
		}},
		{"earlier candidate does not satisfy expected minute", "expected_minute_not_enumerated", 1, -1, func(r *capturehistory.AlignedRound, _ *[3]time.Time) {
			r.MinuteStart = r.MinuteStart.Add(time.Minute)
		}},
		{"clock reverses before report save", "observation_clock_reversed", 1, -1, func(_ *capturehistory.AlignedRound, at *[3]time.Time) {
			at[2] = at[1].Add(-time.Nanosecond)
		}},
		{"report prepared past deadline", "processing_deadline_exceeded", 1, -1, func(r *capturehistory.AlignedRound, at *[3]time.Time) {
			at[2] = r.Deadline.Add(time.Nanosecond)
		}},
		{"canceled before report save", "processing_interrupted", 1, 2, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			round := captureOneAuditFixture(t, dir)
			original := filepath.Join(dir, round.Captures[0].File)
			before, err := os.ReadFile(original)
			if err != nil {
				t.Fatal(err)
			}
			base := round.RawCompletedAt
			at := [3]time.Time{base.Add(time.Millisecond), base.Add(2 * time.Millisecond), base.Add(3 * time.Millisecond)}
			if tc.change != nil {
				tc.change(&round, &at)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			call := 0
			audit, err := newMinuteAudit(round.Date, "test", round.Symbols, dir, func() time.Time {
				if call == tc.cancelAt {
					cancel()
				}
				stamp := at[call]
				call++
				return stamp
			})
			if err != nil {
				t.Fatal(err)
			}
			path, err := audit(ctx, round)
			if err == nil || path == "" || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("invalid audit reported %q, %v", path, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, path))
			var report minuteAuditReport
			if err != nil || json.Unmarshal(raw, &report) != nil ||
				report.ErrorCode != tc.reason || len(report.Frames) != tc.frames || report.StrategyEligible || report.ExecutionIncluded {
				t.Fatalf("stop reason or evidence lost: %+v, %v", report, err)
			}
			if after, err := os.ReadFile(original); err != nil || !bytes.Equal(before, after) {
				t.Fatalf("original capture changed: %v", err)
			}
			if path, err := audit(t.Context(), round); path != "" || err == nil {
				t.Fatalf("stopped audit resumed: %q, %v", path, err)
			}
		})
	}
}

func TestMinuteAuditStopsIfItCannotPublishTheReport(t *testing.T) {
	dir := t.TempDir()
	round := captureOneAuditFixture(t, dir)
	blocked := filepath.Join(dir, "not-a-directory")
	original := []byte("synthetic file obstruction")
	if err := os.WriteFile(blocked, original, 0600); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return round.RawCompletedAt }
	if _, err := newMinuteAudit(round.Date, "unknown", round.Symbols, dir, now); err == nil {
		t.Fatal("invalid audit environment admitted")
	}
	audit, err := newMinuteAudit(round.Date, "test", round.Symbols, blocked, now)
	if err != nil {
		t.Fatal(err)
	}
	round.RawCompleted = false
	if result, err := audit(t.Context(), round); result != "" || err == nil || !strings.Contains(err.Error(), "保存先を作成できません") {
		t.Fatalf("audit report save failure was lost: %q, %v", result, err)
	}
	if result, err := audit(t.Context(), round); result != "" || err == nil || !strings.Contains(err.Error(), "再開しません") {
		t.Fatalf("audit resumed after failing to save: %q, %v", result, err)
	}
	if after, err := os.ReadFile(blocked); err != nil || !bytes.Equal(after, original) {
		t.Fatalf("audit overwrote the current file: %v", err)
	}
}
