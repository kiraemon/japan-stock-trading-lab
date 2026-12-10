package telemetry

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type faultyStatusFile struct {
	*os.File
	stage string
	calls []string
}

func (f *faultyStatusFile) Write(b []byte) (int, error) {
	f.calls = append(f.calls, "encode")
	return f.File.Write(b)
}

func (f *faultyStatusFile) Sync() error {
	f.calls = append(f.calls, "sync")
	if f.stage == "sync" {
		return errors.New("synthetic sync failure")
	}
	return f.File.Sync()
}

func (f *faultyStatusFile) Close() error {
	f.calls = append(f.calls, "close")
	err := f.File.Close()
	if err == nil && f.stage == "close" {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestStatusWriteFailureDoesNotReplaceLastPublishedRecord(t *testing.T) {
	for _, tc := range []struct {
		stage, want string
		steps       []string
	}{
		{"create", "状態記録を作成できません", nil},
		{"encode", "状態記録を生成できません", []string{"close"}},
		{"sync", "状態記録を書き込めません", []string{"encode", "sync", "close"}},
		{"close", "状態記録を閉じられません", []string{"encode", "sync", "close"}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "test.json")
			const original = "previous status bytes"
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			record := Record{State: "active"}
			if tc.stage == "encode" {
				record.StartedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			var file *faultyStatusFile
			err := writeWithTemp(path, record, func(dir, pattern string) (statusTempFile, error) {
				if tc.stage == "create" {
					return nil, errors.New("synthetic create failure")
				}
				f, err := os.CreateTemp(dir, pattern)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = f.Close() })
				file = &faultyStatusFile{File: f, stage: tc.stage}
				return file, nil
			})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("failed write returned %v", err)
			}
			if file != nil && !slices.Equal(file.calls, tc.steps) {
				t.Fatalf("unexpected operations after failure: %v", file.calls)
			}
			if content, err := os.ReadFile(path); err != nil || string(content) != original {
				t.Fatalf("last status was replaced: %q, %v", content, err)
			}
			if files, err := filepath.Glob(filepath.Join(root, ".status-*.tmp")); err != nil || len(files) != 0 {
				t.Fatalf("partial status was left in the directory: %v, %v", files, err)
			}
		})
	}
}

func TestStatusPublicationKeepsItsOSCauseButDoesNotExposePath(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "status.json")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	err := write(blocked, Record{State: "active"})
	var failure *os.LinkError
	if err == nil || err.Error() != "状態記録を確定できません" || !errors.As(err, &failure) {
		t.Fatalf("publication lost its system error or exposed internal paths: %v", err)
	}
	if info, err := os.Stat(blocked); err != nil || !info.IsDir() {
		t.Fatalf("failed publication replaced its destination: %v", err)
	}
}
