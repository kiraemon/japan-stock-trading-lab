package collectquotes

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type snapshotFileFault struct {
	*os.File
	sync  func() error
	close func() error
}

func (f snapshotFileFault) Sync() error  { return f.sync() }
func (f snapshotFileFault) Close() error { return f.close() }

func TestSnapshotStorageFailureDoesNotPublishOrLosePriorEvidence(t *testing.T) {
	for _, tc := range []struct {
		stage, want string
		steps       []string
	}{
		{"create", "保存ファイルを作成できません", []string{"create"}},
		{"sync", "保存データを同期できません", []string{"create", "sync", "close"}},
		{"close", "保存ファイルを閉じられません", []string{"create", "sync", "close"}},
		{"rename", "保存ファイルを確定できません", []string{"create", "sync", "close"}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			directory := t.TempDir()
			run := Snapshot{SchemaVersion: 1, Complete: true}
			prior, err := Save(directory, run)
			if err != nil {
				t.Fatal(err)
			}
			priorContents, err := os.ReadFile(prior)
			if err != nil {
				t.Fatal(err)
			}

			fault := errors.New("synthetic storage failure")
			var steps []string
			var temp, blocked string
			path, err := saveWithTempFile(directory, run, func(directory, pattern string) (snapshotFile, error) {
				steps = append(steps, "create")
				if tc.stage == "create" {
					return nil, fault
				}
				f, err := os.CreateTemp(directory, pattern)
				if err != nil {
					return nil, err
				}
				temp = f.Name()
				return snapshotFileFault{
					File: f,
					sync: func() error {
						steps = append(steps, "sync")
						if tc.stage == "sync" {
							return fault
						}
						return f.Sync()
					},
					close: func() error {
						steps = append(steps, "close")
						if err := f.Close(); err != nil {
							return err
						}
						if tc.stage == "close" {
							return fault
						}
						if tc.stage == "rename" {
							blocked = strings.TrimPrefix(strings.TrimSuffix(filepath.Base(temp), ".tmp"), ".") + ".json"
							return os.Mkdir(filepath.Join(directory, blocked), 0700)
						}
						return nil
					},
				}, nil
			})
			if path != "" || err == nil || err.Error() != tc.want || !slices.Equal(steps, tc.steps) {
				t.Fatalf("wrong storage result: %q, %v, stages %v", path, err, steps)
			}
			if temp != "" {
				if _, err := os.Stat(temp); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("temporary snapshot remains: %v", err)
				}
			}
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			wantNames := []string{filepath.Base(prior)}
			if blocked != "" {
				wantNames = append(wantNames, blocked)
				slices.Sort(wantNames)
			}
			if !slices.Equal(names, wantNames) {
				t.Fatalf("unexpected published artifacts: %v, want %v", names, wantNames)
			}
			actual, err := os.ReadFile(prior)
			if err != nil || string(actual) != string(priorContents) {
				t.Fatalf("earlier snapshot changed: %q, %v", actual, err)
			}
		})
	}
}
