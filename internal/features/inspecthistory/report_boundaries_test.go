package inspecthistory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSnapshotReferenceRejectsFailedAndOutOfWindowBoardRecords(t *testing.T) {
	histories, snapshots := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(histories, "history-synthetic.json"), []byte(fixture()), 0600); err != nil {
		t.Fatal(err)
	}
	good := priorReference(t)
	wrong := good.board
	wrong.TradingVolume = json.Number("99")
	start := good.received.Add(time.Second)
	record := func(received time.Time, data any, errorText string) map[string]any {
		return map[string]any{"endpoint": "/board/7203@1", "received_at": received, "data": data, "error": errorText}
	}
	for _, tc := range []struct {
		name       string
		start, end time.Time
		records    []map[string]any
	}{
		{"valid", good.received.Add(-time.Second), start, []map[string]any{record(good.received, good.board, "")}},
		{"invalid-rows", start, start.Add(time.Second), []map[string]any{
			record(start.Add(time.Second), wrong, "synthetic read failure"),
			record(good.received.Add(500*time.Millisecond), wrong, ""),
			record(start.Add(4*time.Second), wrong, ""),
			record(start.Add(time.Second), "wrong board shape", ""),
		}},
	} {
		raw, err := json.Marshal(map[string]any{"schema_version": 1, "environment": "production", "complete": true,
			"started_at": tc.start, "finished_at": tc.end, "records": tc.records})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(snapshots, "snapshot-"+tc.name+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Inspect(t.Context(), histories, snapshots, "production")
	if err != nil || r.InvalidSnapshots != 0 || len(r.Archives) != 1 || len(r.Archives[0].Days) != 2 {
		t.Fatalf("valid comparison lost: %+v, %v", r, err)
	}
	day := r.Archives[0].Days[0]
	if day.Reference != "snapshot-valid.json" || day.Matches == nil || !day.Matches.Volume {
		t.Fatalf("invalid row replaced the valid quote: %+v", day)
	}
}

func TestInspectStopsOnUnknownEnvironmentAndUnreadableSnapshotEntries(t *testing.T) {
	histories, snapshots := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(histories, "history-synthetic.json"), []byte(fixture()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(snapshots, "snapshot-is-directory.json"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ environment, path, reason string }{
		{"unknown", snapshots, "環境はtestまたはproduction"},
		{"production", filepath.Join(snapshots, "["), "スナップショットの一覧"},
		{"production", snapshots, "確認用ファイルを読み取れません"},
	} {
		r, err := Inspect(t.Context(), histories, tc.path, tc.environment)
		if err == nil || !strings.Contains(err.Error(), tc.reason) || len(r.Archives) != 0 || r.FullHistoryVerified {
			t.Fatalf("invalid inspection returned %+v, %v, want %q", r, err, tc.reason)
		}
	}
}

func TestNumericExchangeAndLastTradeMakingANewLowRemainComparable(t *testing.T) {
	raw := strings.NewReplacer(
		`"Exchange":"1"`, `"Exchange":1`,
		`"Price":102`, `"Price":100`,
		`"HighPrice":102`, `"HighPrice":101`,
		`"LowPrice":101`, `"LowPrice":100`,
		`"CurrentPrice":102`, `"CurrentPrice":100`,
	).Replace(fixture())
	c := analyze([]byte(raw), "history-synthetic.json", "production", nil)
	if !c.Valid || c.Symbol != "7203@1" || len(c.Days) != 2 {
		t.Fatalf("numeric exchange was not normalized: %+v", c)
	}
	day := c.Days[1]
	if day.Matches == nil || !day.Matches.Open || !day.Matches.High || !day.Matches.Low || !day.Matches.Last {
		t.Fatalf("last trade did not update the day's low: %+v", day)
	}
	if _, ok := rat(json.Number(strings.Repeat("1", 65))); ok {
		t.Fatal("oversized price accepted")
	}
}

func TestInspectAllowsExactlyTheCumulativeReadLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history-synthetic.json")
	raw := []byte(fixture())
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	const limit = 256 << 20
	total := int64(limit - len(raw))
	if data, err := readFile(path, &total); err != nil || len(data) != len(raw) || total != limit {
		t.Fatalf("exact limit refused: bytes=%d total=%d err=%v", len(data), total, err)
	}
	if data, err := readFile(path, &total); err == nil || data != nil || total != limit {
		t.Fatalf("remaining bytes were miscounted: bytes=%d total=%d err=%v", len(data), total, err)
	}
}

func TestInspectSaveDiscardsPartialReportAfterEncodingFailure(t *testing.T) {
	dir := t.TempDir()
	invalid := Report{Version: 1, Environment: "test", CreatedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}
	if path, err := Save(dir, invalid); path != "" || err == nil || !strings.Contains(err.Error(), "JSONを生成できません") {
		t.Fatalf("invalid report escaped encoding: %q, %v", path, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("encoding failure left report files: %v, %v", files, err)
	}
}
