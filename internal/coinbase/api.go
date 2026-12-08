package coinbase

import (
	"context"
	"net/url"
	"strconv"
)

// Money and sizes are kept as the exact strings Coinbase sends and parsed to
// decimals by the caller, so no value ever passes through a float.

type Product struct {
	ProductID       string `json:"product_id"`
	Price           string `json:"price"`
	BaseIncrement   string `json:"base_increment"`
	QuoteIncrement  string `json:"quote_increment"`
	PriceIncrement  string `json:"price_increment"`
	BaseMinSize     string `json:"base_min_size"`
	QuoteMinSize    string `json:"quote_min_size"`
	Status          string `json:"status"`
	TradingDisabled bool   `json:"trading_disabled"`
	IsDisabled      bool   `json:"is_disabled"`
	CancelOnly      bool   `json:"cancel_only"`
	LimitOnly       bool   `json:"limit_only"`
	PostOnly        bool   `json:"post_only"`
	BaseCurrencyID  string `json:"base_currency_id"`
	QuoteCurrencyID string `json:"quote_currency_id"`
}

type LimitGTC struct {
	BaseSize   string `json:"base_size"`
	LimitPrice string `json:"limit_price"`
	PostOnly   bool   `json:"post_only"`
}

type OrderConfig struct {
	LimitLimitGTC *LimitGTC `json:"limit_limit_gtc"`
}

type Order struct {
	OrderID       string      `json:"order_id"`
	ClientOrderID string      `json:"client_order_id"`
	ProductID     string      `json:"product_id"`
	Side          string      `json:"side"`
	Status        string      `json:"status"`
	CreatedTime   string      `json:"created_time"`
	FilledSize    string      `json:"filled_size"`
	TotalFees     string      `json:"total_fees"`
	Config        OrderConfig `json:"order_configuration"`
}

type Fill struct {
	EntryID            string `json:"entry_id"`
	TradeID            string `json:"trade_id"`
	OrderID            string `json:"order_id"`
	TradeTime          string `json:"trade_time"`
	ProductID          string `json:"product_id"`
	Price              string `json:"price"`
	Size               string `json:"size"`
	Commission         string `json:"commission"`
	SizeInQuote        bool   `json:"size_in_quote"`
	LiquidityIndicator string `json:"liquidity_indicator"`
	Side               string `json:"side"`
}

type FeeTier struct {
	PricingTier  string `json:"pricing_tier"`
	MakerFeeRate string `json:"maker_fee_rate"`
	TakerFeeRate string `json:"taker_fee_rate"`
}

type Balance struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

type Account struct {
	UUID              string  `json:"uuid"`
	Name              string  `json:"name"`
	Currency          string  `json:"currency"`
	Available         Balance `json:"available_balance"`
	Hold              Balance `json:"hold"`
	RetailPortfolioID string  `json:"retail_portfolio_id"`
}

type Portfolio struct {
	Name string `json:"name"`
	UUID string `json:"uuid"`
	Type string `json:"type"`
}

const prefix = "/api/v3/brokerage"

func (c *Client) Product(ctx context.Context, id string) (Product, error) {
	var p Product
	err := c.Get(ctx, prefix+"/products/"+url.PathEscape(id), nil, &p)
	return p, err
}

func (c *Client) OpenOrders(ctx context.Context, productIDs ...string) ([]Order, error) {
	var all []Order
	cursor := ""
	for page := 0; page < 50; page++ {
		q := url.Values{"order_status": {"OPEN"}, "limit": {"100"}}
		for _, id := range productIDs {
			q.Add("product_ids", id)
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var r struct {
			Orders  []Order `json:"orders"`
			HasNext bool    `json:"has_next"`
			Cursor  string  `json:"cursor"`
		}
		if err := c.Get(ctx, prefix+"/orders/historical/batch", q, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Orders...)
		if !r.HasNext || r.Cursor == "" {
			break
		}
		cursor = r.Cursor
	}
	return all, nil
}

// Fills returns every fill for a product, newest first as Coinbase sends them.
func (c *Client) Fills(ctx context.Context, productID string, maxPages int) ([]Fill, error) {
	var all []Fill
	cursor := ""
	for page := 0; page < maxPages; page++ {
		q := url.Values{"product_ids": {productID}, "limit": {strconv.Itoa(100)}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var r struct {
			Fills  []Fill `json:"fills"`
			Cursor string `json:"cursor"`
		}
		if err := c.Get(ctx, prefix+"/orders/historical/fills", q, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Fills...)
		if r.Cursor == "" || len(r.Fills) == 0 {
			break
		}
		cursor = r.Cursor
	}
	return all, nil
}

func (c *Client) FeeTier(ctx context.Context) (FeeTier, error) {
	var r struct {
		FeeTier FeeTier `json:"fee_tier"`
	}
	err := c.Get(ctx, prefix+"/transaction_summary", nil, &r)
	return r.FeeTier, err
}

func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var all []Account
	cursor := ""
	for page := 0; page < 20; page++ {
		q := url.Values{"limit": {"250"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var r struct {
			Accounts []Account `json:"accounts"`
			HasNext  bool      `json:"has_next"`
			Cursor   string    `json:"cursor"`
		}
		if err := c.Get(ctx, prefix+"/accounts", q, &r); err != nil {
			return nil, err
		}
		all = append(all, r.Accounts...)
		if !r.HasNext || r.Cursor == "" {
			break
		}
		cursor = r.Cursor
	}
	return all, nil
}

func (c *Client) Portfolios(ctx context.Context) ([]Portfolio, error) {
	var r struct {
		Portfolios []Portfolio `json:"portfolios"`
	}
	err := c.Get(ctx, prefix+"/portfolios", nil, &r)
	return r.Portfolios, err
}
