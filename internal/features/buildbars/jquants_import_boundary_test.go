package buildbars

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestCLIArchiveRejectsDuplicateCaptureAndInvalidSelectedPrices(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"duplicate capture", "取得銘柄が重複"},
		{"invalid price", "価格"},
		{"inconsistent OHLC", "OHLCが整合しません"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := jqFixture()
			results := a["results"].([]any)
			first := results[0].(map[string]any)["data"].([]any)[0].(map[string]any)
			switch tc.name {
			case "duplicate capture":
				a["results"] = append(results, results[0])
			case "invalid price":
				first["O"] = -1
			case "inconsistent OHLC":
				first["H"] = 98
			}
			raw, err := json.Marshal(a)
			if err != nil {
				t.Fatal(err)
			}
			got, err := FromJQuantsCLI(t.Context(), raw, "0000@1")
			if err == nil || !strings.Contains(err.Error(), tc.reason) || len(got.Days) != 0 {
				t.Fatalf("bad CLI data yielded normalized days: %d, %v", len(got.Days), err)
			}
		})
	}
}

func TestCLIArchiveSortsDaysAndAuctionsAndMarksUnfinishedMinute(t *testing.T) {
	a := jqFixture()
	result := a["results"].([]any)[0].(map[string]any)
	result["from"], result["to"] = "2026-06-22", "2026-06-23"
	result["started_at"], result["captured_at"] = "2026-06-23T09:00:00+09:00", "2026-06-23T09:00:30+09:00"
	rows := result["data"].([]any)
	result["data"] = append([]any{
		map[string]any{"Date": "2026-06-23", "Time": "09:00", "Code": "00000", "O": 100, "H": 102, "L": 99, "C": 101, "Vo": 10, "Va": 1000},
		map[string]any{"Date": "2026-06-22", "Time": "15:30", "Code": "00000", "O": 100, "H": 100, "L": 100, "C": 100, "Vo": 10, "Va": 1000},
	}, rows...)
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	d, err := FromJQuantsCLI(t.Context(), raw, "0000@1")
	if err != nil || len(d.Days) != 2 || d.Days[0].Date != "2026-06-22" || d.Days[1].Date != "2026-06-23" {
		t.Fatalf("normalization changed date order: %+v, %v", d.Days, err)
	}
	auctions := d.Days[0].Events
	if len(auctions) != 2 || !auctions[0].Time.Equal(marketdata.Clock("2026-06-22", 11, 30)) ||
		!auctions[1].Time.Equal(marketdata.Clock("2026-06-22", 15, 30)) || auctions[1].Row != 2 {
		t.Fatalf("auction order or original row positions lost: %+v", auctions)
	}
	if bars := d.Days[1].Bars; len(bars) != 1 || !slices.Equal(bars[0].Issues, []string{"unfinished_minute"}) || bars[0].FirstRow != 1 {
		t.Fatalf("incomplete minute was admitted as finished: %+v", bars)
	}
}

func TestTurnoverJoinRejectsDuplicateExcludedDateAcrossValidInputs(t *testing.T) {
	a, b := joinFixture("2024-11-05", "a"), joinFixture("2024-11-06", "b")
	for _, d := range []*marketdata.Dataset{&a, &b} {
		d.Source.Format = marketdata.JQuantsTurnoverFormat
		d.Days[0].Bars[0].TurnoverJPY = "1"
		d.Days[0].Events[0].TurnoverJPY = "101/100"
		d.ExcludedRows = []marketdata.SourceExclusion{{Date: "2024-11-01", Rows: 1, Reason: "session_before_supported_20241105"}}
		if err := marketdata.Validate(*d); err != nil {
			t.Fatalf("invalid fixture: %v", err)
		}
	}
	d, err := JoinJQuantsWithTurnover(t.Context(), []marketdata.Dataset{a, b})
	if err == nil || !strings.Contains(err.Error(), "除外記録") || d.Version != 0 || len(d.Days) != 0 {
		t.Fatalf("join exposed data with ambiguous exclusion evidence: %+v, %v", d, err)
	}
}

func TestBulkImportRejectsExpansionBeyondBudgetEvenForValidCSV(t *testing.T) {
	body := bulkHeader + bulkRows
	limit := int64(len(body))
	captured := marketdata.Clock("2026-06-23", 9, 0)
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{"exact limit", body, true},
		{"one extra blank line", body + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := fromJQuantsBulkCSV(t.Context(), strings.NewReader(tc.text), strings.Repeat("a", 64),
				"2026-06", captured, []string{"0000@1"}, false, limit)
			if tc.ok {
				if err != nil || len(data) != 1 {
					t.Fatalf("exact expansion budget rejected: %d records, %v", len(data), err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "展開上限") || data != nil {
				t.Fatalf("over-budget expansion returned data: %d records, %v", len(data), err)
			}
		})
	}
}

func TestHistoryImportRejectsArchiveBeforeConvertingUnverifiedRows(t *testing.T) {
	for _, raw := range []string{
		`{"schema_version":1,"complete":false}`,
		`{"schema_version":1,"complete":true,"started_at":"2026-06-22T09:00:00+09:00","history_received_at":"2026-06-22T09:00:01+09:00","finished_at":"2026-06-22T09:00:02+09:00","time_and_sales":{"TradingPriceCount":1,"TradingPrice":[]}}`,
	} {
		d, err := FromHistory(t.Context(), []byte(raw))
		if err == nil || !strings.Contains(err.Error(), "完了した履歴アーカイブ") || len(d.Days) != 0 {
			t.Fatalf("incomplete archive yielded data: %+v, %v", d, err)
		}
	}
}
