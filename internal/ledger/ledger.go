// Package ledger folds exchange fills into per-product totals. Fills are
// deduplicated by trade ID, so replaying the same fill (REST page overlap,
// WebSocket replay, a restart) can never be counted twice.
package ledger

import (
	"sort"

	"github.com/shopspring/decimal"
	"github.com/vicLim88/sol-stacker/internal/coinbase"
)

type Entry struct {
	TradeID   string
	Time      string
	Side      string // BUY or SELL
	Price     decimal.Decimal
	Base      decimal.Decimal // base size
	Notional  decimal.Decimal // Base * Price
	Fee       decimal.Decimal // commission, charged in the quote currency
	FeeRate   decimal.Decimal // Fee / Notional
	Liquidity string          // MAKER / TAKER / UNKNOWN
}

type Totals struct {
	Entries       []Entry // oldest first
	BaseBought    decimal.Decimal
	BaseSold      decimal.Decimal
	QuoteSpent    decimal.Decimal // gross incl. fees, on buys
	QuoteReceived decimal.Decimal // net of fees, on sells
	Fees          decimal.Decimal
	TakerFills    int
	Duplicates    int
}

// NetBase is the change in base coin: positive means coin was accumulated.
func (t Totals) NetBase() decimal.Decimal { return t.BaseBought.Sub(t.BaseSold) }

// NetQuote is the change in quote currency.
func (t Totals) NetQuote() decimal.Decimal { return t.QuoteReceived.Sub(t.QuoteSpent) }

func dec(s string) decimal.Decimal {
	if s == "" {
		return decimal.Zero
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

// Fold reduces fills to totals. Fills in the order Coinbase returns them are
// fine: the result is sorted oldest first by trade time.
func Fold(fills []coinbase.Fill) Totals {
	var t Totals
	seen := map[string]bool{}
	for _, f := range fills {
		id := f.TradeID
		if id == "" {
			id = f.EntryID
		}
		if seen[id] {
			t.Duplicates++
			continue
		}
		seen[id] = true

		price, size := dec(f.Price), dec(f.Size)
		if f.SizeInQuote && price.IsPositive() {
			size = size.Div(price) // normalise to base units
		}
		notional := size.Mul(price)
		fee := dec(f.Commission)
		rate := decimal.Zero
		if notional.IsPositive() {
			rate = fee.Div(notional)
		}
		e := Entry{
			TradeID: id, Time: f.TradeTime, Side: f.Side,
			Price: price, Base: size, Notional: notional, Fee: fee, FeeRate: rate,
			Liquidity: f.LiquidityIndicator,
		}
		t.Entries = append(t.Entries, e)
		t.Fees = t.Fees.Add(fee)
		if f.LiquidityIndicator == "TAKER" {
			t.TakerFills++
		}
		switch f.Side {
		case "BUY":
			t.BaseBought = t.BaseBought.Add(size)
			t.QuoteSpent = t.QuoteSpent.Add(notional).Add(fee)
		case "SELL":
			t.BaseSold = t.BaseSold.Add(size)
			t.QuoteReceived = t.QuoteReceived.Add(notional).Sub(fee)
		}
	}
	sort.SliceStable(t.Entries, func(i, j int) bool { return t.Entries[i].Time < t.Entries[j].Time })
	return t
}
