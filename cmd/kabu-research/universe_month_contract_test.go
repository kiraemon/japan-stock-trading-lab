package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
)

func writeUniverseMonthCalendar(t *testing.T, month string) string {
	t.Helper()
	first, err := time.Parse("2006-01", month)
	if err != nil {
		t.Fatal(err)
	}
	end := first.AddDate(0, 1, 0)
	rows := []map[string]string{}
	for day := first; day.Before(end); day = day.AddDate(0, 0, 1) {
		division := "1"
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			division = "0"
		}
		rows = append(rows, map[string]string{"Date": day.Format("2006-01-02"), "HolDiv": division})
	}
	calendar, err := json.Marshal(map[string]any{"data": rows})
	if err != nil {
		t.Fatal(err)
	}
	name := "calendar-" + month + ".json"
	writeS01FixtureJSON(t, filepath.Join("inputs", name), jquantsbulk.Report{
		Version: jquantsbulk.Version, Month: month, CalendarOnly: true, Complete: true,
		Started: end, Captured: end.Add(time.Second), Requests: 1, LastStatus: 200, Calendar: calendar,
	})
	return name
}

func TestUniverseRequiresContinuousCalendarsAndExactlyOneCapturePerMonth(t *testing.T) {
	for _, tc := range []struct{ name, extraMonth, want string }{
		{"calendar gap", "2026-08", "公式カレンダーの月が連続していません"},
		{"repeated daily capture in contiguous calendars", "2026-07", "日次入力の重複月/カレンダー不足"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := universeFixture(t)
			m.CalendarFiles = append([]string{writeUniverseMonthCalendar(t, tc.extraMonth)}, m.CalendarFiles...)
			m.DailyFiles = append(m.DailyFiles, m.DailyFiles[0])
			m.MasterFiles = append(m.MasterFiles, m.MasterFiles[0])
			writeS01FixtureJSON(t, "inputs/manifest.json", m)
			assertUniverseInputRejected(t, tc.want)
		})
	}
}

func TestUniverseRejectsDailyCaptureWithoutItsCalendar(t *testing.T) {
	t.Chdir(t.TempDir())
	m := universeFixture(t)
	var zip bytes.Buffer
	file := gzip.NewWriter(&zip)
	_, err := io.WriteString(file, "Date,Code,O,H,L,C,UL,LL,Vo,Va,AdjFactor,MktCap,ExRT\n2026-07-01,00000,100,102,99,101,0,0,100,10000,1,,\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	csv := zip.Bytes()
	const csvName = "daily-2026-07.csv.gz"
	if err := os.WriteFile(filepath.Join("inputs", csvName), csv, 0600); err != nil {
		t.Fatal(err)
	}
	captured := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	const captureName = "daily-2026-07.json"
	writeS01FixtureJSON(t, filepath.Join("inputs", captureName), jquantsbulk.Report{
		Version: jquantsbulk.Version, Dataset: jquantsbulk.Daily, Month: "2026-07", Complete: true,
		Started: captured.Add(-time.Second), Captured: captured, Requests: 1, LastStatus: 200,
		Files: []jquantsbulk.File{{Key: "equities/bars/daily/202607.csv.gz", Local: csvName, Size: int64(len(csv)), SHA256: hash(csv)}},
	})
	m.DailyFiles[0] = captureName
	writeS01FixtureJSON(t, "inputs/manifest.json", m)
	assertUniverseInputRejected(t, "日次入力の重複月/カレンダー不足")
}

func TestUniverseRejectsRuleChangesEvenWhenItsHashMatches(t *testing.T) {
	for _, field := range []string{"real_orders_enabled", "strategy_adopted"} {
		t.Run(field, func(t *testing.T) {
			t.Chdir(t.TempDir())
			m := universeFixture(t)
			raw, err := os.ReadFile("inputs/rule.json")
			var rule map[string]any
			if err != nil || json.Unmarshal(raw, &rule) != nil {
				t.Fatalf("invalid fixture rule: %v", err)
			}
			rule[field] = true
			m.RuleSHA = hash(writeS01FixtureJSON(t, "inputs/rule.json", rule))
			writeS01FixtureJSON(t, "inputs/manifest.json", m)
			assertUniverseInputRejected(t, "固定したS01母集団の条件")
		})
	}
}

func assertUniverseInputRejected(t *testing.T, reason string) {
	t.Helper()
	var out bytes.Buffer
	err := run(t.Context(), []string{"select-universe", "-input", "inputs/manifest.json"}, &out)
	if err == nil || !strings.Contains(err.Error(), reason) || out.Len() != 0 {
		t.Fatalf("unexpected result: %q, %v, want %q", &out, err, reason)
	}
	if _, err := os.Stat("data/research"); !os.IsNotExist(err) {
		t.Fatalf("rejected input published an artifact: %v", err)
	}
}

func TestUniverseDailyArchiveCancellationDoesNotParseRows(t *testing.T) {
	t.Chdir(t.TempDir())
	universeFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := universeCSV(ctx, "inputs/daily.json", "daily", func(io.Reader, string, time.Time) (int, error) {
		t.Fatal("canceled archive was parsed")
		return 0, nil
	})
	if err == nil || !strings.Contains(err.Error(), "日次入力を中断") {
		t.Fatalf("cancellation was lost: %v", err)
	}
}
