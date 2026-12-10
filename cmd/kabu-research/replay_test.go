package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplayDefaultFixtureAndSavedInputHaveIdenticalSignals(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, variant := range []string{"A", "B"} {
		var out bytes.Buffer
		if err := run(context.Background(), []string{"replay", "-direction", "short", "-variant", variant}, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "observed_closed_minutes=111 / signal_candidates=1") || !strings.Contains(out.String(), "forward_test=false / execution_included=false") {
			t.Fatal("replay scope lost")
		}
		if variant == "B" && !strings.Contains(out.String(), "accepted=false / reason=volume_below_1_5x_previous_5") {
			t.Fatal("B fixture rejection hidden")
		}
	}
	inputs, _ := filepath.Glob("data/research/synthetic-bars-*.json")
	if len(inputs) != 2 {
		t.Fatal("fixture source not saved")
	}
	before, _ := filepath.Glob("data/research/signal-replay-*.json")
	for _, input := range inputs {
		if err := run(context.Background(), []string{"replay", "-input", input, "-direction", "short", "-variant", "A"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := filepath.Glob("data/research/signal-replay-*.json")
	if len(before) != 2 || len(after) != 4 {
		t.Fatal("replay overwrote earlier output")
	}
	var originalA []byte
	aCount := 0
	for _, path := range after {
		raw, _ := os.ReadFile(path)
		var report struct {
			Rule string `json:"strategy_version"`
		}
		if json.Unmarshal(raw, &report) != nil {
			t.Fatal("replay decode")
		}
		if strings.HasSuffix(report.Rule, "-A") {
			aCount++
			if originalA == nil {
				originalA = raw
			} else if !bytes.Equal(originalA, raw) {
				t.Fatal("same saved fixture changed replay events")
			}
		}
	}
	if aCount != 3 {
		t.Fatal("expected original A and two saved-source A replays")
	}
	manifests, _ := filepath.Glob("data/research/research-run-*.json")
	for _, path := range manifests {
		raw, _ := os.ReadFile(path)
		var m struct {
			InputFile string `json:"input_file"`
			InputSHA  string `json:"input_sha256"`
		}
		if json.Unmarshal(raw, &m) != nil {
			t.Fatal("manifest decode")
		}
		input, _ := os.ReadFile(filepath.Join("data/research", m.InputFile))
		if m.InputSHA != hash(input) {
			t.Fatal("input hash cannot resolve original saved bytes")
		}
	}
}

func TestReplayRejectsInvalidDatasetBeforeSavingReport(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("invalid.json", []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := run(t.Context(), []string{"replay", "-input", "invalid.json"}, &out)
	if err == nil || !strings.Contains(err.Error(), "分足データ") || out.Len() != 0 {
		t.Fatalf("invalid replay produced a result: %q, %v", out.String(), err)
	}
	if _, err := os.Stat("data"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed validation created a report directory: %v", err)
	}
}

func TestReplayBlockedStoragePreservesInputAndReportsFailure(t *testing.T) {
	for _, hasInput := range []bool{false, true} {
		name := "save built-in input"
		if hasInput {
			name = "save report from explicit input"
		}
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			args := []string{"replay"}
			var input []byte
			if hasInput {
				input = writeFabricatedBars(t, "input.json", "0000@1")
				args = append(args, "-input", "input.json")
			}
			original := []byte("preserved")
			if err := os.WriteFile("data", original, 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "研究保存先") || out.Len() != 0 {
				t.Fatalf("failed save produced a replay result: %q, %v", out.String(), err)
			}
			if got, err := os.ReadFile("data"); err != nil || !bytes.Equal(got, original) {
				t.Fatalf("failed save replaced the occupying file: %v", err)
			}
			if hasInput {
				if got, err := os.ReadFile("input.json"); err != nil || !bytes.Equal(got, input) {
					t.Fatalf("failed save changed the input: %v", err)
				}
			}
		})
	}
}

func TestReplayOutputFailurePreservesSavedReportAndInput(t *testing.T) {
	for _, prefix := range []string{"シグナル再生:", "date=", "signal_at=", "保存:"} {
		t.Run(prefix, func(t *testing.T) {
			t.Chdir(t.TempDir())
			args := []string{"replay", "-direction", "short", "-variant", "A"}
			err := run(t.Context(), args, researchOutputFailure{prefix: prefix})
			if err == nil || prefix == "保存:" && !errors.Is(err, io.ErrClosedPipe) ||
				prefix != "保存:" && err.Error() != "再生結果を出力できません" {
				t.Fatalf("replay output failure was not propagated: %v", err)
			}
			read := func(prefix string) []byte {
				t.Helper()
				paths, err := filepath.Glob(filepath.Join("data", "research", prefix+"-*.json"))
				if err != nil || len(paths) != 1 {
					t.Fatalf("expected one %s file: %v, %v", prefix, paths, err)
				}
				raw, err := os.ReadFile(paths[0])
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			var m struct {
				InputSHA  string `json:"input_sha256"`
				ReportSHA string `json:"report_sha256"`
			}
			input, report, manifest := read("synthetic-bars"), read("signal-replay"), read("research-run")
			if err := json.Unmarshal(manifest, &m); err != nil || !json.Valid(report) ||
				m.InputSHA != hash(input) || m.ReportSHA != hash(report) {
				t.Fatalf("failed display left unverified artifacts: %v", err)
			}
		})
	}
}
