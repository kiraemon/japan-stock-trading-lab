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
