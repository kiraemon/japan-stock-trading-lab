package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/backtest"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

type researchPublicationRun func(io.Writer, researchSaveFunc) error

func TestResearchCommandsStopAtFailedReportOrRunRecord(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		setup  func(*testing.T) researchPublicationRun
	}{
		{"bars", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			const source = "日付,始値,高値,安値,終値,売買高\n2026/10/14 09:00:00,100,100,100,100,10\n"
			if err := os.WriteFile("synthetic.csv", []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			return researchRun(t, "build-bars", "-format", "csv", "-input", "synthetic.csv", "-symbol", "0000@1",
				"-csv-label", "start", "-captured-at", "2026-10-14T16:00:00+09:00")
		}},
		{"bar-comparison", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			writeS01FixtureJSON(t, "bars.json", backtest.Synthetic(r001.Long))
			return researchRun(t, "compare-bars", "-input", "bars.json", "-reference", "bars.json")
		}},
		{"backtest", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			writeS01FixtureJSON(t, "bars.json", backtest.Synthetic(r001.Long))
			return researchRun(t, "backtest", "-input", "bars.json")
		}},
		{"signal-replay", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			writeS01FixtureJSON(t, "bars.json", backtest.Synthetic(r001.Long))
			return researchRun(t, "replay", "-input", "bars.json")
		}},
		{"universe", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			universeFixture(t)
			return func(out io.Writer, saveArtifact researchSaveFunc) error {
				return runUniverseWithSaver(t.Context(), []string{"-input", "inputs/manifest.json"}, out, saveArtifact)
			}
		}},
		{"capital-assessment", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			source, assumptions := capitalFixture(t)
			writeS01FixtureJSON(t, "source.json", source)
			writeS01FixtureJSON(t, "assumptions.json", assumptions)
			return func(out io.Writer, saveArtifact researchSaveFunc) error {
				args := []string{"-input", "source.json", "-assumptions", "assumptions.json"}
				return runCapitalCheckWithSaver(t.Context(), args, out, saveArtifact)
			}
		}},
		{"cohort-review", func(t *testing.T) researchPublicationRun {
			t.Chdir(t.TempDir())
			manifest := writeCohortFixture(t)
			writeS01FixtureJSON(t, "inputs/cohort.json", manifest)
			return func(out io.Writer, saveArtifact researchSaveFunc) error {
				return runCohortWithSaver(t.Context(), []string{"-input", "inputs/cohort.json"}, out, saveArtifact)
			}
		}},
		{"diagnostic", func(t *testing.T) researchPublicationRun {
			diagnosticFixture(t)
			opts := diagnosticOptions{Input: "chart.csv", Reference: "ticks.json", Symbol: "0000@1", Environment: "test",
				Label: "start", Direction: r001.Long, Variant: r001.A,
				Captured: backtest.Synthetic(r001.Long).Source.ReceivedAt.Format(time.RFC3339)}
			return func(out io.Writer, saveArtifact researchSaveFunc) error {
				return diagnoseWithSaver(t.Context(), out, opts, saveArtifact)
			}
		}},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			stages := []string{tc.prefix, "research-run"}
			for stop, stage := range stages {
				t.Run(stage, func(t *testing.T) {
					run := tc.setup(t)
					fault := errors.New("synthetic report publication failure")
					var out bytes.Buffer
					var calls []string
					err := run(&out, func(prefix string, value any) (string, []byte, error) {
						calls = append(calls, prefix)
						if prefix == stage {
							return "", nil, fault
						}
						return save(prefix, value)
					})
					if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, stages[:stop+1]) {
						t.Fatalf("failed publication advanced: %v, %q, %v", calls, out.String(), err)
					}
					for i, prefix := range stages {
						items, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
						if err != nil || (i < stop && len(items) != 1) || (i >= stop && len(items) != 0) {
							t.Fatalf("unexpected artifacts for %s: %v, %v", prefix, items, err)
						}
						if i < stop {
							raw, err := os.ReadFile(items[0])
							if err != nil || !json.Valid(raw) {
								t.Fatalf("earlier report was lost or corrupted: %s, %v", prefix, err)
							}
						}
					}
				})
			}
		})
	}
}

func TestDirectCapitalAssessmentRejectsInvalidAssumptionsAndCancellation(t *testing.T) {
	source, assumptions := capitalFixture(t)
	invalid := assumptions
	invalid.Mode = "synthetic-unsupported-mode"
	got, err := assessResearchCapital(t.Context(), source, invalid)
	if err == nil || !strings.Contains(err.Error(), "modeはcashまたはmargin") || len(got.Days) != 0 {
		t.Fatalf("direct caller got a result from invalid assumptions: %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err = assessResearchCapital(ctx, source, assumptions)
	if err == nil || err.Error() != "資金検査を中断しました" || len(got.Days) != 0 ||
		got.TradingEligible || got.StrategyAdopted {
		t.Fatalf("direct caller got a completed assessment after cancellation: %+v, %v", got, err)
	}
}

func researchRun(t *testing.T, args ...string) researchPublicationRun {
	t.Helper()
	return func(out io.Writer, saveArtifact researchSaveFunc) error {
		return runWithSaver(t.Context(), args, out, saveArtifact)
	}
}

func TestResearchHelpDispatchDoesNotOpenSources(t *testing.T) {
	for _, command := range []string{"prepare-s01", "prepare-s01-round2", "build-bars"} {
		t.Run(command, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var out bytes.Buffer
			err := runWithSaver(t.Context(), []string{command, "-h"}, &out, func(string, any) (string, []byte, error) {
				t.Fatal("help attempted to publish research results")
				return "", nil, nil
			})
			if err != nil || !strings.Contains(out.String(), "Usage of "+command) || !strings.Contains(out.String(), "-input") {
				t.Fatalf("unexpected command usage: %q, %v", out.String(), err)
			}
		})
	}
}
