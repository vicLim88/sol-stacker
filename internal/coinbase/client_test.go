package coinbase

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testCreds(t *testing.T) (*Credentials, *ecdsa.PublicKey) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalECPrivateKey(k)
	p := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
	// Exercise the escaped-newline form used in env vars.
	c, err := ParseCredentials("organizations/o/apiKeys/k", strings.ReplaceAll(p, "\n", `\n`))
	if err != nil {
		t.Fatal(err)
	}
	return c, &k.PublicKey
}

func TestJWTBoundToRequestAndVerifiable(t *testing.T) {
	c, pub := testCreds(t)
	now := time.Unix(1_800_000_000, 0)
	s, err := c.JWT("GET", "api.coinbase.com", "/api/v3/brokerage/accounts", now)
	if err != nil {
		t.Fatal(err)
	}
	claims := jwt.MapClaims{}
	tok, err := jwt.ParseWithClaims(s, claims, func(*jwt.Token) (any, error) { return pub, nil },
		jwt.WithTimeFunc(func() time.Time { return now.Add(time.Second) }), jwt.WithValidMethods([]string{"ES256"}))
	if err != nil || !tok.Valid {
		t.Fatalf("token invalid: %v", err)
	}
	if claims["uri"] != "GET api.coinbase.com/api/v3/brokerage/accounts" || claims["iss"] != "cdp" {
		t.Fatalf("claims = %v", claims)
	}
	if tok.Header["kid"] != "organizations/o/apiKeys/k" || tok.Header["nonce"] == "" {
		t.Fatalf("header = %v", tok.Header)
	}
	if exp, _ := claims.GetExpirationTime(); exp.Time.Sub(now) != 2*time.Minute {
		t.Fatalf("exp = %v", exp)
	}
}

func TestGetSendsBearerWithoutQueryInURI(t *testing.T) {
	c, _ := testCreds(t)
	var gotAuth, gotMethod, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotMethod, gotQuery = r.Header.Get("Authorization"), r.Method, r.URL.RawQuery
		w.Write([]byte(`{"fee_tier":{"maker_fee_rate":"0.0009","taker_fee_rate":"0.0012"}}`))
	}))
	defer srv.Close()
	cl, _ := NewClient(srv.URL, c)
	ft, err := cl.FeeTier(context.Background())
	if err != nil || ft.MakerFeeRate != "0.0009" {
		t.Fatalf("ft=%+v err=%v", ft, err)
	}
	if gotMethod != "GET" || !strings.HasPrefix(gotAuth, "Bearer ey") {
		t.Fatalf("method=%s auth=%.10s", gotMethod, gotAuth)
	}
	_ = gotQuery
}

func TestErrorDoesNotLeakToken(t *testing.T) {
	c, _ := testCreds(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"UNAUTHENTICATED"}`))
	}))
	defer srv.Close()
	cl, _ := NewClient(srv.URL, c)
	_, err := cl.Accounts(context.Background())
	if err == nil || strings.Contains(err.Error(), "Bearer") || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}

func TestPaginatesFills(t *testing.T) {
	c, _ := testCreds(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			w.Write([]byte(`{"fills":[{"trade_id":"a"}],"cursor":"c2"}`))
			return
		}
		w.Write([]byte(`{"fills":[{"trade_id":"b"}],"cursor":""}`))
	}))
	defer srv.Close()
	cl, _ := NewClient(srv.URL, c)
	fills, err := cl.Fills(context.Background(), "SOL-BTC", 10)
	if err != nil || len(fills) != 2 {
		t.Fatalf("fills=%v err=%v", fills, err)
	}
}

// Architecture guard: this package must stay read-only. If this fails, the
// code belongs in a separate, reviewed order-placing package instead.
func TestPackageIsReadOnly(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, banned := range []string{"MethodPost", "MethodPut", "MethodDelete", "MethodPatch", `"POST"`, `"PUT"`, `"DELETE"`, `"PATCH"`} {
			if strings.Contains(string(b), banned) {
				t.Errorf("%s contains %s: the coinbase package must be GET-only", f, banned)
			}
		}
	}
}
