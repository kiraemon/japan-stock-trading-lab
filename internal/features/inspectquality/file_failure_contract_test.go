package inspectquality

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type brokenSnapshotRead struct {
	*os.File
}

func (f brokenSnapshotRead) Read([]byte) (int, error) {
	return 0, errors.New("fabricated read failure")
}

func TestSnapshotReaderRefusesMissingNonregularAndFailedInputs(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ path, want string }{
		{filepath.Join(dir, "missing"), "snapshot unreadable"},
		{dir, "snapshot not a regular file"},
	} {
		s, n, err := readSnapshot(tc.path)
		if err == nil || err.Error() != tc.want || n != 0 || s.Version != 0 {
			t.Fatalf("invalid input returned %v, %d, %v", s, n, err)
		}
	}
	path := filepath.Join(dir, "snapshot.json")
	if err := os.WriteFile(path, []byte(`{"schema_version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, n, err := readSnapshotFile(brokenSnapshotRead{File: f})
	if err == nil || err.Error() != "snapshot oversized or unreadable" || n != 0 || s.Version != 0 {
		t.Fatalf("failed read produced a snapshot: %v, %d, %v", s, n, err)
	}
}

type failingReportFile struct {
	*os.File
	stage string
}

func (f failingReportFile) Sync() error {
	if f.stage == "sync" {
		return errors.New("fabricated sync failure")
	}
	return f.File.Sync()
}

func (f failingReportFile) Close() error {
	err := f.File.Close()
	if f.stage == "close" && err == nil {
		return errors.New("fabricated close failure")
	}
	return err
}

func TestQualityReportPublicationCleansTempAndPreservesEarlierReport(t *testing.T) {
	for _, tc := range []struct{ stage, want string }{
		{"create", "作成できません"},
		{"sync", "書き込めません"},
		{"close", "閉じられません"},
		{"rename", "確定できません"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			dir := t.TempDir()
			const temp = ".quality-fabricated.tmp"
			const final = "quality-test-fabricated.json"
			prior := filepath.Join(dir, "quality-test-earlier.json")
			if err := os.WriteFile(prior, []byte("earlier report"), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.stage == "rename" {
				if err := os.Mkdir(filepath.Join(dir, final), 0700); err != nil {
					t.Fatal(err)
				}
			}
			path, err := saveReport(dir, Report{Environment: "test"}, func(directory, pattern string) (reportTempFile, error) {
				if directory != dir || pattern != ".quality-*.tmp" {
					t.Fatalf("unexpected temporary destination %q, %q", directory, pattern)
				}
				if tc.stage == "create" {
					return nil, errors.New("fabricated create failure")
				}
				f, err := os.OpenFile(filepath.Join(directory, temp), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return nil, err
				}
				return failingReportFile{File: f, stage: tc.stage}, nil
			})
			if path != "" || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("failed publication returned %q, %v", path, err)
			}
			if _, err := os.Stat(filepath.Join(dir, temp)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed publication kept a temporary file: %v", err)
			}
			info, err := os.Stat(filepath.Join(dir, final))
			if tc.stage == "rename" {
				if err != nil || !info.IsDir() {
					t.Fatalf("failed rename changed occupied destination: %v", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed publication left a final report: %v", err)
			}
			if raw, err := os.ReadFile(prior); err != nil || string(raw) != "earlier report" {
				t.Fatalf("failed publication changed prior report: %q, %v", raw, err)
			}
		})
	}
}
