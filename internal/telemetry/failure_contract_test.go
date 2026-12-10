package telemetry

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartRejectsInvalidSettingsAndCanceledParentBeforeWriting(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		environment string
		planned     int
	}{
		{"wrong", 1}, {"test", 0}, {"production", 10001},
	} {
		if session, err := Start(t.Context(), root, tc.environment, tc.planned); session != nil || err == nil {
			t.Fatalf("invalid settings started a telemetry session: %+v, %v", session, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if session, err := Start(ctx, root, "test", 1); session != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled parent returned %+v, %v", session, err)
	}
	if _, err := os.Stat(filepath.Join(root, "runtime")); !os.IsNotExist(err) {
		t.Fatalf("rejected startup created files: %v", err)
	}
	if got := Observe(root, "unknown", time.Now()); got.State != "unavailable" || got.StartedAt != nil {
		t.Fatalf("unrecognized environment exposed status: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(root, "runtime"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if session, err := Start(t.Context(), root, "test", 1); session != nil || err == nil || !strings.Contains(err.Error(), "保存先を作成できません") {
		t.Fatalf("obstructed startup returned %+v, %v", session, err)
	}
}

func TestHeartbeatFailureCancelsWorkAndPreventsCompletedStatus(t *testing.T) {
	root := t.TempDir()
	s, err := start(t.Context(), root, "test", 1, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Finish("failed") })
	path := filepath.Join(root, "runtime", "test.json")
	obstruct := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := os.Remove(path); err != nil {
			return err
		}
		return os.Mkdir(path, 0700)
	}
	if err := obstruct(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("failed heartbeat did not cancel collection")
	}
	failure := s.Err()
	if failure == nil || !errors.Is(s.Saved(true), failure) || !errors.Is(s.Phase("authenticating"), failure) {
		t.Fatalf("heartbeat failure did not block subsequent writes: %v", failure)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish("completed"); !errors.Is(err, failure) {
		t.Fatalf("finish hid the original heartbeat failure: %v", err)
	}
	if got := Observe(root, "test", time.Now()); got.State != "failed" || got.Saved != 0 || got.Planned != 1 {
		t.Fatalf("failed heartbeat was published as a normal run: %+v", got)
	}
}

func TestFinishRejectsUnknownStatusWithoutPublishingATerminalRecord(t *testing.T) {
	root := t.TempDir()
	s, err := start(t.Context(), root, "test", 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Finish("interrupted") })
	if err := s.Finish("unknown"); err == nil || !strings.Contains(err.Error(), "終了状態が不正") {
		t.Fatalf("unknown terminal status returned %v", err)
	}
	if got := Observe(root, "test", time.Now()); got.State != "active" {
		t.Fatalf("an invalid transition wrote a terminal state: %+v", got)
	}
	if paths, err := filepath.Glob(filepath.Join(root, "sessions", "*", "run-*.json")); err != nil || len(paths) != 0 {
		t.Fatalf("an invalid transition produced a summary: %v, %v", paths, err)
	}
}

func TestHeartbeatAlreadyScheduledAtFailureCannotRepublishActiveState(t *testing.T) {
	root := t.TempDir()
	s, err := start(t.Context(), root, "test", 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Finish("interrupted") })
	path := filepath.Join(root, "runtime", "test.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	failure := s.Phase("collecting")
	if failure == nil || !errors.Is(s.Context().Err(), context.Canceled) {
		t.Fatalf("status write did not cancel work: %v", failure)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// A ticker case selected before cancellation can reach the heartbeat
	// after the write above has failed and released the session lock.
	s.heartbeat()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("late heartbeat recreated runtime status: %v", err)
	}
	if err := s.Finish("completed"); !errors.Is(err, failure) {
		t.Fatalf("late heartbeat displaced the original failure: %v", err)
	}
	if got := Observe(root, "test", time.Now()); got.State != "failed" {
		t.Fatalf("failure published as a healthy session: %+v", got)
	}
}
