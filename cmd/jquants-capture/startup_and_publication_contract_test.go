package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
)

func TestBulkCaptureServiceRejectsInvalidInputsBeforeAnyService(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		dataset      jquantsbulk.Dataset
		calendarOnly bool
	}{
		{"unrecognized dataset", "minute", "unsupported", false},
		{"calendar with daily dataset", "カレンダー取得はminuteだけ", jquantsbulk.Daily, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (captureServices{}).runBulk(t.Context(), t.TempDir(), "2026-06", tc.dataset, false, tc.calendarOnly, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("invalid bulk settings returned %v, want %q", err, tc.reason)
			}
		})
	}
}

func TestWindowsCaptureInvalidProjectPathNeverOpensService(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific path resolution")
	}
	for _, mode := range captureTestModes[:2] {
		t.Run(mode.name, func(t *testing.T) {
			args := append([]string{"-project-root", "\x00"}, mode.args...)
			err := (captureServices{}).run(t.Context(), args, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "プロジェクトのパスを確認") {
				t.Fatalf("invalid path crossed the project guard: %v", err)
			}
		})
	}
}

func TestCaptureExecutableDigestReturnsOnlyMatchedFixture(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, ".tools", "jquants", "jquants.exe")
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	raw := []byte("synthetic fixture for digest verification")
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := verifyCaptureExecutableDigest(root, fmt.Sprintf("%x", sha256.Sum256(raw)))
	if err != nil || got != name {
		t.Fatalf("matched fixture returned %q, %v", got, err)
	}
}

func TestCaptureReportPublicationFailureFinalizesLeaseBeforeUnlock(t *testing.T) {
	for _, mode := range captureTestModes[:2] {
		t.Run(mode.name, func(t *testing.T) {
			root := t.TempDir()
			var calls []string
			s := fakeCaptureServices(t, mode, root, "", &calls)
			fault := errors.New("synthetic publish failure")
			want := []string{"lock", "reserve", "key", "bulk", "publish", "finish", "release"}
			if mode.dataset == "" {
				want = []string{"verify", "lock", "reserve", "key", "minute", "publish", "finish", "release"}
			}
			s.publishReport = func(directory string, raw []byte, report captureReportFile) (string, error) {
				calls = append(calls, "publish")
				if directory != filepath.Join(root, "data", "jquants", mode.directory) ||
					report.pattern == "" || !json.Valid(raw) || bytes.Contains(raw, []byte("synthetic-key-not-for-save")) {
					t.Fatalf("report publication received wrong path or contents: %q", directory)
				}
				return "", fault
			}
			var out bytes.Buffer
			err := s.run(t.Context(), append([]string{"-project-root", root}, mode.args...), &out)
			if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, want) {
				t.Fatalf("failed report did not propagate and finalize: %v, %q, %v", calls, out.String(), err)
			}
			reportPath := filepath.Join(root, "data", "jquants", mode.directory)
			entries, err := os.ReadDir(reportPath)
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed report was published: %v, %v", entries, err)
			}
		})
	}
}
