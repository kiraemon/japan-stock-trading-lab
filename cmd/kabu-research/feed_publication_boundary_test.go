package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streambars"
	"github.com/kiraemon/japan-stock-trading-lab/internal/features/streamsignals"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestFeedDemoRejectsInvalidStrategyBeforeSaving(t *testing.T) {
	var out bytes.Buffer
	err := feedDemoWithSaver(t.Context(), &out, r001.Long, "unknown", func(string, any) (string, []byte, error) {
		t.Fatal("invalid demo settings reached artifact publication")
		return "", nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "シグナル判定の日付・方向・版") || out.Len() != 0 {
		t.Fatalf("invalid demo reported results: %q, %v", out.String(), err)
	}
}

func TestFeedSummaryReportsFailedExpectation(t *testing.T) {
	var out bytes.Buffer
	report := streamsignals.DemoReport{Cases: []streamsignals.DemoCase{{Name: "synthetic-mismatch", Passed: false}}}
	err := writeFeedDemoSummary(&out, report, "synthetic-demo.json", "synthetic-run.json")
	if err == nil || !strings.Contains(err.Error(), "期待状態と一致しません") ||
		!strings.Contains(out.String(), "case=synthetic-mismatch / passed=false") {
		t.Fatalf("failure in stored case was reported as successful simulation: %q, %v", out.String(), err)
	}
}

func TestFeedReportsStopIfAPublicationStageFails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stages []string
		setup  func(*testing.T) researchPublicationRun
	}{
		{"demo", []string{"synthetic-feed-events", "feed-simulation", "research-run"}, func(t *testing.T) researchPublicationRun {
			return func(out io.Writer, saveArtifact researchSaveFunc) error {
				return feedDemoWithSaver(t.Context(), out, r001.Long, r001.A, saveArtifact)
			}
		}},
		{"archive", []string{"history-minute-audit", "research-run"}, func(t *testing.T) researchPublicationRun {
			at := marketdata.Clock("2026-10-16", 9, 1).Add(streambars.CloseLag)
			historyFeedFixture(t, "first.json", at)
			historyFeedFixture(t, "second.json", at.Add(time.Minute))
			return func(out io.Writer, saveArtifact researchSaveFunc) error {
				return historyFeedCheckWithSaver(t.Context(), out, "first.json", "second.json", "7203@1", "production", saveArtifact)
			}
		}},
	} {
		for i := 1; i < len(tc.stages); i++ {
			stage := tc.stages[i]
			t.Run(tc.name+"/"+stage, func(t *testing.T) {
				t.Chdir(t.TempDir())
				run := tc.setup(t)
				fault := errors.New("synthetic feed publication failure")
				var out bytes.Buffer
				var calls []string
				err := run(&out, func(prefix string, value any) (string, []byte, error) {
					calls = append(calls, prefix)
					if prefix == stage {
						return "", nil, fault
					}
					return save(prefix, value)
				})
				if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, tc.stages[:i+1]) {
					t.Fatalf("failed publication reported a result: %v, %q, %v", calls, out.String(), err)
				}
				for n, prefix := range tc.stages {
					paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
					if err != nil || n < i && len(paths) != 1 || n >= i && len(paths) != 0 {
						t.Fatalf("unexpected evidence for %s: %v, %v", prefix, paths, err)
					}
					if n < i {
						if raw, err := os.ReadFile(paths[0]); err != nil || !json.Valid(raw) {
							t.Fatalf("prior evidence became unreadable: %v", err)
						}
					}
				}
			})
		}
	}
}
