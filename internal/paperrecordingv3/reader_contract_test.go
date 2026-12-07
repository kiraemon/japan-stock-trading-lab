package paperrecordingv3

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestRecoveryRejectsFramesOutsideTheSealedSequence(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		verified    uint64
		edit        func([][]byte) [][]byte
	}{
		{"extra_frame_after_footer", "data_after_footer", 2, func(lines [][]byte) [][]byte { return append(lines, lines[1]) }},
		{"event_body_missing", "event_frame", 1, func(lines [][]byte) [][]byte {
			lines[2] = []byte(`{"type":"event"}`)
			return lines
		}},
		{"extra_field", "record_json_or_schema_invalid", 1, func(lines [][]byte) [][]byte {
			lines[2] = append([]byte(`{"unexpected":true,`), lines[2][1:]...)
			return lines
		}},
		{"unknown_frame_type", "unknown_frame", 1, func(lines [][]byte) [][]byte {
			lines[2] = []byte(`{"type":"unrecognized"}`)
			return lines
		}},
		{"footer_body_missing", "footer_binding", 2, func(lines [][]byte) [][]byte {
			lines[len(lines)-1] = []byte(`{"type":"segment_footer"}`)
			return lines
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, w := newSmall(t, smallOptions())
			appendN(t, w, 2)
			finish(t, w)
			path := filepath.Join(dir, segmentName(1))
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSpace(data), []byte{'\n'})
			if len(lines) != 4 {
				t.Fatalf("unexpected synthetic frame inventory: %d", len(lines))
			}
			invalid := append(bytes.Join(tc.edit(lines), []byte{'\n'}), '\n')
			if err := os.WriteFile(path, invalid, 0600); err != nil {
				t.Fatal(err)
			}
			var applied uint64
			r := Recover(dir, RecoverOptions{Apply: func(Body) error { applied++; return nil }})
			if r.Issue != tc.issue || r.VerifiedSequence != tc.verified || applied != tc.verified || r.ClosedSegments != 0 || r.StorageSealed || r.RunComplete || r.RestartAllowed {
				t.Fatalf("recovery advanced beyond the verified prefix: %+v, applied=%d", r, applied)
			}
			if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, invalid) {
				t.Fatalf("recovery changed the source under investigation: %v", err)
			}
		})
	}
}

func TestReadLineEnforcesLimitAcrossBufferChunks(t *testing.T) {
	line := append(bytes.Repeat([]byte("a"), 64), '\n')
	reader := bufio.NewReaderSize(bytes.NewReader(line), 16)
	got, err := readLine(reader, len(line))
	if err != nil || !bytes.Equal(got, line) {
		t.Fatalf("line exactly at the limit was not preserved: %q, %v", got, err)
	}
	if got, err := readLine(reader, len(line)); len(got) != 0 || err != io.EOF {
		t.Fatalf("expected EOF after the trailing newline: %q, %v", got, err)
	}

	reader = bufio.NewReaderSize(bytes.NewReader(line), 16)
	var failure *Failure
	if got, err := readLine(reader, len(line)-1); got != nil || !errors.As(err, &failure) || failure.Code != "line_limit" {
		t.Fatalf("line beyond the limit was accepted: %q, %v", got, err)
	}
}

func TestRecoveryRejectsInventoryWithoutSegments(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 1)
	finish(t, writer)
	path := filepath.Join(dir, segmentName(1))
	if err := os.Rename(path, path+".fixture"); err != nil {
		t.Fatal(err)
	}
	recovery := Recover(dir, RecoverOptions{Apply: func(Body) error {
		t.Fatal("event was applied without a segment")
		return nil
	}})
	if recovery.Issue != "segment_missing" || recovery.VerifiedSequence != 0 ||
		recovery.ClosedSegments != 0 || recovery.StorageSealed || recovery.RunComplete || recovery.RestartAllowed {
		t.Fatalf("control files alone certified the session: %+v", recovery)
	}
}

