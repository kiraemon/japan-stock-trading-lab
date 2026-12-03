package paperrecordingv3

import (
	"bytes"
	"encoding/json"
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
