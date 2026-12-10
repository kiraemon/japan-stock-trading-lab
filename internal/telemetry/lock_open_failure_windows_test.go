package telemetry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsStatusLockRejectsUnresolvablePathBeforeOpeningMutex(t *testing.T) {
	path := "invalid" + string(rune(0)) + "path"
	calls := 0
	unlock, err := lockFileWithMutex(path, func(string) uintptr {
		calls++
		return 0
	})
	if unlock != nil || err == nil || err.Error() != "状態記録のパスを確認できません" || calls != 0 {
		t.Fatalf("unresolvable path reached the lock: %d, %v", calls, err)
	}
}

func TestWindowsStatusLockReportsFailedOpenAndPreservesLockIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	var name string
	unlock, err := lockFileWithMutex(path, func(value string) uintptr {
		name = value
		return 0
	})
	const prefix = "Global\\JSA.Status."
	if unlock != nil || err == nil || err.Error() != "状態記録のロックを開けません" ||
		!strings.HasPrefix(name, prefix) || len(name) != len(prefix)+32 || strings.Contains(name, "state.json") {
		t.Fatalf("lock failure leaked its path or returned ownership: %q, %v", name, err)
	}
	release, err := lockFile(path)
	if err != nil {
		t.Fatalf("real mutex could not be acquired after simulated failure: %v", err)
	}
	release()
}

func TestWindowsObserveDoesNotTreatStatusOpenFailureAsUnrecorded(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "runtime", "test.json")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if f, err := openStatus(path); f != nil || err == nil || errors.Is(err, os.ErrNotExist) {
		if f != nil {
			f.Close()
		}
		t.Fatalf("status directory did not produce an open failure: %v", err)
	}
	if got := Observe(root, "test", time.Now()); got.State != "unavailable" ||
		got.UpdatedAt != nil || got.StartedAt != nil || got.Phase != "" {
		t.Fatalf("invalid status path exposed a status observation: %+v", got)
	}
}
