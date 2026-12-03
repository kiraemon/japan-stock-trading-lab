package inspecthistory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInspectChoosesLatestAdmissibleReferenceAndCountsInvalidFiles(t *testing.T) {
	histories, snapshots := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(histories, "history-synthetic.json"), []byte(fixture()), 0600); err != nil {
		t.Fatal(err)
	}
	base := priorReference(t).board
	for _, tc := range []struct {
		file, environment, endpoint, volume string
		received                            time.Time
	}{
		{"snapshot-z-older.json", "production", "/board/7203@1", "0.4", time.Date(2026, 10, 15, 7, 0, 0, 0, time.UTC)},
		{"snapshot-a-latest.json", "production", "/board/7203@1", "0.3", time.Date(2026, 10, 15, 8, 0, 0, 0, time.UTC)},
		{"snapshot-future.json", "production", "/board/7203@1", "0.5", time.Date(2026, 10, 17, 8, 0, 0, 0, time.UTC)},
		{"snapshot-wrong-environment.json", "test", "/board/7203@1", "0.5", time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)},
		{"snapshot-wrong-endpoint.json", "production", "/board/9999@1", "0.5", time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)},
		{"snapshot-bad-volume.json", "production", "/board/7203@1", "-1", time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)},
	} {
		b := base
		b.TradingVolume = json.Number(tc.volume)
		body, err := json.Marshal(map[string]any{
			"schema_version": 1, "environment": tc.environment, "complete": true,
			"started_at": tc.received.Add(-time.Second), "finished_at": tc.received.Add(time.Second),
			"records": []any{map[string]any{"endpoint": tc.endpoint, "received_at": tc.received, "data": b}},
		})
		if err != nil || os.WriteFile(filepath.Join(snapshots, tc.file), body, 0600) != nil {
			t.Fatalf("could not create snapshot fixture %s: %v", tc.file, err)
		}
	}
	result, err := Inspect(t.Context(), histories, snapshots, "production")
	if err != nil || result.InvalidSnapshots != 1 || len(result.Archives) != 1 || len(result.Archives[0].Days) != 2 ||
		result.FullHistoryVerified || result.IndependentSourceVerified {
		t.Fatalf("inspection lost evidence or certified uncertain history: %+v, %v", result, err)
	}
	day := result.Archives[0].Days[0]
	if day.Reference != "snapshot-a-latest.json" || day.Matches == nil || !day.Matches.Volume || day.ReferenceSHA256 == "" {
		t.Fatalf("inspection selected the wrong reference: %+v", day)
	}
}

func TestInspectRejectsNonFileInputsAndDoesNotPromoteSaveFailure(t *testing.T) {
	histories, snapshots := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(histories, "history-not-a-file.json"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := Inspect(t.Context(), histories, snapshots, "production")
	if err == nil || !strings.Contains(err.Error(), "確認用ファイルを読み取れません") || len(r.Archives) != 0 {
		t.Fatalf("non-file input returned %+v, %v", r, err)
	}
	blocked := filepath.Join(t.TempDir(), "not-a-folder")
	const keep = "synthetic original file"
	if err := os.WriteFile(blocked, []byte(keep), 0600); err != nil {
		t.Fatal(err)
	}
	if path, err := Save(blocked, r); path != "" || err == nil {
		t.Fatalf("save to a file returned %q, %v", path, err)
	}
	if raw, err := os.ReadFile(blocked); err != nil || string(raw) != keep {
		t.Fatalf("save obstruction was not preserved: %v", err)
	}
}
