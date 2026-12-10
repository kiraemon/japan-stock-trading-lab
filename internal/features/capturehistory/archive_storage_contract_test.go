package capturehistory

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
)

func TestCaptureRejectsInvalidScopeBeforeRequestingData(t *testing.T) {
	for _, tc := range []struct {
		environment kabu.Environment
		symbols     []string
		reason      string
	}{
		{"unsupported", []string{"7203@1"}, "test/production"},
		{kabu.Test, nil, "1〜10銘柄"},
		{kabu.Test, make([]string, 11), "1〜10銘柄"},
		{kabu.Test, []string{"7203@1", "7203@1"}, "重複"},
	} {
		reader := &fakeReader{}
		dir := t.TempDir()
		var out bytes.Buffer
		err := Capture(t.Context(), reader, tc.environment, tc.symbols, dir, &out)
		if err == nil || !strings.Contains(err.Error(), tc.reason) || reader.calls != 0 || out.Len() != 0 {
			t.Fatalf("invalid scope returned %v, requests=%d, output=%q", err, reader.calls, &out)
		}
		requireEmptyCaptureDirectory(t, dir)
	}
}

func TestCaptureRefusesToPublishUnencodableHistory(t *testing.T) {
	reader := &syntheticHistoryResponse{response: json.RawMessage(`{"broken":`)}
	dir := t.TempDir()
	var out bytes.Buffer
	var notifications int
	now := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
	err := capture(t.Context(), reader, kabu.Test, []string{"7203@1", "8306@1"}, dir, &out,
		func() time.Time { return now }, func(CaptureTiming) error { notifications++; return nil })
	if err == nil || !strings.Contains(err.Error(), "履歴JSONを生成できません") ||
		reader.calls != 3 || notifications != 0 || out.Len() != 0 {
		t.Fatalf("unencodable capture returned %v, requests=%d, notifications=%d, output=%q", err, reader.calls, notifications, &out)
	}
	requireEmptyCaptureDirectory(t, dir)
}

func TestAlignedRoundEncodingFailureCleansTemporaryRecord(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "aligned-previous.json")
	if err := os.WriteFile(original, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	round := AlignedRound{StartedAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}
	if path, err := saveAlignedRound(dir, round); path != "" || err == nil || !strings.Contains(err.Error(), "毎分履歴の記録を生成できません") {
		t.Fatalf("unencodable round escaped: %q, %v", path, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(original) {
		t.Fatalf("partial round or missing previously saved record: %v, %v", files, err)
	}
	if raw, err := os.ReadFile(original); err != nil || string(raw) != "preserve" {
		t.Fatalf("previous record changed: %q, %v", raw, err)
	}
}

func TestUnreadableArchiveHasNoDigestAndFinalizeErrorProtectsPath(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{filepath.Join(dir, "missing.json"), dir} {
		if digest, err := archiveDigest(path); digest != "" || err == nil || !strings.Contains(err.Error(), "ハッシュを確認できません") {
			t.Fatalf("unreadable archive had a digest: %q, %v", digest, err)
		}
	}
	const message = "履歴JSONを確定できません"
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{syscall.Errno(5), message + "（OSコード=5）"},
		{errors.New("synthetic filesystem detail"), message},
	} {
		err := fileFinalizeError(message, &os.PathError{Op: "rename", Path: "synthetic-private-path", Err: tc.cause})
		if err.Error() != tc.want {
			t.Fatalf("finalize error = %q, want %q", err, tc.want)
		}
	}
}

func TestAnalysisWithInvertedOrMismatchedReferenceAvoidsVolumeMatch(t *testing.T) {
	f := &fakeReader{}
	data, err := f.TimeAndSales(t.Context(), "7203@1")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
	for _, boards := range [][2]json.RawMessage{
		{json.RawMessage(`{"Symbol":"7203","Exchange":1,"TradingVolume":31}`), json.RawMessage(`{"Symbol":"7203","Exchange":1,"TradingVolume":29}`)},
		{json.RawMessage(`{"Symbol":"8306","Exchange":1,"TradingVolume":29}`), json.RawMessage(`{"Symbol":"7203","Exchange":1,"TradingVolume":31}`)},
	} {
		got := Analyze(Archive{Trades: data, Symbol: "7203@1", Complete: true, StartedAt: at, FinishedAt: at,
			BoardBefore: boards[0], BoardAfter: boards[1]})
		if !got.IdentityMatches || !got.CountMatches || got.InvalidRows != 0 || got.SumVolumeMatchesBracket ||
			got.MaxVolumeMatchesBracket || got.FullHistoryVerified {
			t.Fatalf("invalid reference distorted evidence: %+v", got)
		}
	}
}

func requireEmptyCaptureDirectory(t *testing.T, dir string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("capture left artifacts: %v, %v", files, err)
	}
}
