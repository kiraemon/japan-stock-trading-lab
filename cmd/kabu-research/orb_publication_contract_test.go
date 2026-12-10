package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestORBRejectsCanceledInspectionWithoutReadingSource(t *testing.T) {
	t.Chdir(t.TempDir())
	manifest := writeORBFixture(t)
	manifest.Sources[0].CSV = "absent.csv"
	writeS01FixtureJSON(t, "inputs/orb.json", manifest)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assertORBNoResult(t, ctx, "ORB入力検査を中断")
}

func TestORBRejectsMalformedSourceFiles(t *testing.T) {
	t.Run("invalid CSV header", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeORBFixture(t)
		if err := os.WriteFile("inputs/chart.csv", []byte("unknown,header\n"), 0600); err != nil {
			t.Fatal(err)
		}
		assertORBNoResult(t, t.Context(), "必要列")
	})
	t.Run("additional JSON value", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeORBV2Fixture(t)
		const path = "inputs/bars.json"
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(raw, []byte("\n{}")...), 0600); err != nil {
			t.Fatal(err)
		}
		assertORBNoResult(t, t.Context(), "正規化済みJ-Quants分足JSON")
	})
}

func assertORBNoResult(t *testing.T, ctx context.Context, reason string) {
	t.Helper()
	var out bytes.Buffer
	err := runORB(ctx, []string{"-input", "inputs/orb.json"}, &out)
	if err == nil || !strings.Contains(err.Error(), reason) || out.Len() != 0 {
		t.Fatalf("wrong inspection outcome: %q, %v, want %q", out.String(), err, reason)
	}
	if _, err := os.Stat("data/research"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected inspection produced artifacts: %v", err)
	}
}

func TestORBStopsAtFirstPublicationFailure(t *testing.T) {
	stages := []string{"orb-input", "research-run"}
	for i, stage := range stages {
		t.Run(stage, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeORBFixture(t)
			inputRaw, err := os.ReadFile("inputs/orb.json")
			if err != nil {
				t.Fatal(err)
			}
			fault := errors.New("synthetic ORB storage failure")
			var calls []string
			var out bytes.Buffer
			err = runORBWithSaver(t.Context(), []string{"-input", "inputs/orb.json"}, &out,
				func(prefix string, artifact any) (string, []byte, error) {
					calls = append(calls, prefix)
					if prefix == stage {
						return "", nil, fault
					}
					return save(prefix, artifact)
				})
			if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, stages[:i+1]) {
				t.Fatalf("storage failure did not stop publication: %v, %q, %v", calls, out.String(), err)
			}
			for n, prefix := range stages {
				files, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
				if err != nil || (n < i && len(files) != 1) || (n >= i && len(files) != 0) {
					t.Fatalf("wrong artifacts for %s after %s failure: %v, %v", prefix, stage, files, err)
				}
				if n < i {
					raw, err := os.ReadFile(files[0])
					var report orbReport
					if err != nil || json.Unmarshal(raw, &report) != nil || report.ManifestSHA256 != hash(inputRaw) ||
						len(report.Inputs) != 1 || report.Inputs[0].TradingEligible || report.Inputs[0].QualityPromoted {
						t.Fatalf("saved report lost the input link or inspection contract: %+v, %v", report, err)
					}
				}
			}
		})
	}
}
