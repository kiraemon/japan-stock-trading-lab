package telemetry

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsPublicationLeavesBothFilesIntactWhenLockIsHeld(t *testing.T) {
	root := t.TempDir()
	source, destination := filepath.Join(root, "next.json"), filepath.Join(root, "current.json")
	for path, contents := range map[string]string{source: "next", destination: "current"} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := lockFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	done := make(chan error, 1)
	go func() { done <- publish(source, destination) }()
	select {
	case err := <-done:
		if err == nil || err.Error() != "状態記録のロックを取得できません" {
			t.Fatalf("replacement crossed the status lock: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("publication did not honor the lock wait bound")
	}
	for path, want := range map[string]string{source: "next", destination: "current"} {
		if raw, err := os.ReadFile(path); err != nil || string(raw) != want {
			t.Fatalf("lock failure changed %s: %q, %v", filepath.Base(path), raw, err)
		}
	}
}

func TestWindowsStatusFilesRejectInvalidPathAndMissingSource(t *testing.T) {
	root := t.TempDir()
	if file, err := openStatus(root + "\x00"); err == nil || file != nil {
		t.Fatalf("embedded NUL was accepted by the Windows status reader: %v", err)
	}
	target := filepath.Join(root, "status.json")
	if err := publish(filepath.Join(root, "absent.tmp"), target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source did not return its original publication error: %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source produced a destination: %v", err)
	}
}

func TestObservationWaitsForWindowsPublicationLock(t *testing.T) {
	root := t.TempDir()
	s, err := start(t.Context(), root, "test", 1, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Finish("interrupted") })
	readWhileLocked := func() Observation {
		unlock, err := lockFile(filepath.Join(root, "runtime", "test.json"))
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		observations := make(chan Observation, 1)
		go func() { observations <- Observe(root, "test", time.Now()) }()
		select {
		case observation := <-observations:
			return observation
		case <-time.After(5 * time.Second):
			t.Fatal("observation did not respect the lock wait bound")
			return Observation{}
		}
	}
	if got := readWhileLocked(); got.State != "unavailable" || got.StartedAt != nil {
		t.Fatalf("a locked status was exposed to the dashboard: %+v", got)
	}
	if got := Observe(root, "test", time.Now()); got.State != "active" || got.Phase != "starting" {
		t.Fatalf("releasing the lock changed the published status: %+v", got)
	}
}
