package telemetry

import (
	"path/filepath"
	"testing"
	"time"
)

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
