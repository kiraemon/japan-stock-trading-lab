package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type archiveRewindFailure struct {
	*bytes.Reader
	rewinds int
}

func (f *archiveRewindFailure) Seek(offset int64, whence int) (int64, error) {
	if offset != 0 || whence != io.SeekStart {
		return f.Reader.Seek(offset, whence)
	}
	f.rewinds++
	return 0, errors.New("synthetic archive rewind unavailable")
}

func TestArchiveIntegrityCheckRequiresRewindBeforeParsing(t *testing.T) {
	raw := []byte("synthetic archive contents")
	f := &archiveRewindFailure{Reader: bytes.NewReader(raw)}
	if err := rewindVerifiedArchive(f, int64(len(raw)), strings.Repeat("a", 64), "bulk原gzip"); err == nil ||
		!strings.Contains(err.Error(), "hash/容量") || f.rewinds != 0 {
		t.Fatalf("a mismatched archive reached rewind: seeks=%d, error=%v", f.rewinds, err)
	}
	f.Reader.Reset(raw)
	if err := rewindVerifiedArchive(f, int64(len(raw)), hash(raw), "日次原gzip"); err == nil ||
		err.Error() != "日次原gzipを再読込できません" || f.rewinds != 1 {
		t.Fatalf("rewind failure was not propagated: seeks=%d, error=%v", f.rewinds, err)
	}
}

func TestBulkImportManifestFailureKeepsNormalizedArchiveEvidence(t *testing.T) {
	t.Chdir(t.TempDir())
	fixture := writeSyntheticBulkImport(t, "2026-06", "2026-06-22,09:00,00000,100,101,99,100,10,1000\n")
	var output bytes.Buffer
	var prefixes []string
	fault := errors.New("synthetic execution record write failure")
	err := importJQuantsBulkWithSaver(t.Context(), []string{"-input", "capture.json", "-symbols", "0000@1"}, &output,
		func(prefix string, value any) (string, []byte, error) {
			prefixes = append(prefixes, prefix)
			if prefix == "research-run" {
				return "", nil, fault
			}
			return save(prefix, value)
		})
	if !errors.Is(err, fault) || output.Len() != 0 || !slices.Equal(prefixes, []string{"bars", "research-run"}) {
		t.Fatalf("failed execution record was reported as complete: %v, %q, %v", prefixes, output.String(), err)
	}
	if paths, err := filepath.Glob("data/research/bars-*.json"); err != nil || len(paths) != 1 {
		t.Fatalf("verified normalized bars did not remain: %v, %v", paths, err)
	}
	if paths, err := filepath.Glob("data/research/research-run-*.json"); err != nil || len(paths) != 0 {
		t.Fatalf("failed execution record was published: %v, %v", paths, err)
	}
	if source, err := os.ReadFile(fixture.Files[0].Local); err != nil || hash(source) != fixture.Files[0].SHA256 {
		t.Fatalf("failed manifest changed source archive: %v", err)
	}
}
