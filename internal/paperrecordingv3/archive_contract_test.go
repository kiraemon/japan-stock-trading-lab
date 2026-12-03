package paperrecordingv3

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveKeepsVerifiedOriginalAndRefusesToReplaceAnArchive(t *testing.T) {
	options := smallOptions()
	options.Limits.SegmentBytes = 128 << 10
	dir, w := newSmall(t, options)
	payload := bytes.Repeat([]byte{'x'}, 72<<10)
	if err := w.Append(1, "synthetic", []byte(`{"type":"test"}`), payload); err != nil {
		t.Fatal(err)
	}
	finish(t, w)
	if err := ArchiveClosed(dir, 1); err != nil {
		t.Fatal(err)
	}
	segment := filepath.Join(dir, segmentName(1))
	files := []string{segment, segment + ".gz", segment + ".gzip.json"}
	before := make(map[string][]byte)
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = raw
	}
	if err := ArchiveClosed(dir, 1); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second archive operation returned %v", err)
	}
	for _, path := range files {
		if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, before[path]) {
			t.Fatalf("second archive operation changed %s: %v", filepath.Base(path), err)
		}
	}
	for _, compressed := range []bool{false, true} {
		applied := 0
		r := Recover(dir, RecoverOptions{PreferCompressed: compressed, Apply: func(event Body) error {
			applied++
			if event.Sequence != 1 || !bytes.Equal(event.Raw, payload) || event.RawSHA != Hash(payload) {
				return errors.New("replay did not preserve the raw frame")
			}
			return nil
		}})
		if r.Issue != "" || !r.RunComplete || r.VerifiedSequence != 1 || r.VerifiedBytes != int64(len(before[segment])) || applied != 1 {
			t.Fatalf("compressed=%t: replay returned %+v, applied=%d", compressed, r, applied)
		}
	}
}

func TestArchiveRejectsSessionWithUnverifiedTerminal(t *testing.T) {
	dir, w := newSmall(t, smallOptions())
	appendN(t, w, 1)
	finish(t, w)
	segment := filepath.Join(dir, segmentName(1))
	before, err := os.ReadFile(segment)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "terminal.json"), []byte(`{"unreadable":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ArchiveClosed(dir, 1); err == nil || !strings.Contains(err.Error(), "session not fully verified") {
		t.Fatalf("archive of unverified session returned %v", err)
	}
	for _, suffix := range []string{".gz", ".gzip.json"} {
		if _, err := os.Stat(segment + suffix); !os.IsNotExist(err) {
			t.Fatalf("unverified session produced %s: %v", suffix, err)
		}
	}
	if after, err := os.ReadFile(segment); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("archive failure modified raw evidence: %v", err)
	}
}

func TestCompressedRecoveryRejectsMissingMisboundOrUnreadableArchive(t *testing.T) {
	for _, fault := range []string{"missing_receipt", "misbound_receipt", "non_gzip_payload", "missing_compressed_file"} {
		t.Run(fault, func(t *testing.T) {
			dir, w := newSmall(t, smallOptions())
			appendN(t, w, 1)
			finish(t, w)
			if err := ArchiveClosed(dir, 1); err != nil {
				t.Fatal(err)
			}
			gz := filepath.Join(dir, segmentName(1)+".gz")
			receipt := filepath.Join(dir, segmentName(1)+".gzip.json")
			switch fault {
			case "missing_receipt":
				if err := os.Remove(receipt); err != nil {
					t.Fatal(err)
				}
			case "missing_compressed_file":
				if err := os.Remove(gz); err != nil {
					t.Fatal(err)
				}
			default:
				raw, err := os.ReadFile(receipt)
				var a Archive
				if err != nil || json.Unmarshal(raw, &a) != nil {
					t.Fatalf("receipt fixture unreadable: %v", err)
				}
				if fault == "misbound_receipt" {
					a.Session = "unrelated-synthetic-session"
				} else {
					payload := []byte("synthetic plain text instead of gzip")
					if err := os.WriteFile(gz, payload, 0600); err != nil {
						t.Fatal(err)
					}
					a.CompressedSHA, a.CompressedBytes = Hash(payload), int64(len(payload))
				}
				body, err := json.Marshal(a)
				if err != nil || os.WriteFile(receipt, body, 0600) != nil {
					t.Fatalf("receipt fixture unavailable: %v", err)
				}
			}
			if r := Recover(dir, RecoverOptions{PreferCompressed: true}); r.Issue != "segment_unreadable_or_compression_invalid" ||
				r.RunComplete || r.VerifiedSequence != 0 || r.RestartAllowed {
				t.Fatalf("unverified compressed input was accepted: %+v", r)
			}
			if r := Recover(dir, RecoverOptions{}); r.Issue != "" || !r.RunComplete || r.VerifiedSequence != 1 {
				t.Fatalf("independent raw segment stopped verifying: %+v", r)
			}
		})
	}
}
