// Package invariant holds the pure arithmetic behind the bot's one hard rule:
// a swing cycle must end with MORE SOL than it started with, after the maker
// fee on both legs. Everything here is deterministic and free of I/O, so the
// planner and the pre-submit safety check can share (and test) the same maths.
package invariant

import "github.com/shopspring/decimal"

var one = decimal.NewFromInt(1)

// RoundDown rounds x down to a whole multiple of inc.
func RoundDown(x, inc decimal.Decimal) decimal.Decimal {
	if !inc.IsPositive() {
		return x
	}
	return x.Div(inc).Floor().Mul(inc)
}

// RoundUp rounds x up to a whole multiple of inc.
func RoundUp(x, inc decimal.Decimal) decimal.Decimal {
	if !inc.IsPositive() {
		return x
	}
	return x.Div(inc).Ceil().Mul(inc)
}

// SellProceeds is the quote currency received for selling size at price, net
// of a maker fee charged in the quote currency.
func SellProceeds(size, price, fee decimal.Decimal) decimal.Decimal {
	return size.Mul(price).Mul(one.Sub(fee))
}

// BuySize is the base size bought when spending quote at price, reserving the
// fee on top of the notional, rounded down to baseInc.
func BuySize(quote, price, fee, baseInc decimal.Decimal) decimal.Decimal {
	if !price.IsPositive() {
		return decimal.Zero
	}
	return RoundDown(quote.Div(price.Mul(one.Add(fee))), baseInc)
}

// NetGain is the fractional change in base coin over a cycle.
func NetGain(solSold, solBought decimal.Decimal) decimal.Decimal {
	if !solSold.IsPositive() {
		return decimal.Zero
	}
	return solBought.Div(solSold).Sub(one)
}

// MaxBuybackPrice returns the highest buy price (a multiple of priceInc) at
// which spending quoteReceived still buys back at least solSold*(1+minGain)
// of base, after the buy-side fee and after rounding the size down to baseInc.
//
// The guarantee is exact, not approximate. The required size is first rounded
// UP to baseInc, so any price at or below the returned one buys at least that
// many base units even after the size is floored. The result is zero when no
// positive price satisfies the rule (the caller must then place no order).
func MaxBuybackPrice(quoteReceived, solSold, fee, minGain, priceInc, baseInc decimal.Decimal) decimal.Decimal {
	if !quoteReceived.IsPositive() || !solSold.IsPositive() {
		return decimal.Zero
	}
	required := RoundUp(solSold.Mul(one.Add(minGain)), baseInc)
	p := RoundDown(quoteReceived.Div(required.Mul(one.Add(fee))), priceInc)
	if !p.IsPositive() {
		return decimal.Zero
	}
	return p
}

// BuybackOK re-derives the guarantee from scratch for a concrete order. It is
// the independent second check run just before an order would be submitted.
func BuybackOK(quoteReceived, solSold, price, fee, minGain, baseInc decimal.Decimal) bool {
	size := BuySize(quoteReceived, price, fee, baseInc)
	if !size.IsPositive() {
		return false
	}
	return NetGain(solSold, size).GreaterThanOrEqual(minGain)
}
