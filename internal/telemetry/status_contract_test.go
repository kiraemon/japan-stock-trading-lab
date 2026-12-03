package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestObserveRejectsInconsistentStatusWithoutExposingFields(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "runtime", "test.json")
	started := time.Date(2026, 6, 22, 0, 0, 0, 0, time.UTC)
	updated := started.Add(2 * time.Second)
	base := Record{Version: 1, RunID: strings.Repeat("a", 32), Environment: "test", State: "active",
		Phase: "collecting", StartedAt: started, UpdatedAt: updated, Planned: 2}
	for _, tc := range []struct {
		name   string
		mutate func(*Record)
	}{
		{"wrong_schema", func(r *Record) { r.Version++ }},
		{"wrong_environment", func(r *Record) { r.Environment = "production" }},
		{"run_identity_not_hex", func(r *Record) { r.RunID = strings.Repeat("z", 32) }},
		{"private_value_as_phase", func(r *Record) { r.Phase = "synthetic-private-marker" }},
		{"invalid_state", func(r *Record) { r.State = "done" }},
		{"clock_reversed", func(r *Record) { r.UpdatedAt = started.Add(-time.Second) }},
		{"zero_planned", func(r *Record) { r.Planned = 0 }},
		{"saved_past_plan", func(r *Record) { r.Saved, r.Complete, r.LastSavedAt = 3, 3, &updated }},
		{"negative_complete", func(r *Record) { r.Complete, r.Partial = -1, 1 }},
		{"disagreeing_counters", func(r *Record) { r.Complete = 1 }},
		{"missing_save_time", func(r *Record) { r.Saved, r.Complete = 1, 1 }},
		{"future_save_time", func(r *Record) {
			future := updated.Add(time.Second)
			r.Saved, r.Complete, r.LastSavedAt = 1, 1, &future
		}},
		{"active_with_finish", func(r *Record) { r.FinishedAt = &updated }},
		{"incomplete_completed", func(r *Record) { r.State, r.FinishedAt = "completed", &updated }},
		{"terminal_without_finish", func(r *Record) { r.State = "failed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := base
			tc.mutate(&record)
			if err := write(path, record); err != nil {
				t.Fatal(err)
			}
			if got := Observe(root, "test", updated); !reflect.DeepEqual(got, Observation{State: "unavailable"}) {
				t.Fatalf("invalid status was visible: %+v", got)
			}
		})
	}
}

func TestFinishMarksRuntimeFailedIfDailySummaryCannotBeSaved(t *testing.T) {
	root := t.TempDir()
	session, err := Start(t.Context(), root, "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Finish("interrupted") })
	if err := session.Phase("not-a-phase"); err == nil {
		t.Fatal("invalid phase was accepted")
	}
	if err := session.Saved(true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sessions"), []byte("synthetic obstruction"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := session.Finish("completed"); err == nil {
		t.Fatal("missing daily summary was reported as success")
	}
	if got := Observe(root, "test", time.Now()); got.State != "failed" || got.Saved != 1 || got.Planned != 1 {
		t.Fatalf("incomplete publication gave %+v", got)
	}
	raw, err := os.ReadFile(filepath.Join(root, "runtime", "test.json"))
	var saved Record
	if err != nil || json.Unmarshal(raw, &saved) != nil || saved.FinishedAt == nil || !saved.FinishedAt.Equal(saved.UpdatedAt) {
		t.Fatalf("terminal runtime evidence unavailable: %+v, %v", saved, err)
	}
}
