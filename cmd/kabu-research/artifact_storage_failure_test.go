package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type failingResearchTempFile struct {
	*os.File
	stage string
	calls []string
}

func (f *failingResearchTempFile) Write(raw []byte) (int, error) {
	f.calls = append(f.calls, "write")
	if f.stage == "write" {
		n, err := f.File.Write(raw[:len(raw)/2])
		if err != nil {
			return n, err
		}
		return n, errors.New("synthetic incomplete write")
	}
	return f.File.Write(raw)
}

func (f *failingResearchTempFile) Sync() error {
	f.calls = append(f.calls, "sync")
	if f.stage == "sync" {
		return errors.New("synthetic sync failure")
	}
	return f.File.Sync()
}

func (f *failingResearchTempFile) Close() error {
	f.calls = append(f.calls, "close")
	err := f.File.Close()
	if f.stage == "close" && err == nil {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestResearchSaveNeverPublishesAnIncompleteArtifact(t *testing.T) {
	for _, tc := range []struct {
		stage, reason string
		calls         []string
	}{
		{"create", "研究ファイルを作成できません", nil},
		{"write", "研究JSONを書き込めません", []string{"write", "close"}},
		{"sync", "研究JSONを同期できません", []string{"write", "sync", "close"}},
		{"close", "研究JSONを閉じられません", []string{"write", "sync", "close"}},
		{"publish", "研究JSONを確定できません", []string{"write", "sync", "close"}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			t.Chdir(t.TempDir())
			const preserved = "synthetic existing evidence"
			var file *failingResearchTempFile
			var existing string
			path, raw, err := saveWithTempFile("fixture", map[string]bool{"synthetic": true}, func(dir, pattern string) (researchTempFile, error) {
				if tc.stage == "create" {
					return nil, errors.New("synthetic temp path unavailable")
				}
				f, err := os.CreateTemp(dir, pattern)
				if err != nil {
					t.Fatal(err)
				}
				if tc.stage == "publish" {
					base := filepath.Base(f.Name())
					occupied := filepath.Join(dir, strings.TrimPrefix(strings.TrimSuffix(base, ".tmp"), ".")+".json")
					if err := os.Mkdir(occupied, 0700); err != nil {
						t.Fatal(err)
					}
					existing = filepath.Join(occupied, "existing.txt")
					if err := os.WriteFile(existing, []byte(preserved), 0600); err != nil {
						t.Fatal(err)
					}
				}
				file = &failingResearchTempFile{File: f, stage: tc.stage}
				return file, nil
			})
			if path != "" || raw != nil || err == nil || err.Error() != tc.reason {
				t.Fatalf("failed publication returned path=%q, raw=%q, err=%v", path, raw, err)
			}
			if file != nil && !slices.Equal(file.calls, tc.calls) {
				t.Fatalf("wrong sequence after %s failure: %v", tc.stage, file.calls)
			}
			dir := filepath.Join("data", "research")
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if existing == "" {
				if len(files) != 0 {
					t.Fatalf("failed publication left %v", files)
				}
			} else {
				if len(files) != 1 || !files[0].IsDir() {
					t.Fatalf("failed rename replaced or left data beside the destination: %v", files)
				}
				if prior, err := os.ReadFile(existing); err != nil || string(prior) != preserved {
					t.Fatalf("previous evidence changed: %q, %v", prior, err)
				}
			}
		})
	}
}

func TestResearchSaveRejectsUnserializableValueBeforeOpeningStorage(t *testing.T) {
	t.Chdir(t.TempDir())
	path, raw, err := save("fixture", make(chan int))
	if path != "" || raw != nil || err == nil || err.Error() != "研究JSONを生成できません" {
		t.Fatalf("invalid JSON value reached publication: %q, %v", path, err)
	}
	if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid JSON created storage: %v", err)
	}
}
