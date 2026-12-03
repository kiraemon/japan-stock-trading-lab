package marketdata

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDatasetRejectsBadProvenanceAndUnorderedMinutes(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(*Dataset)
	}{
		{"wrong_price_unit", "版・銘柄", func(d *Dataset) { d.PriceScale = 1 }},
		{"wrong_market", "版・銘柄", func(d *Dataset) { d.Symbol = "0000@9" }},
		{"invalid_source_hash", "出典・ハッシュ", func(d *Dataset) { d.Source.SHA256 = "unknown" }},
		{"missing_received_time", "出典・ハッシュ", func(d *Dataset) { d.Source.ReceivedAt = time.Time{} }},
		{"unordered_days", "日付・順序", func(d *Dataset) { d.Days = append(d.Days, d.Days[0]) }},
		{"noncanonical_date", "日付・順序", func(d *Dataset) { d.Days[0].Date = "2026-6-30" }},
		{"repeated_minute", "時刻・順序", func(d *Dataset) { d.Days[0].Bars[1].Start = d.Days[0].Bars[0].Start }},
		{"mid_minute_timestamp", "時刻・順序", func(d *Dataset) { d.Days[0].Bars[0].Start = d.Days[0].Bars[0].Start.Add(time.Second) }},
		{"wrong_session", "時刻・順序", func(d *Dataset) { d.Days[0].Bars[0].Start = Clock(d.Days[0].Date, 8, 59) }},
		{"bad_ohlc_range", "時刻・順序", func(d *Dataset) { d.Days[0].Bars[0].Low = d.Days[0].Bars[0].High + 1 }},
		{"negative_volume", "時刻・順序", func(d *Dataset) { *d.Days[0].Bars[0].Volume = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _ := windowFixture()
			tc.change(&data)
			if err := Validate(data); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("invalid dataset returned %v, want %q", err, tc.reason)
			}
		})
	}
}

func TestJQuantsFixedWindowKeepsMissingReferencesUnevaluable(t *testing.T) {
	data, daily := windowFixture()
	if r, err := CheckJQuantsWindow(t.Context(), data, "2026-06-28", daily); err == nil || r.Eligible {
		t.Fatalf("non-trading date produced an eligible window: %+v, %v", r, err)
	}
	if r, err := CheckJQuantsWindow(t.Context(), data, "2026-06-29", daily); err != nil || r.Eligible || r.Observed != 0 ||
		!slices.Contains(r.Reasons, "target_minute_day_missing") {
		t.Fatalf("missing minute day was not preserved: %+v, %v", r, err)
	}
	daily.Code = "99990"
	if r, err := CheckJQuantsWindow(t.Context(), data, daily.Date, daily); err != nil || r.Eligible || r.DailyMatch || r.Observed != 111 ||
		!slices.Contains(r.Reasons, "daily_reference_unavailable_or_invalid") {
		t.Fatalf("unrelated daily reference was used: %+v, %v", r, err)
	}
	data, daily = turnoverWindowFixture()
	daily.Turnover = ""
	if r, err := CheckJQuantsTurnoverWindow(t.Context(), data, daily.Date, daily); err != nil || r.Eligible || !r.DailyMatch ||
		r.TurnoverMatch == nil || *r.TurnoverMatch || !slices.Contains(r.Reasons, "same_provider_daily_turnover_mismatch") {
		t.Fatalf("missing daily turnover was treated as confirmed: %+v, %v", r, err)
	}
}

func TestBoardQuoteRejectsInvalidInputsWithoutReturningIdentityEvidence(t *testing.T) {
	at := Clock("2026-10-16", 9, 16).Add(3500 * time.Millisecond)
	for _, tc := range []struct {
		body, symbol, environment string
		received                  time.Time
	}{
		{boardFixture, "0000@9", "test", at},
		{boardFixture, "0000@1", "invalid", at},
		{boardFixture, "0000@1", "test", time.Time{}},
		{`{"Symbol":`, "0000@1", "test", at},
	} {
		if quote, err := KabuBoardQuote([]byte(tc.body), tc.symbol, tc.environment, tc.received); err == nil ||
			quote.SourceSHA256 != "" || quote.Bid.Price != 0 || quote.Ask.Price != 0 || quote.Bid.Quantity != nil || quote.Ask.Quantity != nil {
			t.Fatalf("invalid quote returned evidence: %+v, %v", quote, err)
		}
	}
}
