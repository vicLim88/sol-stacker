package ledger

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/vicLim88/sol-stacker/internal/coinbase"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestFoldDedupesAndTotals(t *testing.T) {
	sell := coinbase.Fill{TradeID: "t1", TradeTime: "2026-01-02T00:00:00Z", Side: "SELL", Price: "0.001375", Size: "1", Commission: "0.000001237", LiquidityIndicator: "MAKER"}
	buy := coinbase.Fill{TradeID: "t2", TradeTime: "2026-01-03T00:00:00Z", Side: "BUY", Price: "0.00135", Size: "1.01", Commission: "0.0000012", LiquidityIndicator: "MAKER"}
	// Replayed and out of order: must not double count.
	tot := Fold([]coinbase.Fill{buy, sell, sell})

	if tot.Duplicates != 1 || len(tot.Entries) != 2 {
		t.Fatalf("dups=%d entries=%d", tot.Duplicates, len(tot.Entries))
	}
	if tot.Entries[0].Side != "SELL" {
		t.Fatal("entries must be oldest first")
	}
	if !tot.NetBase().Equal(d("0.01")) {
		t.Fatalf("net base = %s", tot.NetBase())
	}
	wantRecv := d("0.001375").Sub(d("0.000001237"))
	if !tot.QuoteReceived.Equal(wantRecv) {
		t.Fatalf("received = %s want %s", tot.QuoteReceived, wantRecv)
	}
	if tot.TakerFills != 0 {
		t.Fatal("no taker fills expected")
	}
}

func TestFoldFlagsTakerAndNormalisesQuoteSized(t *testing.T) {
	f := coinbase.Fill{TradeID: "x", Side: "BUY", Price: "50", Size: "100", SizeInQuote: true, Commission: "0.5", LiquidityIndicator: "TAKER"}
	tot := Fold([]coinbase.Fill{f})
	if tot.TakerFills != 1 {
		t.Fatal("taker fill must be counted")
	}
	if !tot.BaseBought.Equal(d("2")) {
		t.Fatalf("base = %s", tot.BaseBought)
	}
}