func TestRecoveryBoundsUnrecognizedInventoryEntries(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 1)
	finish(t, writer)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(entries); i < 1024; i++ {
		if err := os.Mkdir(filepath.Join(dir, fmt.Sprintf("unrecognized-%04d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if r := Recover(dir, RecoverOptions{}); r.Issue != "" || !r.RunComplete || r.VerifiedSequence != 1 {
		t.Fatalf("inventory at the limit did not recover: %+v", r)
	}
	if err := os.Mkdir(filepath.Join(dir, "unrecognized-over-limit"), 0700); err != nil {
		t.Fatal(err)
	}
	if r := Recover(dir, RecoverOptions{}); r.Issue != "directory_entry_limit" || r.VerifiedSequence != 0 || r.StorageSealed || r.RunComplete {
		t.Fatalf("oversized inventory reached the segment reader: %+v", r)
	}
}

func TestSegmentScannerEnforcesAggregateBytesBeforeCertifyingFooter(t *testing.T) {
	dir, writer := newSmall(t, smallOptions())
	appendN(t, writer, 1)
	finish(t, writer)
	header, _, headerSHA, err := ReadHeader(dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, segmentName(1)))
	if err != nil {
		t.Fatal(err)
	}
	header.Limits.RawBytes = info.Size()
	verified := Recovery{LastRecord: headerSHA}
	if segment, issue := scanSegment(dir, header, 1, "", &verified, RecoverOptions{}); issue != "" ||
		segment.Bytes != info.Size() || verified.VerifiedSequence != 1 {
		t.Fatalf("segment exactly at aggregate limit did not verify: %+v, %q", verified, issue)
	}
	header.Limits.RawBytes--
	verified = Recovery{LastRecord: headerSHA}
	if segment, issue := scanSegment(dir, header, 1, "", &verified, RecoverOptions{}); issue != "segment_or_raw_limit" ||
		segment != (Segment{}) || verified.VerifiedSequence != 1 || verified.VerifiedBytes >= info.Size() {
		t.Fatalf("footer beyond aggregate limit certified a segment: %+v, %q", verified, issue)
	}
}

func TestRecoveryKeepsVerifiedSequenceWithoutCertifyingOversizedTerminal(t *testing.T) {
	dir, w := newSmall(t, smallOptions())
	appendN(t, w, 2)
	finish(t, w)
	path := filepath.Join(dir, "terminal.json")
	raw, err := os.ReadFile(path)
	if err != nil || !json.Valid(raw) {
		t.Fatalf("terminal fixture invalid: %v", err)
	}
	oversized := append(raw, bytes.Repeat([]byte{' '}, int(w.options.Limits.ReportBytes)-len(raw)+1)...)
	if err := os.WriteFile(path, oversized, 0600); err != nil {
		t.Fatal(err)
	}
	r := Recover(dir, RecoverOptions{})
	if r.Issue != "terminal_missing_or_invalid" || r.VerifiedSequence != 2 || !r.StorageSealed || r.RunComplete || r.RestartAllowed || r.Terminal != nil {
		t.Fatalf("invalid terminal metadata certified the session: %+v", r)
	}
}

func TestRecoveryRejectsSegmentNamesOutsideHeaderBounds(t *testing.T) {
	for _, index := range []int{0, smallOptions().Limits.Segments + 1} {
		dir, w := newSmall(t, smallOptions())
		appendN(t, w, 1)
		finish(t, w)
		if err := os.WriteFile(filepath.Join(dir, segmentName(index)), []byte("unexpected synthetic segment"), 0600); err != nil {
			t.Fatal(err)
		}
		if r := Recover(dir, RecoverOptions{}); r.Issue != "segment_name_or_limit" || r.VerifiedSequence != 0 || r.StorageSealed || r.RunComplete || r.RestartAllowed {
			t.Fatalf("out-of-range inventory index %d was accepted: %+v", index, r)
		}
	}
}
