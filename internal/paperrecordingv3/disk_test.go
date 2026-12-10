package paperrecordingv3

import (
	"path/filepath"
	"testing"
)

func TestFreeBytesReturnsErrorForUnavailablePath(t *testing.T) {
	dir := t.TempDir()
	if _, err := FreeBytes(dir); err != nil {
		t.Fatalf("disk space unavailable for the temporary directory: %v", err)
	}
	for _, path := range []string{filepath.Join(dir, "no-such-directory"), dir + "\x00"} {
		if available, err := FreeBytes(path); available != 0 || err == nil {
			t.Fatalf("unavailable path %q returned usable capacity: %d, %v", path, available, err)
		}
	}
}
