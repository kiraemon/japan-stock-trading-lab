package papers1runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/s1paper"
	store "github.com/kiraemon/japan-stock-trading-lab/internal/paperrecordingv3"
)

const symbol = "TEST@1"
const scale = 10000

var sessions = []string{"2027-01-07", "2027-01-08", "2027-01-12", "2027-01-13", "2027-01-14", "2027-01-15",
	"2027-01-18", "2027-01-19", "2027-01-20", "2027-01-21"}

func planAt(i int) s1paper.Plan {
	return s1paper.Plan{Version: s1paper.Version, Session: sessions[i], Prior: sessions[i-1], ExitOn: sessions[i+4],
		HoldingSessions: sessions[i : i+5], PriorClose: map[string]int64{symbol: 1000 * scale}, EvidenceSHA: strings.Repeat("1", 64),
		SealedAt: s1paper.Day(sessions[i]).Add(8 * time.Hour)}
}

func at(p s1paper.Plan, hour, minute, second int) time.Time {
	return s1paper.Day(p.Session).Add(time.Duration(hour*3600+minute*60+second) * time.Second)
}

func push(p s1paper.Plan, marketAt time.Time, volume int, change string) map[string]any {
	return map[string]any{
		"Symbol": "TEST", "Exchange": 1, "CurrentPrice": 1000, "CurrentPriceTime": marketAt,
		"OpeningPrice": 1000, "OpeningPriceTime": at(p, 9, 0, 15),
		"PreviousClose": 1000, "PreviousCloseTime": s1paper.Day(p.Prior).Add(15*time.Hour + 30*time.Minute),
		"TradingVolume": volume, "TradingVolumeTime": marketAt, "TradingValue": volume * 1000,
		"CurrentPriceStatus": 1, "CurrentPriceChangeStatus": change,
		"Buy1":  map[string]any{"Price": 999, "Qty": 1000, "Sign": "0101", "Time": marketAt},
		"Sell1": map[string]any{"Price": 1000, "Qty": 1000, "Sign": "0101", "Time": marketAt},
	}
}

