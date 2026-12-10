package paperrecordingv3

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidEventStopsRecordingAtTheLastAcceptedSequence(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		event, body  []byte
	}{
		{"duplicate_event_key", "event_input", []byte(`{"id":1,"id":2}`), nil},
		{"too_deep", "event_input", []byte(bytes.Repeat([]byte("["), 34)), nil},
		{"oversized_body", "event_input", []byte(`{}`), bytes.Repeat([]byte("a"), (1<<20)+1)},
		{"cannot_fit_empty_segment", "record_exceeds_segment", []byte(`{}`), bytes.Repeat([]byte("b"), 15<<10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, writer := newSmall(t, smallOptions())
			appendN(t, writer, 1)
			var failure *Failure
			if err := writer.Append(2, "synthetic", tc.event, tc.body); !errors.As(err, &failure) || failure.Code != tc.reason {
				t.Fatalf("append returned %v, want %s", err, tc.reason)
			}
			if err := writer.Append(2, "synthetic", []byte(`{}`), nil); !errors.As(err, &failure) || failure.Code != "writer_stopped" {
				t.Fatalf("recording resumed after rejected event: %v", err)
			}
			zero := 0
			term, err := writer.Stop("test-fault", Summary{AppliedSequence: 1, Unresolved: &zero}, []byte(`{}`), true)
			if err != nil || term.RunComplete || !term.StorageSealed || term.Stats.Sequence != 1 {
				t.Fatalf("invalid event changed terminal evidence: %+v, %v", term, err)
			}
			if replay := Recover(dir, RecoverOptions{}); replay.Issue != "" || replay.RunComplete || replay.VerifiedSequence != 1 {
				t.Fatalf("replay failed to preserve the accepted prefix: %+v", replay)
			}
		})
	}
}

func TestInvalidSnapshotCannotCertifyCompletionOfSealedRecording(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 1)
	zero := 0
	summary := Summary{AppliedSequence: 1, Unresolved: &zero}
	term, err := writer.Stop("normal", summary, []byte(`{"position":0,"position":1}`), true)
	if err != nil || term.RunComplete || !term.StorageSealed || term.SnapshotError != "snapshot_missing_invalid_or_limit" || term.SnapshotSHA != "" {
		t.Fatalf("invalid snapshot certified completion: %+v, %v", term, err)
	}
	if replay := Recover(dir, RecoverOptions{}); replay.RunComplete || replay.VerifiedSequence != 1 || replay.RestartAllowed {
		t.Fatalf("replay promoted an invalid snapshot: %+v", replay)
	}
	var failure *Failure
	if _, err := writer.Stop("repeat", summary, []byte(`{}`), true); !errors.As(err, &failure) || failure.Code != "already_stopped" {
		t.Fatalf("second stop returned %v", err)
	}
}

func TestStopPreservesExistingEmergencyEvidence(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 1)
	emergency := filepath.Join(dir, "emergency-1.json")
	original := []byte(`{"synthetic_existing":"untouched"}`)
	if err := os.WriteFile(emergency, original, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := writer.Stop("normal", Summary{AppliedSequence: 1}, []byte(`{}`), true)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "io_open" {
		t.Fatalf("stop did not report the failed emergency publication: %v", err)
	}
	if after, err := os.ReadFile(emergency); err != nil || !bytes.Equal(after, original) {
		t.Fatalf("stop overwrote existing emergency evidence: %q, %v", after, err)
	}
	if r := Recover(dir, RecoverOptions{}); r.Issue != "terminal_durability_or_emergency_unconfirmed" ||
		!r.StorageSealed || r.VerifiedSequence != 1 || r.RunComplete || r.RestartAllowed {
		t.Fatalf("terminal was accepted without independent emergency evidence: %+v", r)
	}
}
