package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInvalidArgumentsAndMissingData(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"-environment", "wrong"}, {"unexpected"}, {"-environment", "production"}} {
		if err := run(context.Background(), args, &bytes.Buffer{}); err == nil {
			t.Fatal("expected error")
		}
	}
	if err := run(context.Background(), []string{"-h"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

type unavailableOutput struct{}

func (unavailableOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func writeInspectionFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestQualityReportsTimingAndKeepsEvidenceWhenOutputFails(t *testing.T) {
	t.Chdir(t.TempDir())
	start := time.Date(2026, 6, 22, 0, 0, 0, 0, time.UTC)
	for i := range 2 {
		at := start.Add(time.Duration(i) * 11 * time.Second)
		body := fmt.Sprintf(`{"schema_version":1,"environment":"test","started_at":%q,"finished_at":%q,"complete":true,"records":[{"endpoint":"/board/0000@1","received_at":%q,"data":{"CurrentPrice":100,"CurrentPriceTime":%q,"private_marker":"fixture-private"}}]}`,
			at.Format(time.RFC3339), at.Add(time.Second).Format(time.RFC3339), at.Format(time.RFC3339), at.Add(-time.Second).Format(time.RFC3339))
		writeInspectionFixture(t, fmt.Sprintf("data/test/snapshot-%d.json", i), body)
	}
	var out bytes.Buffer
	args := []string{"-environment", "test"}
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"environment=test / files=2 / valid=2", "min=10.000 / max=10.000 / count=1", "min=1.000 / max=1.000 / count=2", "判定: 要確認"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("quality summary missing %q: %s", want, &out)
		}
	}
	if err := run(t.Context(), args, unavailableOutput{}); err == nil || !strings.Contains(err.Error(), "品質結果を出力できません") {
		t.Fatalf("closed console returned %v", err)
	}
	files, err := filepath.Glob("data/quality/quality-*.json")
	if err != nil || len(files) != 2 {
		t.Fatalf("expected an independent report for each run: %v, %v", files, err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil || bytes.Contains(raw, []byte("fixture-private")) {
			t.Fatalf("report unavailable or exposed a raw value: %v", err)
		}
	}
}

func TestHistoryReportsComparedDayAndPreservesOriginalOnSaveFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "data/history/test/history-synthetic.json"
	const fixture = `{"schema_version":1,"environment":"test","symbol":"0000@1","complete":true,"started_at":"2026-06-22T00:01:00Z","history_received_at":"2026-06-22T00:01:30Z","finished_at":"2026-06-22T00:01:31Z","board_after":{"Symbol":"0000","Exchange":1,"OpeningPrice":100,"HighPrice":100,"LowPrice":100,"CurrentPrice":100,"TradingVolume":10,"OpeningPriceTime":"2026-06-22T00:00:10Z","CurrentPriceTime":"2026-06-22T00:00:10Z","TradingVolumeTime":"2026-06-22T00:00:10Z"},"time_and_sales":{"Symbol":"0000","Exchange":"1","TradingPriceCount":1,"TradingPrice":[{"Time":"2026-06-22T00:00:10Z","Price":100,"Volume":10}]}}`
	writeInspectionFixture(t, path, fixture)
	args := []string{"-environment", "test", "-history"}
	writeInspectionFixture(t, "data/quality", "synthetic path obstruction")
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err == nil || out.Len() != 0 {
		t.Fatalf("failed save returned %q, %v", &out, err)
	}
	if err := os.Remove("data/quality"); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), "rows=1 / minutes_with_trades=1 / unfinished_minutes=0 / reference=true") ||
		!strings.Contains(out.String(), "open=true / high=true / low=true / last=true / volume=true / opening_time=true / last_time=true") {
		t.Fatalf("history comparison returned %q, %v", &out, err)
	}
	if err := run(t.Context(), args, unavailableOutput{}); err == nil || !strings.Contains(err.Error(), "履歴確認結果を出力できません") {
		t.Fatalf("closed console returned %v", err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != fixture {
		t.Fatalf("source archive changed: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, args, io.Discard); err == nil || errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("canceled inspection returned %v", err)
	}
}

func TestHistoryModeReportsInvalidArchiveWithoutRawData(t *testing.T) {
	t.Chdir(t.TempDir())
	if os.MkdirAll("data/history/production", 0700) != nil {
		t.Fatal("mkdir")
	}
	if os.WriteFile("data/history/production/history-synthetic.json", []byte(`{"schema_version":99,"secret":"synthetic-do-not-log"}`), 0600) != nil {
		t.Fatal("write")
	}
	var output bytes.Buffer
	if err := run(context.Background(), []string{"-history"}, &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "valid=false") || strings.Contains(output.String(), "synthetic-do-not-log") {
		t.Fatal("history report contract failed")
	}
	files, _ := filepath.Glob("data/quality/history-check-*.json")
	if len(files) != 1 {
		t.Fatal("report not saved")
	}
}
