package papertrade

import (
	"slices"
	"testing"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	"github.com/kiraemon/japan-stock-trading-lab/internal/strategy"
)

func TestValidatedQuoteAtMaximumPriceFillsOnlyRemainingQuantity(t *testing.T) {
	at := marketdata.Clock("2026-06-22", 9, 10)
	ledger, err := New(strategy.Long)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []Event{
		{ID: "intent", At: at, Kind: "open_intent", OrderID: "entry", Quantity: maxSyntheticQuantity},
		{ID: "accepted", At: at, Kind: "accepted", OrderID: "entry"},
	} {
		if out := ledger.Apply(event); !out.Accepted {
			t.Fatalf("maximum valid order setup failed: %+v", out)
		}
	}
	first := quoteFixture(at.Add(time.Second), maxSyntheticQuantity-1)
	first.Bid.Price, first.Ask.Price = marketdata.MaxPrice-3, marketdata.MaxPrice-2
	if fill := NewQuoteExecution(ledger).TryFill("entry", first.ReceivedAt, first); !fill.Filled || fill.Cumulative != maxSyntheticQuantity-1 {
		t.Fatalf("first fill at high price failed: %+v", fill)
	}

	ledger = restored(t, ledger)
	execution := NewQuoteExecution(ledger)
	last := quoteFixture(at.Add(2*time.Second), 2)
	last.Bid.Price, last.Ask.Price = marketdata.MaxPrice-1, marketdata.MaxPrice
	fill := execution.TryFill("entry", last.ReceivedAt, last)
	state := ledger.Snapshot()
	if !fill.Filled || fill.Delta != 1 || fill.Cumulative != maxSyntheticQuantity || !fill.AverageRounded ||
		fill.Price != marketdata.MaxPrice || state.OpenQuantity != maxSyntheticQuantity ||
		len(state.Orders) != 1 || state.Orders[0].State != "filled" || state.Orders[0].AveragePrice != marketdata.MaxPrice-1 {
		t.Fatalf("maximum fill exceeded a limit or rounded incorrectly: fill=%+v, orders=%+v", fill, state.Orders)
	}
	newQuote := quoteFixture(at.Add(3*time.Second), 1)
	if out := execution.TryFill("entry", newQuote.ReceivedAt, newQuote); out.Filled || out.Reason != "order_not_working" ||
		!slices.Equal(state.Records, ledger.Snapshot().Records) {
		t.Fatalf("a completed order consumed a new quote: %+v", out)
	}
}
