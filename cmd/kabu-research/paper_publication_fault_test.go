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

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestSyntheticPaperCommandsStopAtFirstFailedPublication(t *testing.T) {
	for _, command := range []struct {
		name     string
		prefixes []string
		run      func(*testing.T, io.Writer, researchSaveFunc) error
	}{
		{"demo", []string{"synthetic-ledger-events", "paper-simulation", "research-run"},
			func(t *testing.T, out io.Writer, saver researchSaveFunc) error {
				r, err := papertrade.Demo(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				return publishPaperDemo(out, r, saver)
			}},
		{"replay", []string{"synthetic-bars", "paper-replay", "research-run"},
			func(t *testing.T, out io.Writer, saver researchSaveFunc) error {
				return paperReplayWithSaver(t.Context(), out, r001.Long, r001.A, saver)
			}},
	} {
		for i, stage := range command.prefixes {
			t.Run(command.name+"/"+stage, func(t *testing.T) {
				t.Chdir(t.TempDir())
				fault := errors.New("synthetic publication failure")
				var calls []string
				var out bytes.Buffer
				err := command.run(t, &out, func(prefix string, value any) (string, []byte, error) {
					calls = append(calls, prefix)
					if prefix == stage {
						return "", nil, fault
					}
					return save(prefix, value)
				})
				if !errors.Is(err, fault) || out.Len() != 0 || !slices.Equal(calls, command.prefixes[:i+1]) {
					t.Fatalf("failure advanced publication or produced success output: %v, %q, %v", calls, out.String(), err)
				}
				for j, prefix := range command.prefixes {
					paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
					if err != nil || (j < i && len(paths) != 1) || (j >= i && len(paths) != 0) {
						t.Fatalf("incorrect durable files for %s after failure: %v, %v", prefix, paths, err)
					}
				}
			})
		}
	}
}

func TestCanceledPaperCommandsDoNotPublishUnfinishedResults(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	if err := paperDemo(ctx, &out); err == nil || out.Len() != 0 {
		t.Fatalf("canceled demo produced a result: %q, %v", out.String(), err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	var calls []string
	err := paperReplayWithSaver(ctx, &out, r001.Long, r001.A, func(prefix string, value any) (string, []byte, error) {
		calls = append(calls, prefix)
		path, raw, err := save(prefix, value)
		cancel()
		return path, raw, err
	})
	if err == nil || !strings.Contains(err.Error(), "再生を中断") || out.Len() != 0 ||
		!slices.Equal(calls, []string{"synthetic-bars"}) {
		t.Fatalf("canceled replay issued output or published more artifacts: %v, %q, %v", calls, out.String(), err)
	}
}

func TestPaperCommandsKeepHashBoundProofOnDisplayFailure(t *testing.T) {
	for _, tc := range []struct{ command, prefix, input, report, errorText string }{
		{"paper-demo", "case=", "synthetic-ledger-events", "paper-simulation", "合成台帳の結果を出力できません"},
		{"paper-demo", "合成台帳:", "synthetic-ledger-events", "paper-simulation", "合成台帳の結果を出力できません"},
		{"paper-replay", "戦略台帳再生:", "synthetic-bars", "paper-replay", ""},
		{"paper-replay", "model=", "synthetic-bars", "paper-replay", ""},
	} {
		t.Run(tc.command+"/"+tc.prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			err := run(t.Context(), []string{tc.command}, researchOutputFailure{prefix: tc.prefix})
			if err == nil || (tc.errorText == "" && !errors.Is(err, io.ErrClosedPipe)) ||
				(tc.errorText != "" && err.Error() != tc.errorText) {
				t.Fatalf("display failure was not propagated: %v", err)
			}
			input, report, record := readPaperProof(t, tc.input), readPaperProof(t, tc.report), readPaperProof(t, "research-run")
			var m struct {
				InputSHA  string `json:"input_sha256"`
				ReportSHA string `json:"report_sha256"`
			}
			if err := json.Unmarshal(record, &m); err != nil || !json.Valid(report) ||
				m.InputSHA != hash(input) || m.ReportSHA != hash(report) {
				t.Fatalf("display failure broke saved provenance: %v", err)
			}
		})
	}
}

func TestPaperDemoPreservesFailureResultWithoutClaimingSuccess(t *testing.T) {
	t.Chdir(t.TempDir())
	r, err := papertrade.Demo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r.Cases[0].Passed = false
	var out bytes.Buffer
	if err := publishPaperDemo(&out, r, save); err == nil || !strings.Contains(err.Error(), "期待状態と結果が一致しません") ||
		!strings.Contains(out.String(), "cases=9 / passed=8") {
		t.Fatalf("failed scenario was reported as successful: %q, %v", out.String(), err)
	}
	var saved papertrade.DemoReport
	if err := json.Unmarshal(readPaperProof(t, "paper-simulation"), &saved); err != nil || len(saved.Cases) != 9 || saved.Cases[0].Passed {
		t.Fatalf("saved proof lost the failed scenario: %v", err)
	}
}

func readPaperProof(t *testing.T, prefix string) []byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one file with prefix %s: %v, %v", prefix, paths, err)
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
