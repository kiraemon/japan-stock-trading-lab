package capturehistory

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
)

type syntheticHistoryResponse struct {
	fakeReader
	response json.RawMessage
}

func (s *syntheticHistoryResponse) TimeAndSales(context.Context, string) (json.RawMessage, error) {
	s.calls++
	return s.response, nil
}

type closedHistoryOutput struct{}

func (closedHistoryOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCapturePreservesInvalidProviderResponseAndStopsBeforeNextSymbol(t *testing.T) {
	for _, tc := range []struct{ name, response string }{
		{"unexpected_symbol", `{"Symbol":"9999","Exchange":1,"TradingPriceCount":0,"TradingPrice":[]}`},
		{"reported_count_mismatch", `{"Symbol":"7203","Exchange":1,"TradingPriceCount":1,"TradingPrice":[]}`},
		{"invalid_numeric_row", `{"Symbol":"7203","Exchange":1,"TradingPriceCount":1,"TradingPrice":[{"Time":"2026-10-15T09:00:00+09:00","Price":100,"Volume":-1}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &syntheticHistoryResponse{response: json.RawMessage(tc.response)}
			dir := t.TempDir()
			err := Capture(t.Context(), reader, kabu.Test, []string{"7203@1", "8306@1"}, dir, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "原応答はJSONに保存済み") || reader.calls != 3 {
				t.Fatalf("invalid response returned %v after %d reads", err, reader.calls)
			}
			files, err := filepath.Glob(filepath.Join(dir, "history-*.json"))
			if err != nil || len(files) != 1 {
				t.Fatalf("invalid response archive count: %v, %v", files, err)
			}
			raw, err := os.ReadFile(files[0])
			var archive Archive
			if err != nil || json.Unmarshal(raw, &archive) != nil || !archive.Complete || archive.Symbol != "7203@1" ||
				!bytes.Equal(archive.Trades, reader.response) || archive.Analysis.FullHistoryVerified || archive.Analysis.VolumeSemantics != "unverified" {
				t.Fatalf("invalid original response or analysis was lost: %+v, %v", archive, err)
			}
		})
	}
}

func TestCaptureKeepsDurableOriginalOnOutputFailure(t *testing.T) {
	reader := &fakeReader{}
	dir := t.TempDir()
	now := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
	var observed []CaptureTiming
	err := capture(t.Context(), reader, kabu.Test, []string{"7203@1", "8306@1"}, dir, closedHistoryOutput{},
		func() time.Time { return now }, func(record CaptureTiming) error {
			observed = append(observed, record)
			return nil
		})
	if err == nil || !strings.Contains(err.Error(), "履歴の保存結果を出力できません") || reader.calls != 3 || len(observed) != 1 {
		t.Fatalf("output failure returned %v after %d reads and %d observations", err, reader.calls, len(observed))
	}
	first := observed[0]
	path := filepath.Join(dir, first.File)
	info, err := os.Stat(path)
	if err != nil || info.Size() != first.Bytes || !first.Complete {
		t.Fatalf("archive unavailable after output failure: %+v, %v", first, err)
	}
	if sha, err := archiveDigest(path); err != nil || sha != first.SHA256 {
		t.Fatalf("archive bytes changed after output failure: %s, %v", sha, err)
	}
}
