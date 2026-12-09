package paperrecordingv3

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failedRecoveryInventory struct {
	read, closed bool
}

func (d *failedRecoveryInventory) ReadDir(int) ([]os.DirEntry, error) {
	d.read = true
	return nil, errors.New("synthetic directory iteration failure")
}

func (d *failedRecoveryInventory) Close() error {
	d.closed = true
	return nil
}

func TestRecoveryRejectsInventoryUnavailableAfterHeaderValidation(t *testing.T) {
	dir, w := newSmall(t, smallOptions())
	appendN(t, w, 1)
	finish(t, w)
	for _, stage := range []string{"open", "iterate"} {
		t.Run(stage, func(t *testing.T) {
			inventory := &failedRecoveryInventory{}
			r := recoverWithInventory(dir, RecoverOptions{}, func(path string) (recoveryDirectory, error) {
				if path != dir {
					t.Fatalf("unexpected inventory path: %s", path)
				}
				if stage == "open" {
					return nil, errors.New("synthetic directory open failure")
				}
				return inventory, nil
			})
			if r.Issue != "directory_unreadable" || r.HeaderSHA != w.headerSHA ||
				r.VerifiedSequence != 0 || r.StorageSealed || r.RunComplete || r.RestartAllowed {
				t.Fatalf("incomplete inventory provided a certified result: %+v", r)
			}
			if iterating := stage == "iterate"; inventory.read != iterating || inventory.closed != iterating {
				t.Fatalf("unexpected directory lifecycle: %+v", inventory)
			}
		})
	}
}

func TestCompressedSegmentCannotDecodeIfFileDisappearsAfterHashCheck(t *testing.T) {
	dir, w := newSmall(t, smallOptions())
	appendN(t, w, 1)
	finish(t, w)
	if err := ArchiveClosed(dir, 1); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, segmentName(1)+".gz")
	files := systemArchiveFiles()
	checked := false
	files.hash = func(name string) (string, int64, error) {
		if name != path {
			t.Fatalf("unexpected compressed path: %s", name)
		}
		checked = true
		return HashFile(name)
	}
	files.open = func(name string) (io.ReadCloser, error) {
		if !checked || name != path {
			t.Fatalf("decoder attempted to open before validation: %s", name)
		}
		return nil, os.ErrNotExist
	}
	input, err := openCompressedWithFiles(dir, w.header, 1, files)
	if input != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified filename without a readable body was accepted: %v, %v", input, err)
	}
	if r := Recover(dir, RecoverOptions{}); !r.RunComplete || r.VerifiedSequence != 1 {
		t.Fatalf("an unavailable compressed input changed the raw recording: %+v", r)
	}
}

func TestFooterReserveFailureLeavesSeparateStopEvidenceWithoutCertifyingSeal(t *testing.T) {
	dir, w := newSmall(t, smallOptions())
	appendN(t, w, 1)
	// Model a quota already exhausted at seal time without writing past
	// the limit. The writer must still attempt both separate stop reports.
	w.options.Limits.RawBytes = w.stats.StoredBytes
	t.Cleanup(func() {
		if w.file != nil {
			_ = w.file.Close()
		}
	})
	unresolved := 0
	term, err := w.Stop("synthetic_exhausted_footer_budget", Summary{AppliedSequence: 1, Unresolved: &unresolved}, []byte(`{}`), true)
	if err == nil || !strings.Contains(err.Error(), "footer_reserve") ||
		term.StorageSealed || term.RunComplete || term.Stats.Sequence != 1 {
		t.Fatalf("footer cap was treated as sealed storage: %+v, %v", term, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("footer failure left a sealed manifest: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "terminal.json"))
	var control Control
	var saved Terminal
	if err != nil || json.Unmarshal(body, &control) != nil || Hash(control.Body) != control.SHA256 ||
		json.Unmarshal(control.Body, &saved) != nil || saved.RunComplete ||
		!strings.Contains(saved.SealError, "footer_reserve") {
		t.Fatalf("separate stop report is missing or lost the limit failure: %+v, %v", saved, err)
	}
	emergency, err := ReadEmergency(dir)
	if err != nil || !emergency.ReportSaved || !strings.Contains(emergency.SealError, "footer_reserve") {
		t.Fatalf("separate emergency record did not retain footer failure: %+v, %v", emergency, err)
	}
}
