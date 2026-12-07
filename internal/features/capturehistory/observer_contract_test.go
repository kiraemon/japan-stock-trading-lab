package capturehistory

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/kabu"
)

func TestCaptureStopsIfAJustSavedArchiveCannotBeVerified(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		replace      bool
	}{
		{"removed before metadata read", "履歴保存結果の情報", false},
		{"replaced with directory before digest", "履歴保存結果のハッシュ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			r := &fakeReader{}
			var output bytes.Buffer
			notified := 0
			now := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
			write := func(directory string, a Archive) (string, error) {
				path, err := save(directory, a)
				if err != nil {
					return "", err
				}
				if err := os.Remove(path); err != nil {
					return "", err
				}
				if tc.replace {
					if err := os.Mkdir(path, 0700); err != nil {
						return "", err
					}
				}
				return path, nil
			}
			err := captureWithArchiveWriter(t.Context(), r, kabu.Test, []string{"7203@1", "8306@1"}, dir, &output,
				func() time.Time { return now }, func(CaptureTiming) error { notified++; return nil }, write)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || r.calls != 3 || notified != 0 || output.Len() != 0 {
				t.Fatalf("unverified archive returned %v, reads=%d, notifications=%d, output=%q", err, r.calls, notified, &output)
			}
		})
	}
}

func TestWallWaitRejectsAClockReadingBeforeItsPreviousSample(t *testing.T) {
	at := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
	calls := 0
	err := waitForWallTime(t.Context(), at.Add(time.Hour), func() time.Time {
		calls++
		if calls == 1 {
			return at
		}
		return at.Add(-time.Nanosecond)
	})
	if err == nil || !strings.Contains(err.Error(), "時計逆行") || calls != 2 {
		t.Fatalf("backwards observation returned %v after %d samples", err, calls)
	}
}

func TestAlignedRunRejectsAnInvalidDateBeforeFetching(t *testing.T) {
	options, c, reader := alignedOptions(t)
	options.Date = "invalid"
	err := RunAligned(t.Context(), reader, options, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "開始日") || len(c.waits) != 0 || reader.calls != 0 {
		t.Fatalf("invalid date reached scheduler or reader: %v, waits=%v, calls=%d", err, c.waits, reader.calls)
	}
	requireEmptyCaptureDirectory(t, options.Directory)
}

func TestAlignedRunCanCollectWithoutAnAfterRoundCallback(t *testing.T) {
	options, c, reader := alignedOptions(t)
	options.Symbols = options.Symbols[:1]
	stop := errors.New("synthetic stop before the second round")
	c.onWait = func(c *alignedTestClock, at time.Time) error {
		if len(c.waits) == 1 {
			c.at = at
			return nil
		}
		return stop
	}
	if err := RunAligned(t.Context(), reader, options, io.Discard); !errors.Is(err, stop) || len(c.waits) != 2 || reader.calls != 3 {
		t.Fatalf("capture without optional callback: err=%v, waits=%v, calls=%d", err, c.waits, reader.calls)
	}
	saved := rounds(t, options.Directory)
	if len(saved) != 1 || !saved[0].RawCompleted || !saved[0].RawOnTime {
		t.Fatalf("standalone capture did not save the first round: %+v", saved)
	}
}

func TestAnalysisRetainsEarliestAndLatestTradesAcrossUnorderedRows(t *testing.T) {
	at := time.Date(2026, 10, 15, 1, 0, 0, 0, time.UTC)
	received := []time.Time{at.Add(-time.Minute), at.Add(-2 * time.Minute), at}
	rows := make([]map[string]any, 0, len(received))
	for _, ts := range received {
		rows = append(rows, map[string]any{"Time": ts, "Price": 101, "Volume": 10})
	}
	raw, err := json.Marshal(map[string]any{"Symbol": "7203", "Exchange": 1, "TradingPriceCount": len(rows), "TradingPrice": rows})
	if err != nil {
		t.Fatal(err)
	}
	a := Analyze(Archive{Symbol: "7203@1", Trades: raw, StartedAt: at, FinishedAt: at, Complete: true})
	if len(a.Days) != 1 || a.InvalidRows != 0 || !a.CountMatches {
		t.Fatalf("valid unordered rows disappeared: %+v", a)
	}
	day := a.Days[0]
	if !day.First.Equal(received[1]) || !day.Last.Equal(received[2]) || day.Rows != 3 || day.SumVolume != 30 {
		t.Fatalf("unordered range computed incorrectly: %+v", day)
	}
}
