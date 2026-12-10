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
	"testing/synctest"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/capturehistory"
	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/telemetry"
)

func TestCollectorDoesNotAuthenticateAfterThePasswordWaitExceedsUntil(t *testing.T) {
	t.Chdir(t.TempDir())
	clock := &cliAlignedClock{at: time.Date(2026, 6, 22, 0, 0, 0, 0, time.UTC)}
	until := clock.at.Add(time.Minute)
	args := []string{"-symbols", "0000@1", "-password-stdin", "-until", until.Format(time.RFC3339)}
	client := &recorderStartupClient{}
	err := runWithSessionClock(t.Context(), args, alignedDelayedPassword{clock}, io.Discard,
		func(kabu.Environment) (session, error) { return client, nil }, clock)
	if err == nil || !strings.Contains(err.Error(), "認証を開始しません") || !client.closed || client.auths != 0 || client.reads != 0 {
		t.Fatalf("deadline crossed authentication: closed=%t auths=%d reads=%d err=%v", client.closed, client.auths, client.reads, err)
	}
	if got := telemetry.Observe("data", "test", time.Now()); got.State != "failed" || got.Saved != 0 {
		t.Fatalf("deadline failure lost on disk: %+v", got)
	}
}

func TestCollectorReleasesOwnerWhenLocalCredentialConfigurationIsAbsent(t *testing.T) {
	t.Chdir(t.TempDir())
	client := &recorderStartupClient{}
	input := strings.NewReader("synthetic-unused\n")
	before := input.Len()
	err := runWithSession(t.Context(), []string{"-symbols", "0000@1", "-onepassword"}, input, io.Discard,
		func(kabu.Environment) (session, error) { return client, nil })
	if err == nil || !strings.Contains(err.Error(), "ローカル設定がありません") || !client.closed || client.auths != 0 || client.reads != 0 || input.Len() != before {
		t.Fatalf("credential failure crossed startup boundary: closed=%t auths=%d reads=%d err=%v", client.closed, client.auths, client.reads, err)
	}
	if got := telemetry.Observe("data", "test", time.Now()); got.State != "failed" || got.Saved != 0 {
		t.Fatalf("missing credentials reported unexpected state: %+v", got)
	}
}

type collectorEndOutput struct {
	bytes.Buffer
	unavailable bool
}

func (w *collectorEndOutput) Write(p []byte) (int, error) {
	if w.unavailable && bytes.HasPrefix(p, []byte("終了日時に到達")) {
		return 0, io.ErrClosedPipe
	}
	return w.Buffer.Write(p)
}

func TestAlignedCollectorExitsAtUntilBeforeTheFirstRequest(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		failOutput  bool
	}{
		{"scheduled stop", "scheduled_end", false},
		{"cannot report scheduled stop", "failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				clock := capturehistory.WallClock{}
				start := clock.Now()
				until := start.Add(30 * time.Second)
				args := []string{"-symbols", "0000@1", "-history-symbols", "0000@1",
					"-history-minute-date", marketdata.Date(start), "-password-stdin", "-until", until.Format(time.RFC3339)}
				client := &cliAlignedSession{clock: &cliAlignedClock{at: start}}
				output := &collectorEndOutput{unavailable: tc.failOutput}
				err := runWithSessionClock(t.Context(), args, strings.NewReader("synthetic-only\n"), output,
					func(kabu.Environment) (session, error) { return client, nil }, clock)
				if tc.failOutput {
					if err == nil || !strings.Contains(err.Error(), "終了結果を出力できません") {
						t.Fatalf("lost terminal output failure: %v", err)
					}
				} else if err != nil || !strings.Contains(output.String(), "毎分履歴収集を終了しました") {
					t.Fatalf("scheduled end did not report completion of shutdown: %s, %v", output, err)
				}
				got := telemetry.Observe("data", "test", clock.Now())
				if !client.closed || client.auths != 1 || client.histories != 0 || client.snapshots != 0 || got.State != tc.state || got.Saved != 0 || !clock.Now().Equal(until) {
					t.Fatalf("incorrect scheduled stop: closed=%t auths=%d history=%d snapshots=%d status=%+v", client.closed, client.auths, client.histories, client.snapshots, got)
				}
			})
		})
	}
}

type boundedBootstrapSession struct {
	recorderStartupClient
	historyCalls int
	deadline     time.Time
}

func (s *boundedBootstrapSession) Board(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage(`{"Symbol":"0000","Exchange":1,"TradingVolume":0}`), nil
}

func (s *boundedBootstrapSession) TimeAndSales(ctx context.Context, _ string) (json.RawMessage, error) {
	s.historyCalls++
	s.deadline, _ = ctx.Deadline()
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestScheduledStartupHistoryUsesUntilAndPreservesItsPartialFile(t *testing.T) {
	t.Chdir(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		until := time.Now().Add(30 * time.Second)
		args := []string{"-symbols", "0000@1", "-history-symbols", "0000@1", "-password-stdin", "-until", until.Format(time.RFC3339)}
		client := &boundedBootstrapSession{}
		err := runWithSession(t.Context(), args, strings.NewReader("synthetic-only\n"), io.Discard,
			func(kabu.Environment) (session, error) { return client, nil })
		if !errors.Is(err, context.DeadlineExceeded) || !client.closed || client.auths != 1 || client.reads != 0 || client.historyCalls != 1 || !client.deadline.Equal(until) {
			t.Fatalf("history exceeded run deadline: auths=%d reads=%d history=%d deadline=%v err=%v", client.auths, client.reads, client.historyCalls, client.deadline, err)
		}
		archives, err := filepath.Glob("data/history/test/history-*.json")
		if err != nil || len(archives) != 1 {
			t.Fatalf("partial archive not saved: %v, %v", archives, err)
		}
		raw, err := os.ReadFile(archives[0])
		var archive capturehistory.Archive
		if err != nil || json.Unmarshal(raw, &archive) != nil || archive.Complete || archive.Error == "" {
			t.Fatalf("incorrect partial archive: %+v, %v", archive, err)
		}
		if got := telemetry.Observe("data", "test", time.Now()); got.State != "failed" || got.Saved != 0 {
			t.Fatalf("partial history unexpectedly certified a snapshot: %+v", got)
		}
	})
}
