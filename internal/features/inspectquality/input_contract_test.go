package inspectquality

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInspectSeparatesInvalidSnapshotFromBadRecordTimes(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 6, 22, 0, 0, 0, 0, time.UTC)
	invalid := example(at)
	invalid.FinishedAt = at.Add(-time.Second)
	writeExample(t, dir, "snapshot-time-invalid.json", invalid)
	partial := example(at)
	partial.Records[4].ReceivedAt = time.Time{}
	partial.Records = append(partial.Records, recordInput{Endpoint: "/synthetic-unknown", ReceivedAt: at, Data: json.RawMessage(`{"field":"fixture-private-marker"}`)})
	writeExample(t, dir, "snapshot-mixed.json", partial)
	r, err := Inspect(t.Context(), dir, "production")
	if err != nil || r.ValidFiles != 1 || r.InvalidFiles != 1 || r.UnknownEndpointRecords != 1 ||
		r.InvalidReceiveTimes != 1 || r.PriceAgeAtReceive.Count != 0 || r.BoardRecords != 1 || !r.NeedsReview {
		t.Fatalf("incorrect quality classification: %+v, %v", r, err)
	}

	path, err := Save(t.TempDir(), r)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "fixture-private-marker") || strings.Contains(string(data), "/synthetic-unknown") {
		t.Fatalf("report unavailable or exposed raw fields: %v", err)
	}
}

func TestInspectRejectsInvalidEnvironmentAndMissingDirectory(t *testing.T) {
	dir := t.TempDir()
	if r, err := Inspect(t.Context(), dir, "other"); err == nil || r.Files != 0 {
		t.Fatalf("invalid environment returned %+v, %v", r, err)
	}
	if r, err := Inspect(t.Context(), filepath.Join(dir, "missing"), "test"); err == nil || r.Files != 0 {
		t.Fatalf("missing directory returned %+v, %v", r, err)
	}
	if r, err := Inspect(t.Context(), dir, "test"); err == nil || r.Files != 0 {
		t.Fatalf("empty directory returned %+v, %v", r, err)
	}
}

func TestReportSaveFailureDoesNotPublishIncompleteResult(t *testing.T) {
	root := t.TempDir()
	blocked := filepath.Join(root, "obstruction")
	if err := os.WriteFile(blocked, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if path, err := Save(blocked, Report{Environment: "test"}); path != "" || err == nil {
		t.Fatalf("saving report to a file returned %q, %v", path, err)
	}
	if raw, err := os.ReadFile(blocked); err != nil || string(raw) != "keep" {
		t.Fatalf("existing output obstruction changed: %v", err)
	}
	dir := filepath.Join(root, "quality")
	invalid := Report{Environment: "test", PostCollectionGap: Range{Count: 1, Min: math.NaN()}}
	if path, err := Save(dir, invalid); path != "" || err == nil || !strings.Contains(err.Error(), "生成できません") {
		t.Fatalf("non-JSON report returned %q, %v", path, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("failed report left files: %v, %v", files, err)
	}
}
