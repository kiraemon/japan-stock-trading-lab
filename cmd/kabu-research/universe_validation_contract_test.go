package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
)

func TestUniverseRejectsIncompleteCommandAndMissingManifest(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-input"}, "flag needs an argument"},
		{nil, "inputのmanifestだけ"},
		{[]string{"-input", "missing.json"}, "通常ファイル"},
	} {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"select-universe"}, tc.args...), &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("unexpected result for %v: %q, %v", tc.args, out.String(), err)
		}
	}
	if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid command produced output artifacts: %v", err)
	}
}

func TestUniverseRejectsMalformedRowsInHashMatchedDailyAndMasterArchives(t *testing.T) {
	for _, kind := range []string{"daily", "master"} {
		t.Run(kind, func(t *testing.T) {
			t.Chdir(t.TempDir())
			universeFixture(t)
			capturePath := filepath.Join("inputs", kind+".json")
			raw, err := os.ReadFile(capturePath)
			var capture jquantsbulk.Report
			if err != nil || json.Unmarshal(raw, &capture) != nil || len(capture.Files) != 1 {
				t.Fatalf("invalid capture fixture: %v", err)
			}
			var contents bytes.Buffer
			z := gzip.NewWriter(&contents)
			if _, err := z.Write([]byte("Date,NoSuchField\n2026-06-30,bad\n")); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			entry := &capture.Files[0]
			entry.Size, entry.SHA256 = int64(contents.Len()), hash(contents.Bytes())
			if err := os.WriteFile(filepath.Join("inputs", entry.Local), contents.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			writeS01FixtureJSON(t, capturePath, capture)
			assertUniverseInputRejected(t, "CSV")
		})
	}
}

func TestUniverseRequiresDailyCaptureForEveryCalendarEntry(t *testing.T) {
	t.Chdir(t.TempDir())
	m := universeFixture(t)
	m.CalendarFiles = append(m.CalendarFiles, writeUniverseMonthCalendar(t, "2026-07"))
	m.MasterFiles = append(m.MasterFiles, m.MasterFiles[0])
	writeS01FixtureJSON(t, "inputs/manifest.json", m)
	assertUniverseInputRejected(t, "母集団manifestの版/条件/入力件数")
}
