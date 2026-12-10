package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/capturehistory"
	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
	"github.com/kiraemon/japan-stock-trading-lab/internal/telemetry"
)

type periodicHistoryClient struct {
	historySession
	events      []string
	refreshFail bool
}

func (s *periodicHistoryClient) Authenticate(ctx context.Context, password string) error {
	s.events = append(s.events, "auth")
	return s.historySession.Authenticate(ctx, password)
}

func (s *periodicHistoryClient) TimeAndSales(ctx context.Context, symbol string) (json.RawMessage, error) {
	s.events = append(s.events, "history")
	s.historyFailure = s.refreshFail && s.historyCalls > 0
	return s.historySession.TimeAndSales(ctx, symbol)
}

func (s *periodicHistoryClient) Cash(ctx context.Context) (json.RawMessage, error) {
	s.events = append(s.events, "snapshot")
	return s.historySession.Cash(ctx)
}

func TestCollectorRefreshUsesOriginalOwnerAndStopsAfterPartialHistory(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		failure     bool
		order       []string
	}{
		{"complete refresh", "completed", false, []string{"auth", "history", "snapshot", "history", "snapshot"}},
		{"failed refresh", "failed", true, []string{"auth", "history", "snapshot", "history"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				client := &periodicHistoryClient{refreshFail: tc.failure}
				opens := 0
				args := []string{"-symbols", "7203@1", "-history-symbols", "7203@1", "-password-stdin",
					"-history-every", "1m", "-interval", "1m", "-count", "2"}
				err := runWithSession(t.Context(), args, strings.NewReader("synthetic-only\n"), io.Discard,
					func(kabu.Environment) (session, error) { opens++; return client, nil })
				if (err != nil) != tc.failure || opens != 1 || !client.closed || !slices.Equal(client.events, tc.order) {
					t.Fatalf("periodic history did not share and release the collection session: %v, opens=%d, closed=%t, err=%v",
						client.events, opens, client.closed, err)
				}
				histories, _ := filepath.Glob("data/history/test/history-*.json")
				if len(histories) != 2 {
					t.Fatalf("expected initial and periodic archives: %v", histories)
				}
				partial := 0
				for _, path := range histories {
					raw, err := os.ReadFile(path)
					var archive capturehistory.Archive
					if err != nil || json.Unmarshal(raw, &archive) != nil {
						t.Fatalf("unreadable history archive: %v", err)
					}
					if !archive.Complete {
						partial++
						if archive.Error == "" {
							t.Fatal("partial archive did not retain its error")
						}
					}
				}
				snapshots, _ := filepath.Glob("data/test/snapshot-*.json")
				wantSnapshots, wantPartial := 2, 0
				if tc.failure {
					wantSnapshots, wantPartial = 1, 1
				}
				view := telemetry.Observe("data", "test", time.Now())
				if partial != wantPartial || len(snapshots) != wantSnapshots || view.State != tc.state || view.Saved != wantSnapshots {
					t.Fatalf("incorrect refresh evidence: partial=%d snapshots=%d status=%+v", partial, len(snapshots), view)
				}
			})
		})
	}
}

type slowSyntheticAuthentication struct{ recorderStartupClient }

func (s *slowSyntheticAuthentication) Authenticate(ctx context.Context, password string) error {
	time.Sleep(31 * time.Second)
	return s.recorderStartupClient.Authenticate(ctx, password)
}

func TestCollectorRechecksOrdinaryDeadlineAfterAuthentication(t *testing.T) {
	t.Chdir(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		until := time.Now().Add(30 * time.Second)
		args := []string{"-symbols", "0000@1", "-password-stdin", "-until", until.Format(time.RFC3339)}
		client := &slowSyntheticAuthentication{}
		err := runWithSession(t.Context(), args, strings.NewReader("synthetic-only\n"), io.Discard,
			func(kabu.Environment) (session, error) { return client, nil })
		if err == nil || !strings.Contains(err.Error(), "収集を開始しません") || !client.closed || client.auths != 1 || client.reads != 0 {
			t.Fatalf("collector used an owner after the run deadline: %+v, %v", client, err)
		}
		if view := telemetry.Observe("data", "test", time.Now()); view.State != "failed" || view.Saved != 0 {
			t.Fatalf("expired startup reported unexpected status: %+v", view)
		}
	})
}

func TestPasswordReadOnCanceledContextDoesNotConsumeInput(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if value, err := readPassword(ctx, unreadableInput{t}); value != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read returned value or wrong error: %v", err)
	}
}

type obstructedStatusAfterRead struct {
	recorderStartupClient
	t      *testing.T
	status string
}

func (s *obstructedStatusAfterRead) Cash(ctx context.Context) (json.RawMessage, error) {
	if err := os.Remove(s.status); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Mkdir(s.status, 0700); err != nil {
		s.t.Fatal(err)
	}
	return s.recorderStartupClient.Cash(ctx)
}

func TestCollectorClosesOwnerIfStatusWriteFailsAfterSavingSnapshot(t *testing.T) {
	t.Chdir(t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		client := &obstructedStatusAfterRead{t: t, status: filepath.Join("data", "runtime", "test.json")}
		args := []string{"-symbols", "0000@1", "-password-stdin", "-count", "2", "-interval", "1s"}
		err := runWithSession(t.Context(), args, strings.NewReader("synthetic-only\n"), io.Discard,
			func(kabu.Environment) (session, error) { return client, nil })
		if err == nil || !strings.Contains(err.Error(), "状態記録を確定できません") ||
			!client.closed || client.auths != 1 || client.reads != 1 {
			t.Fatalf("collector did not stop at failed status write: closed=%t auths=%d reads=%d err=%v",
				client.closed, client.auths, client.reads, err)
		}
		snapshots, _ := filepath.Glob("data/test/snapshot-*.json")
		if len(snapshots) != 1 {
			t.Fatalf("already saved snapshot was lost or another read took place: %v", snapshots)
		}
		raw, err := os.ReadFile(snapshots[0])
		if err != nil || !json.Valid(raw) {
			t.Fatalf("saved snapshot could not be read: %v", err)
		}
		if files, _ := filepath.Glob("data/sessions/*/run-*.json"); len(files) != 0 {
			t.Fatalf("failed terminal status produced a summary: %v", files)
		}
	})
}
