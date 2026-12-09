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

	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestSessionDemoDoesNotPublishAfterCancellationOrInvalidScenario(t *testing.T) {
	for _, stage := range []string{"canceled context", "invalid date", "wrong fixture origin"} {
		t.Run(stage, func(t *testing.T) {
			t.Chdir(t.TempDir())
			inputs, err := sessionFixtures(r001.Long, r001.A)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch stage {
			case "canceled context":
				cancel()
			case "invalid date":
				inputs[0].Config.Date = "not-a-date"
			case "wrong fixture origin":
				inputs[0].Config.Origin = "observed"
			}
			var out bytes.Buffer
			err = runSessionDemo(ctx, &out, r001.Long, r001.A, inputs[:1])
			if err == nil || out.Len() != 0 {
				t.Fatalf("invalid scenario reported completion: %q, %v", out.String(), err)
			}
			if stage == "canceled context" && !strings.Contains(err.Error(), "模擬試験を中断") {
				t.Fatalf("cancellation was lost: %v", err)
			}
			if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid scenario wrote results: %v", err)
			}
		})
	}
}

func TestSessionDemoRecordsActualOutcomeWhenFixtureExpectationDisagrees(t *testing.T) {
	t.Chdir(t.TempDir())
	inputs, err := sessionFixtures(r001.Long, r001.A)
	if err != nil {
		t.Fatal(err)
	}
	inputs[0].ExpectedPosition = 1
	var out bytes.Buffer
	err = runSessionDemo(t.Context(), &out, r001.Long, r001.A, inputs[:1])
	if err == nil || !strings.Contains(err.Error(), "期待結果と一致しません") ||
		!strings.Contains(out.String(), "passed=false") || !strings.Contains(out.String(), "open_quantity=0") {
		t.Fatalf("incorrect fixture expectation was not exposed: %q, %v", out.String(), err)
	}
	input, result := savedSessionProof(t)
	if !bytes.Contains(input, []byte(`"expected_position":1`)) || !bytes.Contains(result, []byte(`"passed":false`)) ||
		!bytes.Contains(result, []byte(`"open_quantity":0`)) {
		t.Fatal("stored proof differs from the input expectation or the actual outcome")
	}
}

func TestSessionDemoOutputFailureKeepsCompleteRunArtifacts(t *testing.T) {
	for _, prefix := range []string{"時刻順セッション:", "case=", "保存:"} {
		t.Run(prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := sessionDemo(t.Context(), researchOutputFailure{prefix: prefix}, r001.Long, r001.A)
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("display error did not propagate: %v", err)
			}
			savedSessionProof(t)
		})
	}
}

func TestSessionDemoReportsNoSuccessWhenInputEvidenceCannotBeSaved(t *testing.T) {
	t.Chdir(t.TempDir())
	const original = "synthetic data path occupant"
	if err := os.WriteFile("data", []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := sessionDemo(t.Context(), &out, r001.Long, r001.A)
	if err == nil || !strings.Contains(err.Error(), "研究保存先を作成できません") || out.Len() != 0 {
		t.Fatalf("blocked input evidence was reported as a published run: %q, %v", out.String(), err)
	}
	if raw, err := os.ReadFile("data"); err != nil || string(raw) != original {
		t.Fatalf("blocked storage changed the original: %q, %v", raw, err)
	}
}

func savedSessionProof(t *testing.T) (input, report []byte) {
	t.Helper()
	read := func(prefix string) []byte {
		t.Helper()
		files, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
		if err != nil || len(files) != 1 {
			t.Fatalf("expected one %s file: %v, %v", prefix, files, err)
		}
		raw, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	input, report = read("synthetic-session-events"), read("session-simulation")
	record := read("research-run")
	var run struct {
		InputHash  string `json:"input_sha256"`
		ReportHash string `json:"report_sha256"`
	}
	if json.Unmarshal(record, &run) != nil || run.InputHash != hash(input) || run.ReportHash != hash(report) {
		t.Fatal("saved input and report hashes do not match the run record")
	}
	return input, report
}

func TestSessionDemoStopsAtFailedReportOrRunRecord(t *testing.T) {
	stages := []string{"synthetic-session-events", "session-simulation", "research-run"}
	for _, failed := range []int{1, 2} {
		t.Run(stages[failed], func(t *testing.T) {
			t.Chdir(t.TempDir())
			inputs, err := sessionFixtures(r001.Long, r001.A)
			if err != nil {
				t.Fatal(err)
			}
			fault := errors.New("synthetic session publication failure")
			var calls []string
			var out bytes.Buffer
			err = runSessionDemoWithSaver(t.Context(), &out, r001.Long, r001.A, inputs[:1],
				func(prefix string, artifact any) (string, []byte, error) {
					calls = append(calls, prefix)
					if prefix == stages[failed] {
						return "", nil, fault
					}
					return save(prefix, artifact)
				})
			if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, stages[:failed+1]) {
				t.Fatalf("failed stage was reported as published: calls %v, output %q, error %v", calls, out.String(), err)
			}
			for i, prefix := range stages {
				files, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
				if err != nil || i < failed && len(files) != 1 || i >= failed && len(files) != 0 {
					t.Fatalf("wrong saved evidence for %s: %v, %v", prefix, files, err)
				}
				if i >= failed {
					continue
				}
				raw, err := os.ReadFile(files[0])
				if err != nil || !json.Valid(raw) {
					t.Fatalf("earlier evidence for %s is unreadable: %v", prefix, err)
				}
				if prefix == "session-simulation" {
					var report struct {
						LiveSubmissionCapability bool `json:"live_submission_capability"`
						Cases                    []struct {
							Name   string `json:"name"`
							Passed bool   `json:"passed"`
						} `json:"cases"`
					}
					if err := json.Unmarshal(raw, &report); err != nil || report.LiveSubmissionCapability ||
						len(report.Cases) != 1 || report.Cases[0].Name != inputs[0].Name || !report.Cases[0].Passed {
						t.Fatalf("stored simulation differs from completed synthetic case: %+v, %v", report, err)
					}
				}
			}
		})
	}
}
