package paperrecordingv3

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecoveryOnlyAdvancesThroughEventsAcceptedByTheConsumer(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 4)
	finish(t, writer)
	_, _, header, err := ReadHeader(dir)
	if err != nil {
		t.Fatal(err)
	}
	var seen []uint64
	apply := func(record Body) error {
		seen = append(seen, record.Sequence)
		if record.Sequence == 3 {
			return errors.New("synthetic consumer rejected this event")
		}
		return nil
	}

	wrong := Recover(dir, RecoverOptions{ExpectedHeaderSHA: Hash([]byte("other session")), Apply: apply})
	if wrong.Issue != "header_binding" || wrong.VerifiedSequence != 0 || len(seen) != 0 {
		t.Fatalf("events escaped an unbound recording: %+v, events=%v", wrong, seen)
	}
	prefix := Recover(dir, RecoverOptions{ExpectedHeaderSHA: header, Apply: apply})
	if prefix.Issue != "event_semantics_or_apply" || prefix.VerifiedSequence != 2 ||
		prefix.ClosedSegments != 0 || prefix.StorageSealed || prefix.RunComplete || prefix.RestartAllowed ||
		!slices.Equal(seen, []uint64{1, 2, 3}) {
		t.Fatalf("recovery advanced past the rejected event: %+v, events=%v", prefix, seen)
	}
	again := Recover(dir, RecoverOptions{ExpectedHeaderSHA: header})
	if again.Issue != "" || again.VerifiedSequence != 4 || !again.RunComplete {
		t.Fatalf("a failed read changed the original recording: %+v", again)
	}
}

func TestRecoveryRequiresAllSealedSessionEvidence(t *testing.T) {
	tests := []struct {
		name       string
		issue      string
		sealed     bool
		fullPrefix bool
		change     func(*testing.T, string, Stats)
	}{
		{"missing_last_segment", "manifest_binding", false, false, func(t *testing.T, dir string, stats Stats) {
			path := filepath.Join(dir, segmentName(stats.Segments))
			if err := os.Rename(path, path+".fixture"); err != nil {
				t.Fatal(err)
			}
		}},
		{"invalid_snapshot_hash", "terminal_binding", true, true, func(t *testing.T, dir string, _ Stats) {
			rewriteRecoveryTerminal(t, dir, func(terminal *Terminal) { terminal.SnapshotSHA = Hash([]byte("wrong snapshot")) })
		}},
		{"terminal_claims_restart", "terminal_binding", true, true, func(t *testing.T, dir string, _ Stats) {
			rewriteRecoveryTerminal(t, dir, func(terminal *Terminal) { terminal.RestartAllowed = true })
		}},
		{"missing_emergency_confirmation", "terminal_durability_or_emergency_unconfirmed", true, true, func(t *testing.T, dir string, _ Stats) {
			moved := false
			for _, name := range []string{"emergency-0.json", "emergency-1.json"} {
				path := filepath.Join(dir, name)
				err := os.Rename(path, path+".fixture")
				if err == nil {
					moved = true
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			if !moved {
				t.Fatal("fixture has no emergency evidence")
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir, writer := newSmall(t, smallOptions())
			appendN(t, writer, 20)
			finish(t, writer)
			if writer.Stats().Segments < 2 {
				t.Fatal("fixture has no closed prefix")
			}
			test.change(t, dir, writer.Stats())
			recovery := Recover(dir, RecoverOptions{})
			if recovery.Issue != test.issue || recovery.Status != "incomplete" || recovery.StorageSealed != test.sealed ||
				recovery.RunComplete || recovery.RestartAllowed {
				t.Fatalf("invalid evidence was treated as a finished session: %+v", recovery)
			}
			if test.fullPrefix && recovery.VerifiedSequence != 20 {
				t.Fatalf("valid events were lost: %+v", recovery)
			}
			if !test.fullPrefix && (recovery.VerifiedSequence == 0 || recovery.VerifiedSequence >= 20 ||
				recovery.ClosedSegments != writer.Stats().Segments-1) {
				t.Fatalf("the missing tail was counted or the valid prefix lost: %+v", recovery)
			}
		})
	}
}

func rewriteRecoveryTerminal(t *testing.T, dir string, change func(*Terminal)) {
	t.Helper()
	path := filepath.Join(dir, "terminal.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var control Control
	var terminal Terminal
	if err := json.Unmarshal(raw, &control); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(control.Body, &terminal); err != nil {
		t.Fatal(err)
	}
	change(&terminal)
	control.Body, err = json.Marshal(terminal)
	if err != nil {
		t.Fatal(err)
	}
	control.SHA256 = Hash(control.Body)
	raw, err = json.Marshal(control)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}
