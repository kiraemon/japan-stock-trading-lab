package main

import (
	"bytes"
	"os"
	"testing"
)

func TestQualitySaveFailurePreservesOriginalAndPrintsNoSummary(t *testing.T) {
	t.Chdir(t.TempDir())
	const snapshot = "data/test/snapshot-fabricated.json"
	const original = `{"schema_version":1,"environment":"test","started_at":"2026-06-22T00:00:00Z","finished_at":"2026-06-22T00:00:01Z","complete":true,"records":[{"endpoint":"/board/0000@1","received_at":"2026-06-22T00:00:00Z","data":{"CurrentPrice":100,"CurrentPriceTime":"2026-06-22T00:00:00Z"}}]}`
	writeInspectionFixture(t, snapshot, original)
	const qualityPath = "data/quality"
	const obstruction = "synthetic existing file"
	writeInspectionFixture(t, qualityPath, obstruction)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"-environment", "test"}, &out); err == nil || out.Len() != 0 {
		t.Fatalf("a failed quality save produced a summary: %q, error=%v", out.String(), err)
	}
	for path, want := range map[string]string{snapshot: original, qualityPath: obstruction} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("existing file at %s changed: %v", path, err)
		}
	}
}
