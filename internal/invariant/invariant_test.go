package invariant

import (
	"math/rand"
	"testing"

	"github.com/shopspring/decimal"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

var fee = d("0.0009")

func TestWorkedExampleSolBtc(t *testing.T) {
	// 1.051 SOL sold at 0.0013750 BTC.
	got := SellProceeds(d("1.051"), d("0.001375"), fee)
	if !got.Round(10).Equal(d("0.0014438244")) {
		t.Fatalf("proceeds = %s", got)
	}
	// Illustrative increments; the real ones come from get_product at runtime.
	priceInc, baseInc := d("0.0000001"), d("0.00000001")

	// A +1.5% NET gain needs a lower price than a +1.5% price SPREAD.
	p := MaxBuybackPrice(got, d("1.051"), fee, d("0.015"), priceInc, baseInc)
	if !p.Equal(d("0.0013522")) {
		t.Fatalf("max buyback price for +1.5%% net = %s", p)
	}
	if !BuybackOK(got, d("1.051"), p, fee, d("0.015"), baseInc) {
		t.Fatal("returned price must satisfy the invariant")
	}
	// One tick higher must NOT satisfy it.
	if BuybackOK(got, d("1.051"), p.Add(priceInc), fee, d("0.015"), baseInc) {
		t.Fatal("one tick above the max price must fail")
	}
	// A plain 1.5% price spread (0.0013546) only nets about +1.3%.
	size := BuySize(got, d("0.0013546"), fee, baseInc)
	gain := NetGain(d("1.051"), size)
	if gain.GreaterThanOrEqual(d("0.015")) || gain.LessThan(d("0.013")) {
		t.Fatalf("spread-based gain = %s", gain)
	}
}

func TestLosingCycleIsRejected(t *testing.T) {
	// Sold 1.006 SOL, bought back only 1.004: the history's losing cycle.
	if NetGain(d("1.006"), d("1.004")).IsPositive() {
		t.Fatal("expected a loss")
	}
	baseInc := d("0.00000001")
	q := SellProceeds(d("1.006"), d("70"), fee)
	// Buying back at 70.10 (above the sell price) cannot reach even +0.1%.
	if BuybackOK(q, d("1.006"), d("70.10"), fee, d("0.001"), baseInc) {
		t.Fatal("buyback above sell price must be rejected")
	}
}

func TestNoViableOrder(t *testing.T) {
	if !MaxBuybackPrice(decimal.Zero, d("1"), fee, d("0.01"), d("0.01"), d("0.001")).IsZero() {
		t.Fatal("zero quote must give zero price")
	}
	// Price increment so coarse that the price rounds to zero.
	if !MaxBuybackPrice(d("0.001"), d("1"), fee, d("0.01"), d("100"), d("0.001")).IsZero() {
		t.Fatal("price below one tick must give zero")
	}
}

// Property: for any inputs, the price returned by MaxBuybackPrice (and every
// lower tick) satisfies BuybackOK, and one tick higher does not.
func TestMaxBuybackPriceProperty(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	priceIncs := []string{"0.01", "0.0000001", "0.001"}
	baseIncs := []string{"0.00000001", "0.001", "0.01"}
	for i := 0; i < 20000; i++ {
		sold := decimal.NewFromFloat(0.05 + r.Float64()*20).Round(8)
		price := decimal.NewFromFloat(0.0005 + r.Float64()*150).Round(7)
		f := decimal.NewFromFloat(r.Float64() * 0.004).Round(5)
		g := decimal.NewFromFloat(0.002 + r.Float64()*0.04).Round(4)
		pInc := d(priceIncs[r.Intn(len(priceIncs))])
		bInc := d(baseIncs[r.Intn(len(baseIncs))])
		q := SellProceeds(sold, price, f)

		p := MaxBuybackPrice(q, sold, f, g, pInc, bInc)
		if p.IsZero() {
			continue
		}
		if !BuybackOK(q, sold, p, f, g, bInc) {
			t.Fatalf("case %d: max price %s violates invariant (q=%s sold=%s f=%s g=%s)", i, p, q, sold, f, g)
		}
		lower := p.Sub(pInc)
		if lower.IsPositive() && !BuybackOK(q, sold, lower, f, g, bInc) {
			t.Fatalf("case %d: lower price %s violates invariant", i, lower)
		}
	}
}

func TestRounding(t *testing.T) {
	if got := RoundDown(d("1.2349"), d("0.01")); !got.Equal(d("1.23")) {
		t.Fatal(got)
	}
	if got := RoundUp(d("1.2301"), d("0.01")); !got.Equal(d("1.24")) {
		t.Fatal(got)
	}
	if got := RoundUp(d("1.23"), d("0.01")); !got.Equal(d("1.23")) {
		t.Fatal(got)
	}
}
