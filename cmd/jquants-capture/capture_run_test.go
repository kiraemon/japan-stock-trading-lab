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

	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantscli"
)

type captureTestMode struct {
	name, directory, pattern string
	args                     []string
	maximum                  time.Duration
	dataset                  jquantsbulk.Dataset
	list, calendar           bool
}

var captureTestModes = []captureTestMode{
	{"minute", "captures", "capture-*.json", []string{"-from", "2026-06-22", "-to", "2026-06-22", "-codes", "0000"}, 3 * time.Minute, "", false, false},
	{"bulk_daily", "bulk/daily", "bulk-run-*.json", []string{"-bulk-month", "2026-06", "-bulk-dataset", "daily", "-list-only"}, 10 * time.Minute, jquantsbulk.Daily, true, false},
	{"bulk_calendar", "bulk", "bulk-run-*.json", []string{"-bulk-month", "2026-06", "-calendar-only"}, 10 * time.Minute, jquantsbulk.Minute, false, true},
}

var errCaptureFixture = errors.New("synthetic capture failure")

func fakeCaptureServices(t *testing.T, mode captureTestMode, root, failure string, calls *[]string) captureServices {
	t.Helper()
	const key = "synthetic-key-not-for-save"
	executable := filepath.Join(root, ".tools", "jquants", "jquants.exe")
	checkDeadline := func(ctx context.Context) {
		t.Helper()
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > mode.maximum || ctx.Err() != nil {
			t.Fatalf("missing capture deadline: %v, %v", deadline, ctx.Err())
		}
	}
	status := 200
	var providerErr error
	if failure == "limited" {
		status, providerErr = 429, errCaptureFixture
	}
	payload := json.RawMessage(`[{"fixture":true}]`)
	if failure == "invalid_report" {
		payload = json.RawMessage(`{`)
	}
	return captureServices{
		verifyExecutable: func(got string) (string, error) {
			*calls = append(*calls, "verify")
			if got != root {
				t.Fatalf("executable root = %q, want %q", got, root)
			}
			return executable, nil
		},
		acquire: func(name string) (func(), error) {
			if name != captureLockName {
				t.Fatalf("unexpected capture lock %q", name)
			}
			*calls = append(*calls, "lock")
			if failure == "lock" {
				return nil, errCaptureFixture
			}
			return func() { *calls = append(*calls, "release") }, nil
		},
		reserve: func(ctx context.Context, path string, maximum time.Duration) (func(bool) error, error) {
			*calls = append(*calls, "reserve")
			checkDeadline(ctx)
			if path != filepath.Join(root, ".cache", "jquants-rate.json") || maximum != mode.maximum {
				t.Fatalf("unexpected lease: %q (%v)", path, maximum)
			}
			if failure == "reserve" {
				return nil, errCaptureFixture
			}
			return func(limited bool) error {
				*calls = append(*calls, "finish")
				if limited != (status == 429) {
					t.Fatalf("HTTP %d used wrong cooldown: %t", status, limited)
				}
				if failure == "finish" {
					return errCaptureFixture
				}
				return nil
			}, nil
		},
		key: func(ctx context.Context, got string) (string, error) {
			*calls = append(*calls, "key")
			checkDeadline(ctx)
			if got != root {
				t.Fatalf("credential root = %q, want %q", got, root)
			}
			if failure == "key" {
				return "", errCaptureFixture
			}
			return key, nil
		},
		captureMinute: func(ctx context.Context, path, token string, jobs []jquantscli.Job) ([]jquantscli.Result, jquantscli.Stats, error) {
			*calls = append(*calls, "minute")
			checkDeadline(ctx)
			wantJobs := []jquantscli.Job{{Code: "0000", From: "2026-06-22", To: "2026-06-22"}}
			if mode.dataset != "" || path != executable || token != key || !slices.Equal(jobs, wantJobs) {
				t.Fatal("wrong CLI capture inputs")
			}
			return []jquantscli.Result{{Code: "0000", Data: payload}}, jquantscli.Stats{Requests: 2, LastStatus: status, IntervalMS: 1250}, providerErr
		},
		publishReport: saveCaptureReport,
		captureBulk: func(ctx context.Context, token, month, directory string, dataset jquantsbulk.Dataset, list, calendar bool) (jquantsbulk.Report, error) {
			*calls = append(*calls, "bulk")
			checkDeadline(ctx)
			if mode.dataset == "" || token != key || month != "2026-06" || directory != filepath.Join(root, "data", "jquants", mode.directory) ||
				dataset != mode.dataset || list != mode.list || calendar != mode.calendar {
				t.Fatal("wrong bulk capture inputs")
			}
			return jquantsbulk.Report{Version: jquantsbulk.Version, Month: month, Dataset: dataset, Complete: providerErr == nil,
				ListOnly: list, CalendarOnly: calendar, Calendar: payload, Requests: 2, LastStatus: status,
				Files: []jquantsbulk.File{{Size: 12}, {Size: 30}}}, providerErr
		},
	}
}

type captureClosedOutput struct{}

