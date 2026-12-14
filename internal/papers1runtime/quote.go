package papers1runtime

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/s1paper"
	"github.com/kiraemon/japan-stock-trading-lab/internal/marketdata"
	store "github.com/kiraemon/japan-stock-trading-lab/internal/paperrecordingv3"
)

var maxTurnover = new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil))

func quote(engine *s1paper.Engine, raw []byte, received, at time.Time) (*s1paper.Quote, error) {
	var push struct {
		Symbol                                    string
		Exchange                                  int
		OpeningPrice, PreviousClose, CurrentPrice json.Number
		TradingVolume, TradingValue               json.Number
		OpeningPriceTime, PreviousCloseTime       time.Time
		CurrentPriceTime, TradingVolumeTime       time.Time
		CurrentPriceStatus                        int
		CurrentPriceChangeStatus                  string
	}
	if len(raw) > 1<<20 || store.Unique(raw) != nil || json.Unmarshal(raw, &push) != nil || push.Symbol == "" || push.Exchange < 1 {
		return nil, s1paper.ErrInput
	}
	symbol := push.Symbol + "@1"
	if push.Exchange != 1 || !engine.Watches(symbol) {
		return nil, nil
	}
	book, err := marketdata.KabuBoardQuote(raw, symbol, "production", received)
	if err != nil {
		return nil, err
	}
	q := &s1paper.Quote{Symbol: symbol, Received: received, Source: push.CurrentPriceTime, VolumeTime: push.TradingVolumeTime,
		FirstAt: push.OpeningPriceTime, PreviousAt: push.PreviousCloseTime, AskAt: book.Ask.Time, BidAt: book.Bid.Time,
		PriceStatus: push.CurrentPriceStatus, ChangeStatus: push.CurrentPriceChangeStatus}
	q.First, _ = marketdata.ParsePrice(string(push.OpeningPrice))
	q.PreviousClose, _ = marketdata.ParsePrice(string(push.PreviousClose))
	if push.CurrentPrice != "" && push.CurrentPrice != "0" {
		q.Price, err = marketdata.ParsePrice(string(push.CurrentPrice))
		if err != nil {
			return nil, s1paper.ErrInput
		}
		q.TradeValid = true
	}
	if push.TradingVolume != "" && push.TradingValue != "" {
		volume, err := marketdata.ParseVolume(string(push.TradingVolume))
		if err != nil || *volume > 1_000_000_000_000 || !validTurnover(string(push.TradingValue)) {
			return nil, s1paper.ErrInput
		}
		q.CumVolume, q.CountersKnown = *volume, true
	}
	if len(book.Issues) == 0 && book.Ask.Quantity != nil && book.Bid.Quantity != nil && !received.After(at) &&
		at.Sub(received) <= 2*time.Second && at.Sub(book.Bid.Time) <= 2*time.Second && at.Sub(book.Ask.Time) <= 2*time.Second {
		q.PaperAsk = book.Ask.Price + tickSize(book.Ask.Price)
		q.PaperAskQuantity = *book.Ask.Quantity
	}
	return q, nil
}

func validTurnover(value string) bool {
	if len(value) > 64 {
		return false
	}
	if at := strings.IndexAny(value, "eE"); at >= 0 {
		exponent, err := strconv.Atoi(value[at+1:])
		if err != nil || exponent < -12 || exponent > 12 {
			return false
		}
	}
	v, ok := new(big.Rat).SetString(value)
	return ok && v.Sign() >= 0 && v.Cmp(maxTurnover) <= 0
}

func tickSize(price int64) int64 {
	// Match the fixed research convention for ordinary stocks.
	for _, band := range [][2]int64{{3000, 1}, {5000, 5}, {30000, 10}, {50000, 50}, {300000, 100}, {500000, 500}, {3000000, 1000}, {5000000, 5000}, {30000000, 10000}, {50000000, 50000}} {
		if price <= band[0]*marketdata.PriceScale {
			return band[1] * marketdata.PriceScale
		}
	}
	return 100000 * marketdata.PriceScale
}