func encode(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func record(t *testing.T, r *Runtime, at time.Time, message map[string]any) {
	t.Helper()
	f := s1paper.Frame{At: at, Kind: "tick"}
	var raw []byte
	if message != nil {
		f.Kind, f.Received = "quote", at
		raw = encode(t, message)
	}
	if err := r.Record(f, raw, func() time.Time { return at }); err != nil {
		t.Fatal(err)
	}
}

func TestJournalReplaysFiveSessionsFromSyntheticPush(t *testing.T) {
	root := t.TempDir()
	var last Recovered
	for i := 1; i <= 5; i++ {
		p := planAt(i)
		c := Config{Plan: p, Initial: i == 1}
		if c.Initial {
			c.Plan.Candidates = []string{symbol}
		} else {
			c.Prior, c.PriorSeal = &last.Report.Book, last.Seal
		}
		dir := filepath.Join(root, p.Session)
		r, err := Start(dir, c, store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		record(t, r, at(p, 8, 50, 0), nil)
		opening := at(p, 9, 0, 15)
		record(t, r, opening, push(p, opening, 1000, ""))
		if i == 1 {
			buy := at(p, 9, 1, 0)
			record(t, r, buy, push(p, buy, 2000, ""))
		}
		if i == 5 {
			before, close := at(p, 15, 25, 0), at(p, 15, 30, 0)
			record(t, r, before, push(p, before, 10_000, ""))
			record(t, r, close, push(p, close, 10_500, "0061"))
		}
		want, err := r.Stop("session_finished", true)
		if err != nil {
			t.Fatal(err)
		}
		last, err = Recover(dir)
		if err != nil || !bytes.Equal(encode(t, want), encode(t, last.Report)) || last.Report.RealOrders || len(last.Seal) != 64 {
			t.Fatalf("day %d: recovered %+v, error %v", i, last, err)
		}
		if i < 5 && last.Report.Book.Positions[symbol].Quantity != 500 {
			t.Fatal(last.Report)
		}
	}
	if last.Report.Book.Cash != s1paper.InitialCash-500*scale || last.Report.ExitFills != 1 || len(last.Report.Book.Positions) != 0 {
		t.Fatal(last.Report)
	}
}

func TestNormalizePushRejectsMalformedValuesAndDoesNotFillStaleBook(t *testing.T) {
	p := planAt(1)
	p.Candidates = []string{symbol}
	e, err := s1paper.New(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := at(p, 9, 1, 0)
	for _, tc := range []struct {
		key    string
		value  any
		ignore bool
	}{
		{"Exchange", 2, true}, {"Symbol", "SKIP", true}, {"Symbol", "", false},
		{"CurrentPrice", -1, false}, {"TradingVolume", 1_000_000_000_001, false},
		{"TradingValue", json.Number("1e10000000"), false}, {"TradingValue", json.Number("1e-10000000"), false},
		{"TradingValue", json.Number(strings.Repeat("9", 65)), false}, {"TradingValue", json.Number("1e+12"), true},
	} {
		msg := push(p, now, 1000, "")
		msg[tc.key] = tc.value
		q, err := quote(e, encode(t, msg), now, now)
		if tc.ignore != (err == nil) || (q != nil && tc.key != "TradingValue") {
			t.Fatalf("%s=%v: quote %+v error %v", tc.key, tc.value, q, err)
		}
	}
	x := push(p, now.Add(-3*time.Second), 1000, "")
	q, err := quote(e, encode(t, x), now, now)
	if err != nil || q == nil || !q.TradeValid || q.PaperAsk != 0 {
		t.Fatalf("stale book: quote %+v error %v", q, err)
	}
	if _, err := quote(e, encode(t, x), time.Time{}, now); err == nil {
		t.Fatal("accepted missing receipt clock")
	}
	if tickSize(80_000_000*scale) != 100_000*scale {
		t.Fatal("unexpected largest tick")
	}
}

func TestRuntimeRejectsBadConfigAndBrokenJournal(t *testing.T) {
	p := planAt(1)
	c := Config{Plan: p, Initial: true}
	dir := filepath.Join(t.TempDir(), "session")
	if _, err := Start(dir, Config{Plan: p}, store.Options{}); !errors.Is(err, s1paper.ErrInput) {
		t.Fatalf("accepted missing opening balance: %v", err)
	}
	r, err := Start(dir, Config{Plan: p, Initial: true, Probe: true}, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Start(dir, c, store.Options{}); err == nil {
		t.Fatal("opened the same journal twice")
	}
	if _, err := Recover(dir); !errors.Is(err, ErrRecovery) {
		t.Fatalf("recovered without a terminal: %v", err)
	}
	if _, err := r.Stop("operator_stop", false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "session.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(dir); !errors.Is(err, ErrRecovery) {
		t.Fatalf("recovered without a header: %v", err)
	}
	for _, raw := range []string{`{"a":1,"a":2}`, `{"unknown":1}`, `{} {}`} {
		if Decode([]byte(raw), new(Config)) == nil {
			t.Fatalf("accepted configuration %s", raw)
		}
	}
}

func TestJournalRecordRejectsInvalidOrDelayedFrames(t *testing.T) {
	p := planAt(1)
	p.Candidates = []string{symbol}
	dir := filepath.Join(t.TempDir(), "session")
	r, err := Start(dir, Config{Plan: p, Initial: true}, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := at(p, 9, 0, 15)
	clock := func() time.Time { return now }
	if err := r.Record(s1paper.Frame{At: now, Kind: "tick"}, []byte("{}"), clock); !errors.Is(err, s1paper.ErrInput) {
		t.Fatalf("accepted raw tick: %v", err)
	}
	frame := s1paper.Frame{At: now, Received: now, Kind: "quote"}
	if err := r.Record(frame, []byte(`{"Exchange":`), clock); !errors.Is(err, s1paper.ErrInput) {
		t.Fatalf("accepted invalid JSON: %v", err)
	}
	invalidZone := time.FixedZone("invalid", 26*3600)
	if err := r.Record(s1paper.Frame{At: now.In(invalidZone), Kind: "tick"}, nil, clock); err == nil {
		t.Fatal("accepted an unencodable tick")
	}
	input := encode(t, push(p, now, 1000, ""))
	if err := r.Record(frame, input, func() time.Time { return now.Add(2 * time.Second) }); !errors.Is(err, ErrRecovery) {
		t.Fatalf("applied an event after storage delay: %v", err)
	}
	if report, err := r.Stop("operator_stop", false); err != nil || report.Applied != 0 {
		t.Fatalf("stop: %+v error %v", report, err)
	}
	if err := r.Record(frame, input, clock); err == nil {
		t.Fatal("appended to a stopped journal")
	}
	if _, err := Recover(dir); !errors.Is(err, ErrRecovery) {
		t.Fatalf("recovered with a durable but unapplied frame: %v", err)
	}
	p.SealedAt = p.SealedAt.In(invalidZone)
	if _, err := Start(filepath.Join(t.TempDir(), "invalid"), Config{Plan: p, Initial: true}, store.Options{}); err == nil {
		t.Fatal("accepted an unencodable configuration")
	}
	r.engine.Fills = []s1paper.Fill{{At: now.In(invalidZone)}}
	if _, err := r.Stop("operator_stop", false); err == nil {
		t.Fatal("accepted an unencodable report")
	}
}

func TestRecoverAcceptsOnlyConsistentEventAndTerminal(t *testing.T) {
	p := planAt(1)
	p.Candidates = []string{symbol}
	c := Config{Plan: p, Initial: true}
	at := at(p, 9, 0, 15)
	tick := s1paper.Frame{At: at, Kind: "tick"}
	quoteFrame := s1paper.Frame{At: at, Received: at, Kind: "quote"}
	e, err := c.engine()
	if err != nil || e.Apply(1, tick, nil) != nil {
		t.Fatalf("failed to set up valid snapshot: %v", err)
	}
	count := 0
	summary := store.Summary{AppliedSequence: 1, Unresolved: &count}
	snapshot := encode(t, e.Finish())
	for _, tc := range []struct {
		name, kind, reason string
		config             Config
		events             [][]byte
		raw, snapshot      []byte
		wantOK             bool
	}{
		{"unknown config", "tick", "session_finished", Config{Plan: p}, [][]byte{encode(t, tick)}, nil, snapshot, false},
		{"wrong frame kind", "quote", "session_finished", c, [][]byte{encode(t, tick)}, nil, snapshot, false},
		{"unrecognized frame", "tick", "session_finished", c, [][]byte{[]byte(`{"other":0}`)}, nil, snapshot, false},
		{"tape cannot normalize", "quote", "session_finished", c, [][]byte{encode(t, quoteFrame)}, []byte(`{}`), snapshot, false},
		{"unexpected raw on tick", "tick", "session_finished", c, [][]byte{encode(t, tick)}, []byte(`{}`), snapshot, false},
		{"mismatched snapshot", "tick", "session_finished", c, [][]byte{encode(t, tick)}, nil, []byte(`{}`), false},
		{"unknown stop reason", "tick", "invalid", c, [][]byte{encode(t, tick)}, nil, snapshot, false},
		{"setup failed before data", "tick", "owner_unavailable", c, [][]byte{encode(t, tick)}, nil, snapshot, true},
		{"setup failed after frames", "tick", "owner_unavailable", c, [][]byte{encode(t, tick), encode(t, tick)}, nil, snapshot, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "session")
			w, err := store.New(dir, p.Session, s1paper.Version, encode(t, tc.config), store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for i, event := range tc.events {
				if err := w.Append(uint64(i+1), tc.kind, event, tc.raw); err != nil {
					t.Fatal(err)
				}
			}
			terminalSummary := summary
			terminalSummary.AppliedSequence = uint64(len(tc.events))
			if _, err := w.Stop(tc.reason, terminalSummary, tc.snapshot, true); err != nil {
				t.Fatal(err)
			}
			if r, err := Recover(dir); (err == nil) != tc.wantOK {
				t.Fatalf("reason=%s recovered=%+v err=%v", tc.reason, r, err)
			}
		})
	}
}
