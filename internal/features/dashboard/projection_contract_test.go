package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadKeepsLatestObservationsAndBoundsTheWatchlist(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 6, 22, 0, 0, 0, 0, time.UTC)
	write := func(file string, finished time.Time, records []map[string]any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"schema_version": 1, "environment": "test", "started_at": start, "finished_at": finished,
			"complete": true, "records": records})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(symbol string, at time.Time, data any) map[string]any {
		return map[string]any{"endpoint": "/board/" + symbol, "received_at": at, "data": data}
	}
	var records []map[string]any
	for i := 55; i >= 0; i-- {
		market := []int{1, 3, 5, 6}[i%4]
		symbol := fmt.Sprintf("%04d@%d", i, market)
		records = append(records, entry(symbol, start.Add(10*time.Second), map[string]any{"CurrentPrice": 100 + i}))
	}
	for _, symbol := range []string{"bad@1", "0000@2", "00a0@1"} {
		records = append(records, entry(symbol, start, map[string]any{"CurrentPrice": 999}))
	}
	records = append(records, entry("AAAA@1", time.Time{}, map[string]any{"CurrentPrice": 999}))
	write("snapshot-first.json", start.Add(20*time.Second), records)
	write("snapshot-late-archive.json", start.Add(30*time.Second), []map[string]any{
		entry("0000@1", start.Add(5*time.Second), map[string]any{"CurrentPrice": 90, "SymbolName": "stale name"}),
		entry("0001@3", start.Add(25*time.Second), map[string]any{"CurrentPrice": 0, "SymbolName": strings.Repeat("x", 241)}),
	})
	write("unrelated.json", start.Add(time.Hour), records[:1])
	v, err := Read(t.Context(), root, "test", start.Add(time.Minute))
	if err != nil || v.Files != 2 || v.CompleteFiles != 2 || v.InvalidFiles != 0 || len(v.Quotes) != 50 || v.Quotes[49].Symbol != "0049@3" {
		t.Fatalf("bounded projection returned files=%d quotes=%d err=%v", v.Files, len(v.Quotes), err)
	}
	latest := v.Quotes[0]
	if latest.Symbol != "0000@1" || latest.Name != latest.Symbol || latest.Price == nil || *latest.Price != 100 || latest.MarketTime != nil ||
		len(latest.Points) != 2 || latest.Points[0].Price != 90 || latest.Points[1].Price != 100 || !latest.ReceivedAt.Equal(start.Add(10*time.Second)) {
		t.Fatalf("latest quote was replaced by a late archive: %+v", latest)
	}
	if q := v.Quotes[1]; q.Symbol != "0001@3" || q.Name != q.Symbol || q.Price != nil || len(q.Points) != 1 || q.Points[0].Price != 101 {
		t.Fatalf("invalid new quote should leave price unknown: %+v", q)
	}
}

func TestReadRefusesOversizedSnapshotCollection(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "test")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "snapshot-0.json")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const size = 64<<20 + 1
	resizeErr := f.Truncate(size)
	closeErr := f.Close()
	if resizeErr != nil || closeErr != nil {
		t.Fatalf("oversized fixture: %v; close: %v", resizeErr, closeErr)
	}
	if _, counted, err := readOne(path); err == nil || counted != size {
		t.Fatalf("oversized snapshot counted %d, err=%v", counted, err)
	}
	for i := 1; i < 4; i++ {
		if err := os.Link(path, filepath.Join(dir, fmt.Sprintf("snapshot-%d.json", i))); err != nil {
			t.Fatal(err)
		}
	}
	v, err := Read(t.Context(), root, "test", time.Now())
	if err == nil || !strings.Contains(err.Error(), "256MiB") || v.Bytes != size*4 || len(v.Quotes) != 0 {
		t.Fatalf("oversized collection returned bytes=%d quotes=%d err=%v", v.Bytes, len(v.Quotes), err)
	}
}

func TestReadRejectsInvalidRootsAndDirectNonFileInputs(t *testing.T) {
	root := t.TempDir()
	if _, err := Read(t.Context(), root, "invalid", time.Now()); err == nil {
		t.Fatal("unknown environment was accepted")
	}
	if _, err := Read(t.Context(), filepath.Join(root, "invalid\x00root"), "test", time.Now()); err == nil || !strings.Contains(err.Error(), "保存データを読み込めません") {
		t.Fatalf("invalid path returned %v", err)
	}
	for _, path := range []string{root, filepath.Join(root, "absent.json")} {
		if _, counted, err := readOne(path); err == nil || counted != 0 {
			t.Fatalf("non-file snapshot counted %d, err=%v", counted, err)
		}
	}
}

func TestStatusEncodingFailureReturnsGenericErrorAndAssetsRespectHead(t *testing.T) {
	h := Handler(18700, func(context.Context, string) (View, error) {
		invalid := math.NaN()
		return View{Quotes: []Quote{{Price: &invalid, Name: "synthetic-property-to-omit"}}}, nil
	}, nil)
	status := httptest.NewRecorder()
	h.ServeHTTP(status, httptest.NewRequest(http.MethodGet, "http://localhost:18700/api/status", nil))
	if status.Code != http.StatusInternalServerError || !strings.Contains(status.Body.String(), "表示結果を生成できません") ||
		strings.Contains(status.Body.String(), "synthetic-property-to-omit") {
		t.Fatalf("encoding failure returned %d %q", status.Code, status.Body)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "http://localhost:18700/assets/mark.svg", nil))
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/svg+xml" ||
			(method == http.MethodHead && w.Body.Len() != 0) || (method == http.MethodGet && !strings.Contains(w.Body.String(), "<svg")) {
			t.Fatalf("%s on the logo returned %d, body bytes=%d", method, w.Code, w.Body.Len())
		}
	}
}
