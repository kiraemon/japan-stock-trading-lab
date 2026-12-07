package paperrecordingv3

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRolloverFailurePreservesPreviouslyDurableEvents(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		uncertain  bool
	}{
		{"cannot create the next segment", "io_open", false},
		{"cannot write the current footer", "io_write", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := smallOptions()
			armed := false
			options.Open = func(path string, flags int) (File, error) {
				if filepath.Base(path) == segmentName(2) {
					return nil, errors.New("synthetic open failure")
				}
				file, err := os.OpenFile(path, flags, 0600)
				if err != nil {
					return nil, err
				}
				if tc.uncertain && filepath.Base(path) == segmentName(1) {
					return faultFile{file, "write", &armed}, nil
				}
				return file, nil
			}
			dir, writer := newSmall(t, options)
			body := bytes.Repeat([]byte("x"), 3200)
			for seq := uint64(1); seq <= 2; seq++ {
				if err := writer.Append(seq, "synthetic", []byte("{}"), body); err != nil {
					t.Fatal(err)
				}
			}
			before := writer.Stats()
			armed = true
			var failure *Failure
			if err := writer.Append(3, "synthetic", []byte("{}"), body); !errors.As(err, &failure) || failure.Code != tc.code || failure.Uncertain != tc.uncertain {
				t.Fatalf("unexpected rollover failure: %v", err)
			}
			after := writer.Stats()
			if after.Sequence != 2 || after.LastRecord != before.LastRecord || after.Segments != 1 || after.Uncertain != tc.uncertain {
				t.Fatalf("failed rollover advanced the writer: %+v", after)
			}
			zero := 0
			terminal, err := writer.Stop("rollover_fault", Summary{AppliedSequence: 2, Unresolved: &zero}, []byte("{}"), true)
			if (err != nil) != tc.uncertain || terminal.RunComplete || terminal.StorageSealed == tc.uncertain {
				t.Fatalf("unexpected seal or completion: %+v, %v", terminal, err)
			}
			receipt, err := ReadEmergency(dir)
			if err != nil || !receipt.ReportSaved || receipt.Stats.Sequence != 2 {
				t.Fatalf("terminal evidence lost: %+v, %v", receipt, err)
			}
			recovered := Recover(dir, RecoverOptions{})
			if recovered.RunComplete || recovered.RestartAllowed || recovered.VerifiedSequence != 2 {
				t.Fatalf("recovery did not retain exactly the durable prefix: %+v", recovered)
			}
		})
	}
}

func TestFirstSegmentDiskCheckRetainsUnfinalizedEvidence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recording")
	options := smallOptions()
	options.Free = func(path string) (uint64, error) {
		if path == dir {
			return 0, errors.New("synthetic disk query failure")
		}
		return options.Limits.StartFree, nil
	}
	writer, err := New(dir, "synthetic", "fixture", []byte("{}"), options)
	var failure *Failure
	if writer == nil || !errors.As(err, &failure) || failure.Code != "disk_low_or_unknown" || failure.Operation != "append" {
		t.Fatalf("expected the first segment's disk check to stop startup: %v", err)
	}
	if writer.Stats().Segments != 0 || writer.Stats().Sequence != 0 {
		t.Fatalf("startup wrote raw data with unknown free space: %+v", writer.Stats())
	}
	if _, err := os.Stat(filepath.Join(dir, segmentName(1))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first segment was opened: %v", err)
	}
	receipt, err := ReadEmergency(dir)
	if err != nil || receipt.Reason != "not_finalized" || receipt.ReportSaved {
		t.Fatalf("missing unfinalized startup evidence: %+v, %v", receipt, err)
	}
	if recovered := Recover(dir, RecoverOptions{}); recovered.RunComplete || recovered.RestartAllowed {
		t.Fatalf("recovery certified startup without a raw segment: %+v", recovered)
	}
}

func TestEncodedRecordBoundStopsBeforeWritingThatRecord(t *testing.T) {
	options := smallOptions()
	options.Limits.SegmentBytes = 4 << 20
	options.Limits.RawBytes = 4 << 20
	dir, writer := newSmall(t, options)
	appendN(t, writer, 1)
	before := writer.Stats()
	// This valid event fits the input cap, but its archived envelope does not.
	event := append([]byte{'"'}, bytes.Repeat([]byte("x"), RecordLimit-2)...)
	event = append(event, '"')
	var failure *Failure
	if err := writer.Append(2, "synthetic", event, nil); !errors.As(err, &failure) || failure.Code != "record_limit" {
		t.Fatalf("expected the encoded record limit: %v", err)
	}
	if after := writer.Stats(); after != before {
		t.Fatalf("encoded record was partially stored: before=%+v after=%+v", before, after)
	}
	finish(t, writer)
	if recovered := Recover(dir, RecoverOptions{}); recovered.RunComplete || recovered.VerifiedSequence != 1 {
		t.Fatalf("recovery advanced through an oversized record: %+v", recovered)
	}
}

func TestOversizedTerminalLeavesAnEmergencyReceiptForSealedRawData(t *testing.T) {
	options := smallOptions()
	options.Limits.ReportBytes = 1024
	dir, writer := newSmall(t, options)
	appendN(t, writer, 1)
	zero := 0
	summary := Summary{AppliedSequence: 1, Unresolved: &zero, Equity: strings.Repeat("1", 800)}
	terminal, err := writer.Stop("synthetic_report_limit", summary, []byte("{}"), true)
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "control_limit" || !terminal.StorageSealed {
		t.Fatalf("expected only the terminal report to exceed its limit: %+v, %v", terminal, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "terminal.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized terminal was opened for writing: %v", err)
	}
	receipt, err := ReadEmergency(dir)
	if err != nil || receipt.ReportSaved || receipt.ReportError != failure.Error() || receipt.Stats.Sequence != 1 {
		t.Fatalf("emergency receipt lost the report failure: %+v, %v", receipt, err)
	}
	recovered := Recover(dir, RecoverOptions{})
	if !recovered.StorageSealed || recovered.RunComplete || recovered.RestartAllowed || recovered.VerifiedSequence != 1 {
		t.Fatalf("recovery conflated sealed raw data with a completed run: %+v", recovered)
	}
}
