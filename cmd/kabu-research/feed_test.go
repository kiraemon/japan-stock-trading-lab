package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streamsignals"
)

func TestFeedDemoSavedEventsAndResultsReproduce(t *testing.T) {
	t.Chdir(t.TempDir())
	var previous []byte
	for i := 0; i < 2; i++ {
		var out bytes.Buffer
		if err := run(context.Background(), []string{"feed-demo", "-direction", "short", "-variant", "B"}, &out); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob("data/research/feed-simulation-*.json")
	manifests, _ := filepath.Glob("data/research/research-run-*.json")
	if len(files) != 2 || len(manifests) != 2 {
		t.Fatal("missing artifacts")
	}
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		if previous != nil && !bytes.Equal(raw, previous) {
			t.Fatal("non-deterministic results")
		}
		previous = raw
		var report streamsignals.DemoReport
		if json.Unmarshal(raw, &report) != nil || len(report.Cases) != 14 || report.ForwardTest || report.ExecutionIncluded {
			t.Fatal("scope")
		}
		for _, c := range report.Cases {
			if !c.Passed {
				t.Fatal(c.Name)
			}
		}
	}
	for _, file := range manifests {
		raw, _ := os.ReadFile(file)
		var m struct {
			InputFile  string `json:"input_file"`
			InputSHA   string `json:"input_sha256"`
			ReportFile string `json:"report_file"`
			ReportSHA  string `json:"report_sha256"`
		}
		if json.Unmarshal(raw, &m) != nil {
			t.Fatal("manifest")
		}
		input, err := os.ReadFile(filepath.Join("data/research", m.InputFile))
		if err != nil || hash(input) != m.InputSHA {
			t.Fatal("input provenance")
		}
		output, err := os.ReadFile(filepath.Join("data/research", m.ReportFile))
		if err != nil || hash(output) != m.ReportSHA {
			t.Fatal("output provenance")
		}
	}
}

func TestFeedDemoCannotReadExternalMarketFile(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, flag := range []string{"-input", "-reference", "-symbol", "-captured-at"} {
		if err := run(context.Background(), []string{"feed-demo", flag, "must-not-read"}, &bytes.Buffer{}); err == nil {
			t.Fatal("external input accepted")
		}
	}
	files, _ := filepath.Glob("data/research/*")
	if len(files) != 0 {
		t.Fatal("rejected run wrote files")
	}
}

func TestFeedDemoStopBeforePublishingWhenInputOrStorageFails(t *testing.T) {
	t.Run("canceled", func(t *testing.T) {
		t.Chdir(t.TempDir())
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var out bytes.Buffer
		if err := run(ctx, []string{"feed-demo"}, &out); err == nil || out.Len() != 0 {
			t.Fatalf("canceled run produced a result: %q, %v", out.String(), err)
		}
		if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("canceled run created its output directory: %v", err)
		}
	})
	t.Run("output directory blocked", func(t *testing.T) {
		t.Chdir(t.TempDir())
		marker := []byte("keep existing file")
		if err := os.WriteFile("data", marker, 0600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := run(t.Context(), []string{"feed-demo"}, &out); err == nil || out.Len() != 0 {
			t.Fatalf("failed save produced a result: %q, %v", out.String(), err)
		}
		if content, err := os.ReadFile("data"); err != nil || !bytes.Equal(content, marker) {
			t.Fatalf("failed save changed the file blocking the directory: %q, %v", content, err)
		}
	})
}

func TestFeedDemoOutputFailurePreservesSavedEvidence(t *testing.T) {
	for _, prefix := range []string{"確定足入力の模擬試験:", "case=", "保存:"} {
		t.Run(prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := run(t.Context(), []string{"feed-demo"}, researchOutputFailure{prefix: prefix}); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("output failure was not propagated: %v", err)
			}
			for _, prefix := range []string{"synthetic-feed-events", "feed-simulation", "research-run"} {
				paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
				if err != nil || len(paths) != 1 {
					t.Fatalf("expected one %s file, got %v, %v", prefix, paths, err)
				}
				if raw, err := os.ReadFile(paths[0]); err != nil || !json.Valid(raw) {
					t.Fatalf("evidence for %s is unreadable: %v", prefix, err)
				}
			}
		})
	}
}
