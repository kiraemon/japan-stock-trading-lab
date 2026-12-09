package main

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy/r001"
)

func TestSyntheticSessionReportsBoardParseFailureBeforeRunningCases(t *testing.T) {
	for _, tc := range []struct {
		name   string
		failAt int
	}{{"first_board", 1}, {"later_board", 6}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			fault := errors.New("synthetic board conversion failed")
			parsed := 0
			factory := func(direction r001.Direction, variant r001.Variant) ([]sessionCaseInput, error) {
				return sessionFixturesWithBoardParser(direction, variant, func(raw []byte, symbol, environment string, received time.Time) (marketdata.Quote, error) {
					parsed++
					if parsed == tc.failAt {
						return marketdata.Quote{}, fault
					}
					return marketdata.KabuBoardQuote(raw, symbol, environment, received)
				})
			}
			var out bytes.Buffer
			err := sessionDemoWithFixtures(t.Context(), &out, r001.Long, r001.A, factory)
			if !errors.Is(err, fault) || parsed != tc.failAt || out.Len() != 0 {
				t.Fatalf("session progressed after invalid board: parsed=%d, output=%q, err=%v", parsed, out.String(), err)
			}
		})
	}
}
