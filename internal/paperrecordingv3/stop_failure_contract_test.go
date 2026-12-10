package paperrecordingv3

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type segmentWriteAndCloseFailure struct {
	File
	armed *bool
}

func (f segmentWriteAndCloseFailure) Write(raw []byte) (int, error) {
	if *f.armed {
		n, err := f.File.Write(raw[:len(raw)/2])
		if err != nil {
			return n, err
		}
		return n, errors.New("synthetic partial segment write")
	}
	return f.File.Write(raw)
}

func (f segmentWriteAndCloseFailure) Close() error {
	err := f.File.Close()
	if err == nil && *f.armed {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestStopRecordsCloseFailureAfterUncertainWrite(t *testing.T) {
	options := smallOptions()
	armed := false
	options.Open = func(path string, flags int) (File, error) {
		f, err := os.OpenFile(path, flags, 0600)
		if err != nil {
			return nil, err
		}
		if filepath.Base(path) == segmentName(1) {
			return segmentWriteAndCloseFailure{File: f, armed: &armed}, nil
		}
		return f, nil
	}
	dir, writer := newSmall(t, options)
	appendN(t, writer, 1)
	armed = true
	if err := writer.Append(2, "synthetic", []byte(`{}`), nil); err == nil {
		t.Fatal("partial write was accepted")
	}
	zero := 0
	term, err := writer.Stop("synthetic_write_failure", Summary{AppliedSequence: 1, Unresolved: &zero}, []byte(`{}`), true)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "io_close" || failure.Operation != "uncertain_segment" || !failure.Uncertain {
		t.Fatalf("close of uncertain segment had unexpected result: %v", err)
	}
	if term.StorageSealed || term.RunComplete || !term.Stats.Uncertain || term.Stats.Sequence != 1 {
		t.Fatalf("partial write changed committed state: %+v", term)
	}
	emergency, err := ReadEmergency(dir)
	if err != nil || !emergency.ReportSaved || emergency.SealError != failure.Error() {
		t.Fatalf("emergency receipt lost the uncertain close: %+v, %v", emergency, err)
	}
	r := Recover(dir, RecoverOptions{})
	if r.StorageSealed || r.RunComplete || r.RestartAllowed || r.VerifiedSequence != 1 {
		t.Fatalf("recovery failed to keep only the verified prefix: %+v", r)
	}
}

func TestStopKeepsTerminalWhenEmergencyRecordExceedsItsBound(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 1)
	zero := 0
	summary := Summary{AppliedSequence: 1, Unresolved: &zero, Equity: strings.Repeat("1", EmergencyBytes)}
	term, err := writer.Stop("synthetic_emergency_limit", summary, []byte(`{}`), false)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "control_limit" || !term.StorageSealed || term.RunComplete {
		t.Fatalf("emergency limit was not reported with the available terminal: %+v, %v", term, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "emergency-1.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized emergency record was published: %v", err)
	}
	r := Recover(dir, RecoverOptions{})
	if !r.StorageSealed || r.RunComplete || r.RestartAllowed || r.VerifiedSequence != 1 || r.Terminal == nil {
		t.Fatalf("recovery lost evidence already sealed and saved: %+v", r)
	}
}

func TestInvalidRecordingLimitsFailBeforeSessionClaim(t *testing.T) {
	options := smallOptions()
	options.Limits.ReserveBytes = options.Limits.ReportBytes - 1
	options.Free = func(string) (uint64, error) {
		t.Fatal("invalid reserve limit reached disk check")
		return 0, nil
	}
	dir := filepath.Join(t.TempDir(), "recording")
	w, err := New(dir, "synthetic", "fixture", []byte(`{}`), options)
	var failure *Failure
	if w != nil || !errors.As(err, &failure) || failure.Code != "header_input" {
		t.Fatalf("invalid reserve limit was admitted: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid reserve limit left a session claim: %v", err)
	}
}
