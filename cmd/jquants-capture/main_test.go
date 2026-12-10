package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureRejectsInvalidArgumentsBeforeOpeningDataSources(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"unknown_flag", []string{"-invalid-option"}, "flag provided but not defined"},
		{"positional", []string{"extra"}, "不要な引数"},
		{"list_without_month", []string{"-list-only"}, "bulk-monthにだけ"},
		{"calendar_without_month", []string{"-calendar-only"}, "bulk-monthにだけ"},
		{"invalid_month", []string{"-bulk-month", "2026-13"}, "YYYY-MM"},
		{"calendar_and_list", []string{"-bulk-month", "2026-06", "-calendar-only", "-list-only"}, "併用できません"},
		{"month_and_date", []string{"-bulk-month", "2026-06", "-to", "2026-06-30"}, "併用できません"},
		{"cli_missing", []string{"-from", "2026-06-22", "-to", "2026-06-22"}, "公式J-Quants CLI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			err := run(t.Context(), append([]string{"-project-root", root}, tc.args...), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("rejected capture returned %v, want %q", err, tc.want)
			}
			entries, readErr := os.ReadDir(root)
			if readErr != nil || len(entries) != 0 {
				t.Fatalf("preflight created files: %v, %v", entries, readErr)
			}
		})
	}
}

func TestCaptureRefusesAnExecutableWithTheWrongHash(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".tools", "jquants", "jquants.exe")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("synthetic executable placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), []string{"-project-root", root, "-from", "2026-06-22", "-to", "2026-06-22"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "固定版ハッシュが一致しません") {
		t.Fatalf("unverified executable returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".cache")); !os.IsNotExist(err) {
		t.Fatalf("unverified executable reached capture setup: %v", err)
	}
}

func TestCaptureHelpAndInvalidRangeDoNotResolveSecrets(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-h"}, &out); err != nil || !strings.Contains(out.String(), "from") {
		t.Fatal("help failed", err)
	}
	for _, args := range [][]string{nil, {"-from", "2026-10-16", "-to", "2026-10-15"}, {"-from", "2026-10-15", "-to", "2026-10-16", "-codes", "0000,0000"}} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err == nil || strings.Contains(err.Error(), "1Password") {
			t.Fatal("bad arguments reached credentials")
		}
	}
}

func TestBulkDatasetValidationPrecedesCredentialResolution(t *testing.T) {
	for _, args := range [][]string{
		{"-bulk-month", "2026-01", "-bulk-dataset", "../master"},
		{"-bulk-dataset", "daily", "-from", "2026-01-01", "-to", "2026-01-02"},
		{"-bulk-month", "2026-01", "-bulk-dataset", "master", "-calendar-only"},
		{"-bulk-month", "2026-01", "-bulk-dataset", "daily", "-codes", "7203"},
	} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err == nil || strings.Contains(err.Error(), "1Password") {
			t.Fatal("invalid dataset reached credentials", err)
		}
	}
}
