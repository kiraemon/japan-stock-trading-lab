package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/buildbars"
)

type researchCancellationCounter struct {
	context.Context
	checks int
}

func (c *researchCancellationCounter) Err() error {
	c.checks++
	return c.Context.Err()
}

func TestCohortCancellationDuringDiagnosticsOrReviewPreventsPublication(t *testing.T) {
	t.Chdir(t.TempDir())
	manifest := writeCohortFixture(t)
	writeS01FixtureJSON(t, "inputs/cohort.json", manifest)
	args := []string{"-input", "inputs/cohort.json"}
	source := manifest.Sources[0]
	counter := &researchCancellationCounter{Context: t.Context()}
	read := func(name string) []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("inputs", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	captured, err := time.Parse(time.RFC3339, source.CapturedAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildbars.FromCSV(counter, read(source.CSV), source.Symbol, manifest.Environment, "start", captured); err != nil {
		t.Fatal(err)
	}
	if _, err := buildbars.FromHistory(counter, read(source.History)); err != nil {
		t.Fatal(err)
	}
	// One source-loop check precedes the two conversions, then diagnostics start.
	beforeDiagnostics := 1 + counter.checks

	counter.checks = 0
	if err := runCohort(counter, args, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The last observable cancellation check belongs to the review step.
	beforeLastReviewCheck := counter.checks - 1
	if beforeLastReviewCheck <= beforeDiagnostics {
		t.Fatal("the successful comparison did not reach the review checks")
	}

	for _, tc := range []struct {
		name, reason string
		skip         int
	}{
		{"diagnostics", "価格パターン診断を中断", beforeDiagnostics},
		{"review", "戦略比較を中断", beforeLastReviewCheck},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var out bytes.Buffer
			err := runCohortWithSaver(&cancelAtResearchCheck{Context: ctx, cancel: cancel, skip: tc.skip}, args, &out,
				func(string, any) (string, []byte, error) {
					t.Fatal("canceled comparison attempted to save a result")
					return "", nil, nil
				})
			if err == nil || !strings.Contains(err.Error(), tc.reason) || out.Len() != 0 || ctx.Err() != context.Canceled {
				t.Fatalf("canceled comparison produced output %q, error=%v", out.String(), err)
			}
		})
	}
}

func TestUniverseFinalCancellationDoesNotCreateCatalog(t *testing.T) {
	args := []string{"-input", "inputs/manifest.json"}
	counter := &researchCancellationCounter{Context: t.Context()}
	t.Run("baseline", func(t *testing.T) {
		t.Chdir(t.TempDir())
		universeFixture(t)
		if err := runUniverse(counter, args, io.Discard); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		t.Chdir(t.TempDir())
		universeFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var out bytes.Buffer
		err := runUniverse(&cancelAtResearchCheck{Context: ctx, cancel: cancel, skip: counter.checks - 1}, args, &out)
		if err == nil || !strings.Contains(err.Error(), "母集団の保存を中断") || out.Len() != 0 || ctx.Err() != context.Canceled {
			t.Fatalf("canceled catalog reported success: %q, error=%v", out.String(), err)
		}
		if _, err := os.Stat("data"); !os.IsNotExist(err) {
			t.Fatalf("canceled selection published output: %v", err)
		}
	})
}
