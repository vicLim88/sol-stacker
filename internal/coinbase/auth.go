package coinbase

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Credentials is a Coinbase Developer Platform (CDP) API key: a key name such
// as "organizations/…/apiKeys/…" and its ECDSA (P-256) private key.
type Credentials struct {
	KeyName string
	key     *ecdsa.PrivateKey
}

// ParseCredentials accepts the PEM exactly as downloaded, or with newlines
// written as the two characters \n (common when stored in an env var).
func ParseCredentials(keyName, privateKeyPEM string) (*Credentials, error) {
	if strings.TrimSpace(keyName) == "" {
		return nil, errors.New("coinbase: empty API key name")
	}
	pemText := strings.ReplaceAll(privateKeyPEM, `\n`, "\n")
	block, _ := pem.Decode([]byte(strings.TrimSpace(pemText)))
	if block == nil {
		return nil, errors.New("coinbase: private key is not valid PEM")
	}
	if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return &Credentials{KeyName: keyName, key: k}, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("coinbase: private key is neither SEC1 nor PKCS#8")
	}
	k, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("coinbase: private key is not an ECDSA key")
	}
	return &Credentials{KeyName: keyName, key: k}, nil
}

// JWT builds the short-lived bearer token for exactly one request. The token
// is bound to the method, host and path (never the query string) and expires
// after two minutes, so it must not be cached or reused.
func (c *Credentials) JWT(method, host, path string, now time.Time) (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("coinbase: nonce: %w", err)
	}
	claims := jwt.MapClaims{
		"sub": c.KeyName,
		"iss": "cdp",
		"nbf": now.Unix(),
		"exp": now.Add(2 * time.Minute).Unix(),
		"uri": fmt.Sprintf("%s %s%s", method, host, path),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = c.KeyName
	tok.Header["nonce"] = hex.EncodeToString(nonce)
	return tok.SignedString(c.key)
}
