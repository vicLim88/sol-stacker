// Command inspect is the read-only first step: it connects to Coinbase with a
// VIEW-ONLY API key, prints what the bot would see, and rebuilds each bucket's
// history from your fills. It never places, amends or cancels anything. It
// exists to confirm the assumptions in docs/DESIGN.md (marked [verify]) with
// real data before any order-placing code is written.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/vicLim88/sol-stacker/internal/coinbase"
	"github.com/vicLim88/sol-stacker/internal/ledger"
)

func dec(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

func main() {
	products := flag.String("products", "SOL-BTC,SOL-USDC", "comma-separated product IDs")
	reserve := flag.String("reserve", "1.113", "SOL reserved for staking (never traded)")
	assumedFee := flag.String("fee", "0.0009", "maker fee rate the design assumes")
	maxPages := flag.Int("max-fill-pages", 20, "max pages of 100 fills per product")
	showFills := flag.Int("show-fills", 12, "most recent fills to print per product")
	baseURL := flag.String("base-url", coinbase.DefaultBaseURL, "API base URL")
	flag.Parse()

	creds, err := coinbase.ParseCredentials(os.Getenv("COINBASE_API_KEY_NAME"), os.Getenv("COINBASE_API_PRIVATE_KEY"))
	if err != nil {
		fatal("%v\nSet COINBASE_API_KEY_NAME and COINBASE_API_PRIVATE_KEY (a VIEW-ONLY key). See .env.example.", err)
	}
	cl, err := coinbase.NewClient(*baseURL, creds)
	if err != nil {
		fatal("%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	ids := strings.Split(*products, ",")
	assumed := dec(*assumedFee)

	section("Fee tier  [verify: maker rate matches the design]")
	ft, err := cl.FeeTier(ctx)
	check("transaction_summary", err)
	fmt.Printf("tier=%q maker=%s taker=%s (design assumes maker %s)\n", ft.PricingTier, ft.MakerFeeRate, ft.TakerFeeRate, assumed)
	if dec(ft.MakerFeeRate).GreaterThan(assumed) {
		fmt.Println("WARNING: live maker fee is HIGHER than the design assumes. The bot would halt.")
	}

	section("Portfolios  [verify: portfolios exist for this account, for bucket isolation]")
	pf, err := cl.Portfolios(ctx)
	if err != nil {
		fmt.Printf("could not list portfolios: %v\n", err)
	}
	for _, p := range pf {
		fmt.Printf("- %s  (%s)  uuid=%s\n", p.Name, p.Type, p.UUID)
	}

	section("Balances")
	accts, err := cl.Accounts(ctx)
	check("accounts", err)
	solAvail, solHold := decimal.Zero, decimal.Zero
	for _, a := range accts {
		av, hd := dec(a.Available.Value), dec(a.Hold.Value)
		if av.IsZero() && hd.IsZero() {
			continue
		}
		fmt.Printf("%-6s available=%-16s hold=%s\n", a.Currency, av, hd)
		if a.Currency == "SOL" {
			solAvail, solHold = solAvail.Add(av), solHold.Add(hd)
		}
	}

	solInSells := decimal.Zero
	for _, id := range ids {
		id = strings.TrimSpace(id)
		section("Product " + id)

		p, err := cl.Product(ctx, id)
		check("product "+id, err)
		fmt.Printf("price=%s  price_increment=%s  base_increment=%s  quote_increment=%s\n", p.Price, p.PriceIncrement, p.BaseIncrement, p.QuoteIncrement)
		fmt.Printf("base_min_size=%s  quote_min_size=%s  status=%s\n", p.BaseMinSize, p.QuoteMinSize, p.Status)
		fmt.Printf("trading_disabled=%v cancel_only=%v limit_only=%v post_only=%v\n", p.TradingDisabled, p.CancelOnly, p.LimitOnly, p.PostOnly)

		orders, err := cl.OpenOrders(ctx, id)
		check("open orders "+id, err)
		fmt.Printf("\nOpen orders: %d\n", len(orders))
		for _, o := range orders {
			g := o.Config.LimitLimitGTC
			if g == nil {
				fmt.Printf("- %s %s  (not a limit GTC order)  id=%s\n", o.Side, o.Status, o.OrderID)
				continue
			}
			remaining := dec(g.BaseSize).Sub(dec(o.FilledSize))
			flag := ""
			if !g.PostOnly {
				flag = "  <-- NOT post-only!"
			}
			if o.Side == "SELL" {
				solInSells = solInSells.Add(remaining)
			}
			fmt.Printf("- %s %s @ %s  size=%s filled=%s post_only=%v%s\n  order_id=%s client_order_id=%s\n",
				o.Side, o.Status, g.LimitPrice, g.BaseSize, o.FilledSize, g.PostOnly, flag, o.OrderID, o.ClientOrderID)
		}

		fills, err := cl.Fills(ctx, id, *maxPages)
		check("fills "+id, err)
		t := ledger.Fold(fills)
		fmt.Printf("\nFills: %d (duplicates dropped: %d, taker fills: %d)\n", len(t.Entries), t.Duplicates, t.TakerFills)
		if len(t.Entries) > 0 {
			minR, maxR := t.Entries[0].FeeRate, t.Entries[0].FeeRate
			for _, e := range t.Entries {
				if e.FeeRate.LessThan(minR) {
					minR = e.FeeRate
				}
				if e.FeeRate.GreaterThan(maxR) {
					maxR = e.FeeRate
				}
			}
			fmt.Printf("Effective fee rate per fill (commission / notional): min=%s max=%s\n", minR.Round(6), maxR.Round(6))
			fmt.Printf("  [verify] the rate above assumes commission is paid in the QUOTE currency (%s); the design assumes maker rate %s\n", p.QuoteCurrencyID, assumed)
			fmt.Printf("Base bought=%s sold=%s  NET BASE=%s\n", t.BaseBought, t.BaseSold, t.NetBase())
			fmt.Printf("Quote spent=%s received=%s  net quote=%s  total fees=%s\n", t.QuoteSpent, t.QuoteReceived, t.NetQuote(), t.Fees)
			n := *showFills
			if n > len(t.Entries) {
				n = len(t.Entries)
			}
			fmt.Printf("\nMost recent %d fills (oldest first):\n", n)
			for _, e := range t.Entries[len(t.Entries)-n:] {
				fmt.Printf("  %s  %-4s size=%-12s price=%-12s fee=%-14s %s\n", e.Time, e.Side, e.Base, e.Price, e.Fee, e.Liquidity)
			}
		}
	}

	section("Reserve check  [the bot must never touch the staking reserve]")
	res := dec(*reserve)
	total := solAvail.Add(solHold)
	free := total.Sub(solInSells)
	fmt.Printf("SOL total=%s  (in open sell orders=%s, other=%s)\n", total, solInSells, free)
	fmt.Printf("Reserve=%s  -> unattributed SOL after reserve = %s\n", res, free.Sub(res))
	fmt.Println("(Positive = manual deposits the bot will ignore. Negative = something doesn't add up; the bot would halt.)")
}

func section(s string) { fmt.Printf("\n=== %s ===\n", s) }

func check(what string, err error) {
	if err != nil {
		fatal("%s: %v", what, err)
	}
}

func fatal(f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(1)
}
