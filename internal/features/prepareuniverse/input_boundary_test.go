package prepareuniverse

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
)

func TestSelectionRejectsInvalidWindowAndUnboundDailyEvidence(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"reversed window", "期間/入力件数"},
		{"evaluation not in the supplied calendar", "公式営業日"},
		{"non-trading daily date", "日足の日付/コード"},
		{"turnover on no-trade row", "無約定の日足"},
		{"listing without calendar date", "銘柄一覧の日付/コード"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			daily, listings, calendar := selectionFixture()
			from, to := "2026-06-30", "2026-06-30"
			switch tc.name {
			case "reversed window":
				to = "2026-06-29"
			case "evaluation not in the supplied calendar":
				from, to = "2026-07-01", "2026-07-01"
			case "non-trading daily date":
				daily[0].Date = "2026-06-06"
			case "turnover on no-trade row":
				daily[0].HasTrades = false
			case "listing without calendar date":
				listings[0].Date = "2026-07-01"
			}
			result, err := Select(t.Context(), daily, listings, calendar, from, to)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(result.Days) != 0 || len(result.Union) != 0 {
				t.Fatalf("invalid evidence yielded a selection: %+v, %v", result, err)
			}
		})
	}
}

func TestSelectionChecksCancellationWithoutDailyRows(t *testing.T) {
	_, listings, calendar := selectionFixture()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, master := range [][]Listing{listings, nil} {
		r, err := Select(ctx, nil, master, calendar, "2026-06-30", "2026-06-30")
		if err == nil || !strings.Contains(err.Error(), "母集団計算を中断") || len(r.Days) != 0 {
			t.Fatalf("canceled selection with %d listings returned %+v, %v", len(master), r, err)
		}
	}
}

func TestMonthlyCodesRequireObservedTurnoverInThatMonth(t *testing.T) {
	daily, listings, calendar := selectionFixture()
	last := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)
	for date := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC); !date.After(last); date = date.AddDate(0, 0, 1) {
		if date.Weekday() != time.Saturday && date.Weekday() != time.Sunday {
			calendar = append(calendar, date.Format("2006-01-02"))
		}
	}
	daily = append(daily,
		marketdata.DailyBar{Date: "2026-07-01", Code: "00010", HasTrades: true, Turnover: "150"},
		marketdata.DailyBar{Date: "2026-07-01", Code: "00020"},
		marketdata.DailyBar{Date: "2026-07-02", Code: "00010", HasTrades: true, Turnover: "140"},
		marketdata.DailyBar{Date: "2026-07-02", Code: "00340", HasTrades: true, Turnover: "200"},
	)
	r, err := Select(t.Context(), daily, listings, calendar, "2026-06-30", "2026-06-30")
	if err != nil || len(r.Days) != 1 || len(r.Days[0].Picks) != 30 ||
		!slices.Equal(r.MonthlyCodes["2026-06"], r.Union) ||
		!slices.Equal(r.MonthlyCodes["2026-07"], []string{"00010"}) ||
		r.MonthlyCodes["2026-08"] == nil || len(r.MonthlyCodes["2026-08"]) != 0 {
		t.Fatalf("monthly evidence included unselected or unobserved amounts: %+v, %v", r.MonthlyCodes, err)
	}
}

func TestDailyCSVDoesNotReturnPartialBatchAfterInvalidFlagsOrPrice(t *testing.T) {
	const known = "2026-06-22,00000,100,102,99,101,0,0,100,10000,1,,\n"
	for _, tc := range []struct{ body, want string }{
		{"", "空入力"},
		{known + "2026-06-23,00000,100,102,99,101,7,0,100,10000,1,,\n", "制限値幅フラグ"},
		{known + "2026-06-23,00000,malformed,102,99,101,0,0,100,10000,1,,\n", "日次価格の形式"},
	} {
		rows, err := ReadDaily(t.Context(), strings.NewReader(dailyHeader+"\n"+tc.body), "2026-06")
		if err == nil || !strings.Contains(err.Error(), tc.want) || rows != nil {
			t.Fatalf("invalid daily CSV returned partial evidence: %v, %v", rows, err)
		}
	}
}