func (captureClosedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCapturePublishesSyntheticResultsAndFinishesBeforeUnlocking(t *testing.T) {
	for _, mode := range captureTestModes {
		t.Run(mode.name, func(t *testing.T) {
			for _, scenario := range []string{"success", "limited", "finish", "output"} {
				t.Run(scenario, func(t *testing.T) {
					root := t.TempDir()
					var calls []string
					services := fakeCaptureServices(t, mode, root, scenario, &calls)
					args := append([]string{"-project-root", root}, mode.args...)
					var summary bytes.Buffer
					var out io.Writer = &summary
					if scenario == "output" {
						out = captureClosedOutput{}
					}
					err := services.run(t.Context(), args, out)
					var wantError error
					switch scenario {
					case "limited":
						wantError = errCaptureFixture
					case "output":
						wantError = io.ErrClosedPipe
					}
					if !errors.Is(err, wantError) {
						t.Fatalf("run returned %v, want %v", err, wantError)
					}
					wantCalls := []string{"lock", "reserve", "key", "bulk", "finish", "release"}
					if mode.dataset == "" {
						wantCalls = []string{"verify", "lock", "reserve", "key", "minute", "finish", "release"}
					}
					if !slices.Equal(calls, wantCalls) {
						t.Fatalf("capture called %v, want %v", calls, wantCalls)
					}
					checkCaptureReport(t, root, mode, scenario, summary.String())
				})
			}
		})
	}
}

func checkCaptureReport(t *testing.T, root string, mode captureTestMode, scenario, summary string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "data", "jquants", mode.directory, mode.pattern))
	if err != nil || len(files) != 1 {
		t.Fatalf("capture did not publish exactly one report: %v, %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil || bytes.Contains(raw, []byte("synthetic-key-not-for-save")) {
		t.Fatalf("report is unavailable or contained authentication material: %v", err)
	}
	complete := scenario != "limited"
	status := 200
	if !complete {
		status = 429
	}
	if mode.dataset == "" {
		var r struct {
			Version  string              `json:"version"`
			Complete bool                `json:"complete"`
			Stats    jquantscli.Stats    `json:"request_stats"`
			Results  []jquantscli.Result `json:"results"`
		}
		if json.Unmarshal(raw, &r) != nil || r.Version != jquantscli.Version || r.Complete != complete ||
			r.Stats.LastStatus != status || r.Stats.Requests != 2 || len(r.Results) != 1 || r.Results[0].Code != "0000" {
			t.Fatalf("wrong minute report: %+v", r)
		}
	} else {
		var r jquantsbulk.Report
		if json.Unmarshal(raw, &r) != nil || r.Version != jquantsbulk.Version || r.Complete != complete || r.Month != "2026-06" ||
			r.LastStatus != status || r.Requests != 2 || r.Dataset != mode.dataset || r.ListOnly != mode.list || r.CalendarOnly != mode.calendar {
			t.Fatalf("wrong bulk report: %+v", r)
		}
		if scenario != "output" && !strings.Contains(summary, "files=2 / compressed_bytes=42") {
			t.Fatalf("bulk summary omitted the file sizes: %q", summary)
		}
	}
	if (scenario == "finish") != strings.Contains(summary, "次回起動は予約時刻まで停止") {
		t.Fatalf("incorrect interval update warning: %q", summary)
	}
}

func TestCaptureFailureLeavesNoPublishedReportBeforeFinalization(t *testing.T) {
	for _, mode := range captureTestModes[:2] {
		t.Run(mode.name, func(t *testing.T) {
			for _, scenario := range []struct {
				name, wantError string
				calls           []string
			}{
				{"lock", "ロック", []string{"lock"}},
				{"reserve", "synthetic capture failure", []string{"lock", "reserve", "release"}},
				{"key", "synthetic capture failure", []string{"lock", "reserve", "key", "finish", "release"}},
				{"directory", "保存できません", nil},
				{"invalid_report", "できません", nil},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					root := t.TempDir()
					var calls []string
					services := fakeCaptureServices(t, mode, root, scenario.name, &calls)
					wantError := scenario.wantError
					if scenario.name == "directory" {
						if err := os.WriteFile(filepath.Join(root, "data"), []byte("fixture obstruction"), 0600); err != nil {
							t.Fatal(err)
						}
						if mode.dataset == "" {
							wantError = "保存先を作成できません"
						}
					}
					err := services.run(t.Context(), append([]string{"-project-root", root}, mode.args...), io.Discard)
					if err == nil || !strings.Contains(err.Error(), wantError) {
						t.Fatalf("failed capture returned %v, want %q", err, wantError)
					}
					wantCalls := scenario.calls
					if wantCalls == nil {
						source := "bulk"
						if mode.dataset == "" {
							source = "minute"
						}
						wantCalls = []string{"lock", "reserve", "key", source, "finish", "release"}
					}
					if mode.dataset == "" {
						wantCalls = append([]string{"verify"}, wantCalls...)
					}
					if !slices.Equal(calls, wantCalls) {
						t.Fatalf("capture called %v, want %v", calls, wantCalls)
					}
					files, err := filepath.Glob(filepath.Join(root, "data", "jquants", mode.directory, "*"))
					if err != nil || len(files) != 0 {
						t.Fatalf("failed capture left a report or a temporary file: %v, %v", files, err)
					}
				})
			}
		})
	}
}
