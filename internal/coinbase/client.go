// Package coinbase is a deliberately READ-ONLY client for the Coinbase
// Advanced Trade REST API. It exposes GET and nothing else: there is no code
// path in this package that can place, amend or cancel an order, or move
// funds. The order-placing client will be a separate package, so the
// read-only tools can never grow that ability by accident.
package coinbase

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const DefaultBaseURL = "https://api.coinbase.com"

type Client struct {
	base  *url.URL
	creds *Credentials
	hc    *http.Client
	now   func() time.Time
}

func NewClient(baseURL string, creds *Credentials) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("coinbase: bad base URL %q", baseURL)
	}
	return &Client{
		base:  u,
		creds: creds,
		hc:    &http.Client{Timeout: 20 * time.Second},
		now:   time.Now,
	}, nil
}

// APIError carries the HTTP status and Coinbase's response body. It never
// contains request headers, so it cannot leak the bearer token.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string { return fmt.Sprintf("coinbase: HTTP %d: %s", e.Status, e.Body) }

// Get performs one authenticated GET and decodes the JSON response into out.
// It retries a few times on 429 and 5xx, which are safe for reads.
func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		err := c.getOnce(ctx, path, query, out)
		if err == nil {
			return nil
		}
		lastErr = err
		if ae, ok := err.(*APIError); !ok || (ae.Status != http.StatusTooManyRequests && ae.Status < 500) {
			return err
		}
	}
	return lastErr
}

func (c *Client) getOnce(ctx context.Context, path string, query url.Values, out any) error {
	u := *c.base
	u.Path = path
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	token, err := c.creds.JWT(http.MethodGet, c.base.Host, path, c.now())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("coinbase: GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		msg := string(body)
		if len(msg) > 500 {
			msg = msg[:500] + "…"
		}
		return &APIError{Status: resp.StatusCode, Body: msg}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("coinbase: decode %s: %w", path, err)
	}
	return nil
}
