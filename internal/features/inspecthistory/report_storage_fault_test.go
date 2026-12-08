package inspecthistory

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryInspectionCancellationReturnsNoArchivesWithEmptyReferenceDirectory(t *testing.T) {
	histories, snapshots := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(histories, "history-synthetic.json"), []byte(fixture()), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, err := Inspect(ctx, histories, snapshots, "production")
	if err == nil || !strings.Contains(err.Error(), "履歴確認を中断しました") || len(r.Archives) != 0 {
		t.Fatalf("canceled inspection returned archive results: %+v, %v", r, err)
	}
}

type failedReadCloser struct {
	closed bool
}

func (f *failedReadCloser) Read(buf []byte) (int, error) {
	return copy(buf, "{}"), errors.New("synthetic read error")
}

func (f *failedReadCloser) Close() error {
	f.closed = true
	return nil
}

func TestHistoryArchiveFailureDoesNotReturnPartialInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	total := int64(100)
	data, err := readFileWithOpener(path, &total, func(string) (io.ReadCloser, error) {
		return nil, errors.New("synthetic open error")
	})
	if data != nil || err == nil || !strings.Contains(err.Error(), "開けません") || total != 100 {
		t.Fatalf("failed open returned archive data or changed the byte count: %v, %d, %v", data, total, err)
	}
	f := &failedReadCloser{}
	data, err = readFileWithOpener(path, &total, func(string) (io.ReadCloser, error) {
		return f, nil
	})
	if data != nil || err == nil || total != 102 || !f.closed {
		t.Fatalf("partial read returned archive data or leaked the file: %v, %d, %v", data, total, err)
	}
}

type historySaveFault struct {
	*os.File
	stage string
}

func (f historySaveFault) Sync() error {
	if f.stage == "sync" {
		return errors.New("synthetic sync error")
	}
	return f.File.Sync()
}

func (f historySaveFault) Close() error {
	err := f.File.Close()
	if f.stage == "close" && err == nil {
		return errors.New("synthetic close error")
	}
	return err
}

func TestHistoryReportFailedPublicationKeepsPreviousEvidence(t *testing.T) {
	for _, tc := range []struct{ stage, reason string }{
		{"create", "作成できません"},
		{"sync", "同期できません"},
		{"close", "閉じられません"},
		{"rename", "確定できません"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			dir := t.TempDir()
			prior := filepath.Join(dir, "history-check-existing.json")
			if err := os.WriteFile(prior, []byte("saved proof"), 0600); err != nil {
				t.Fatal(err)
			}
			temp := filepath.Join(dir, ".history-check-synthetic.tmp")
			final := filepath.Join(dir, "history-check-synthetic.json")
			if tc.stage == "rename" {
				if err := os.Mkdir(final, 0700); err != nil {
					t.Fatal(err)
				}
			}
			result, err := saveWithTempFile(dir, Report{}, func(string, string) (reportFile, error) {
				if tc.stage == "create" {
					return nil, errors.New("synthetic create error")
				}
				f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return nil, err
				}
				return historySaveFault{File: f, stage: tc.stage}, nil
			})
			if result != "" || err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("failed publication was reported as successful: %q, %v", result, err)
			}
			if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed publication left a partial file: %v", err)
			}
			info, err := os.Stat(final)
			if tc.stage == "rename" {
				if err != nil || !info.IsDir() {
					t.Fatalf("failed rename changed the occupied destination: %v", err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed publication left an apparent report: %v", err)
			}
			if raw, err := os.ReadFile(prior); err != nil || string(raw) != "saved proof" {
				t.Fatalf("failed publication changed earlier evidence: %q, %v", raw, err)
			}
		})
	}
}
