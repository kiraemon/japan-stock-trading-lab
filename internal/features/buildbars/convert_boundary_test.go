package buildbars

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestHistoryRequiresArchiveIdentityAndHonorsCancellation(t *testing.T) {
	raw := archiveFixture(`[{"Time":"2026-10-16T09:00:00+09:00","Price":100,"Volume":1}]`, 1, "2026-10-16T10:00:00+09:00")
	quotedExchange := bytes.Replace(raw, []byte(`"Exchange":1`), []byte(`"Exchange":"1"`), 1)
	if d, err := FromHistory(t.Context(), quotedExchange); err != nil || len(d.Days) != 1 || d.Symbol != "7203@1" ||
		d.Source.SHA256 != sourceHash(quotedExchange) {
		t.Fatalf("quoted market identity was lost: %+v, %v", d, err)
	}
	wrongExchange := bytes.Replace(raw, []byte(`"Exchange":1`), []byte(`"Exchange":2`), 1)
	if d, err := FromHistory(t.Context(), wrongExchange); err == nil || !strings.Contains(err.Error(), "銘柄・市場") || len(d.Days) != 0 {
		t.Fatalf("unbound market identity was admitted: %+v, %v", d, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if d, err := FromHistory(ctx, raw); err == nil || !strings.Contains(err.Error(), "分足変換を中断") || len(d.Days) != 0 {
		t.Fatalf("cancelled conversion returned bars: %+v, %v", d, err)
	}
}

func TestHistoryRejectsInvalidRowsWithoutReturningPartialBars(t *testing.T) {
	const first = `{"Time":"2026-10-16T09:00:10+09:00","Price":100,"Volume":20}`
	const next = `{"Time":"2026-10-16T09:00:20+09:00","Price":100,"Volume":10}`
	const received = "2026-10-16T09:01:00+09:00"
	for _, tc := range []struct{ name, replacement, reason string }{
		{"invalid price", strings.Replace(next, "100", "-100", 1), "価格"},
		{"fractional share", strings.Replace(next, `"Volume":10`, `"Volume":1.5`, 1), "出来高の株数"},
		{"aggregate overflows", strings.Replace(next, `"Volume":10`, `"Volume":9223372036854775807`, 1), "分足出来高の上限"},
		{"time after receipt", strings.Replace(next, "09:00:20", "09:01:03", 1), "不正時刻"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := FromHistory(t.Context(), archiveFixture("["+first+","+tc.replacement+"]", 2, received))
			if err == nil || !strings.Contains(err.Error(), tc.reason) || len(d.Days) != 0 {
				t.Fatalf("invalid source produced partial bars: %+v, %v", d, err)
			}
		})
	}
}

func TestHistoryFlagsAmbiguousCloseAndSortsDaysWithoutChangingRows(t *testing.T) {
	raw := archiveFixture(`[
		{"Time":"2026-10-15T09:00:00+09:00","Price":100,"Volume":1},
		{"Time":"2026-10-15T09:00:40+09:00","Price":102,"Volume":2},
		{"Time":"2026-10-15T09:00:40+09:00","Price":101,"Volume":3},
		{"Time":"2026-10-15T09:02:00+09:00","Price":103,"Volume":4},
		{"Time":"2026-10-16T09:00:00+09:00","Price":104,"Volume":5}
	]`, 5, "2026-10-16T10:00:00+09:00")
	d, err := FromHistory(t.Context(), raw)
	if err != nil || len(d.Days) != 2 || d.Days[0].Date != "2026-10-15" || d.Days[1].Date != "2026-10-16" ||
		len(d.Days[0].Bars) != 2 || len(d.Days[1].Bars) != 1 {
		t.Fatalf("days and observed bars were not retained: %+v, %v", d, err)
	}
	first, next := d.Days[0].Bars[0], d.Days[0].Bars[1]
	if !next.Start.Equal(marketdata.Clock("2026-10-15", 9, 2)) || next.FirstRow != 4 ||
		first.Close != 101*marketdata.PriceScale || first.LastRow != 3 || first.Volume == nil || *first.Volume != 6 ||
		!has(first.Issues, "close_order_unverified") || has(first.Issues, "open_order_unverified") {
		t.Fatalf("same-timestamp trades lost order ambiguity or row positions: %+v, %+v", first, next)
	}
}

func TestCSVRejectsUnreadableOrInvalidRowsBeforePublishingBars(t *testing.T) {
	const header = "date,time,open,high,low,close,volume\n"
	const known = "2026/10/16,09:00,100,102,99,101,20\n"
	const next = "2026/10/16,09:01,100,102,99,101,20\n"
	received := marketdata.Clock("2026-10-16", 10, 0)
	for _, tc := range []struct{ name, raw, reason string }{
		{"empty input", "", "見出し"},
		{"missing volume column", strings.TrimSuffix(header, ",volume\n") + "\n", "必要列"},
		{"short row", header + known + strings.TrimSuffix(next, ",20\n") + "\n", "行形式"},
		{"invalid price", header + known + strings.Replace(next, ",100,", ",bad,", 1), "価格"},
		{"invalid volume", header + known + strings.Replace(next, ",20\n", ",-1\n", 1), "出来高の株数"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := FromCSV(t.Context(), []byte(tc.raw), "7203@1", "production", "start", received)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || len(d.Days) != 0 {
				t.Fatalf("invalid CSV produced partial bars: %+v, %v", d, err)
			}
		})
	}
}

func TestCSVExplicitLabelsPreserveUnfinishedBarAndReceiptBoundary(t *testing.T) {
	const headers = "date,time,open,high,low,close,volume\n"
	const row = "2026/10/16,09:00,100,102,99,101,20\n"
	received := marketdata.Clock("2026-10-16", 9, 0)
	raw := []byte(headers + row)
	d, err := FromCSV(t.Context(), raw, "7203@1", "test", "start", received)
	if err != nil || len(d.Days) != 1 || len(d.Days[0].Bars) != 1 ||
		!has(d.Days[0].Bars[0].Issues, "unfinished_minute") {
		t.Fatalf("open minute lost its quality flag: %+v, %v", d, err)
	}
	d, err = FromCSV(t.Context(), raw, "7203@1", "test", "end", received)
	if err != nil || len(d.Days) != 1 || len(d.Days[0].Events) != 1 || len(d.Days[0].Bars) != 0 ||
		!d.Days[0].Events[0].Time.Equal(received) || d.Source.SHA256 != sourceHash(raw) {
		t.Fatalf("explicit end label did not retain the boundary event: %+v, %v", d, err)
	}
}
