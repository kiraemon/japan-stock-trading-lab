package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type brokenCaptureReport struct {
	*os.File
	fault string
}

func (f brokenCaptureReport) Write(raw []byte) (int, error) {
	if f.fault == "write" {
		n, _ := f.File.Write(raw[:len(raw)/2])
		return n, errors.New("synthetic partial write")
	}
	return f.File.Write(raw)
}

func (f brokenCaptureReport) Sync() error {
	if f.fault == "sync" {
		return errors.New("synthetic sync failure")
	}
	return f.File.Sync()
}

func (f brokenCaptureReport) Close() error {
	err := f.File.Close()
	if err == nil && f.fault == "close" {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestCaptureReportStorageFaultsRetainPriorResults(t *testing.T) {
	for _, format := range []captureReportFile{minuteReportFile, bulkReportFile} {
		for _, tc := range []struct {
			name string
			want error
		}{
			{"create", format.createErr}, {"write", format.saveErr}, {"sync", format.saveErr},
			{"close", format.saveErr}, {"rename", format.publishErr},
		} {
			t.Run(format.pattern+"/"+tc.name, func(t *testing.T) {
				directory := t.TempDir()
				prior := filepath.Join(directory, "prior.json")
				const original = `{"fixture":"before"}`
				if err := os.WriteFile(prior, []byte(original), 0600); err != nil {
					t.Fatal(err)
				}
				path, err := writeCaptureReport(directory, []byte(`{"fixture":"after"}`), format, func(dir, pattern string) (temporaryReportFile, error) {
					if dir != directory || pattern != format.pattern {
						t.Fatalf("unexpected temporary store: %s, %s", dir, pattern)
					}
					if tc.name == "create" {
						return nil, errors.New("synthetic create failure")
					}
					file, err := os.CreateTemp(dir, pattern)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = file.Close() })
					if tc.name == "rename" {
						name := strings.TrimSuffix(filepath.Base(file.Name()), ".tmp")[1:] + ".json"
						if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
							t.Fatal(err)
						}
					}
					return brokenCaptureReport{File: file, fault: tc.name}, nil
				})
				if path != "" || !errors.Is(err, tc.want) {
					t.Fatalf("failed publication returned %q, %v", path, err)
				}
				if raw, err := os.ReadFile(prior); err != nil || string(raw) != original {
					t.Fatalf("previous report changed: %q, %v", raw, err)
				}
				files, err := os.ReadDir(directory)
				if err != nil {
					t.Fatal(err)
				}
				want := 1
				if tc.name == "rename" {
					want++
				}
				if len(files) != want {
					t.Fatalf("partial report or temporary file was retained: %v", files)
				}
				for _, file := range files {
					if file.Name() != "prior.json" && !file.IsDir() {
						t.Fatalf("failed write left a status file: %s", file.Name())
					}
				}
			})
		}
	}
}
