package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type faultyMinuteAuditFile struct {
	*os.File
	stage string
}

func (f faultyMinuteAuditFile) Sync() error {
	if f.stage == "sync" {
		return errors.New("synthetic sync failure")
	}
	return f.File.Sync()
}

func (f faultyMinuteAuditFile) Close() error {
	err := f.File.Close()
	if err == nil && f.stage == "close" {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestMinuteAuditStorageDoesNotPublishOnFailedPersistence(t *testing.T) {
	for _, tc := range []struct{ stage, reason string }{
		{"encode", "履歴分足検査を生成できません"},
		{"sync", "履歴分足検査を同期できません"},
		{"close", "履歴分足検査を閉じられません"},
		{"rename", "履歴分足検査を確定できません"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			dir := t.TempDir()
			prior := filepath.Join(dir, "original-history.json")
			const before = `{"fixture":"original history"}`
			if err := os.WriteFile(prior, []byte(before), 0600); err != nil {
				t.Fatal(err)
			}
			report := minuteAuditReport{Version: minuteAuditVersion}
			if tc.stage == "encode" {
				report.StartedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			path, err := saveMinuteAuditWithTempFile(dir, report, func(dir, pattern string) (minuteAuditTempFile, error) {
				file, err := os.CreateTemp(dir, pattern)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = file.Close() })
				if tc.stage == "rename" {
					name := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(file.Name()), ".tmp"), ".")
					if err := os.Mkdir(filepath.Join(dir, name+".json"), 0700); err != nil {
						t.Fatal(err)
					}
				}
				return faultyMinuteAuditFile{file, tc.stage}, nil
			})
			if path != "" || err == nil || err.Error() != tc.reason {
				t.Fatalf("failed report returned %q, %v", path, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if entry.Name() != filepath.Base(prior) && !(tc.stage == "rename" && entry.IsDir()) {
					t.Fatalf("failed report left %s", entry.Name())
				}
			}
			if raw, err := os.ReadFile(prior); err != nil || string(raw) != before {
				t.Fatalf("failed report changed the original history: %q, %v", raw, err)
			}
		})
	}
}

func TestMinuteAuditDoesNotTreatDirectoryAsOriginalHistory(t *testing.T) {
	dir := t.TempDir()
	if raw, err := readMinuteOriginal(dir); raw != nil || err == nil || err.Error() != "原履歴の読込またはサイズを確認してください" {
		t.Fatalf("nonfile original history was read: %q, %v", raw, err)
	}
}
