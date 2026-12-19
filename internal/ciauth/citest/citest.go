// Package citest is a fake OIDC issuer for tests: discovery, a JWKS with
// one RSA key, and Sign to mint ID tokens like a CI system's.
package citest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"
)

type Issuer struct {
	*httptest.Server
	Key *rsa.PrivateKey
	Kid string
}

// New starts an issuer on a local port (plain HTTP: tests only).
func New() *Issuer {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	is := &Issuer{Key: k, Kid: "test-1"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": is.URL, "jwks_uri": is.URL + "/jwks"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": is.Kid, "use": "sig", "alg": "RS256",
			"n": b64(is.Key.N.Bytes()), "e": b64(big.NewInt(int64(is.Key.E)).Bytes())}}})
	})
	is.Server = httptest.NewServer(mux)
	return is
}

// Sign mints a token from claims; iss, iat and exp (5 minutes) are set
// unless claims has them.
func (is *Issuer) Sign(claims map[string]any) string {
	c := map[string]any{"iss": is.URL, "iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix()}
	for k, v := range claims {
		c[k] = v
	}
	b64 := base64.RawURLEncoding.EncodeToString
	h, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": is.Kid})
	p, _ := json.Marshal(c)
	signed := b64(h) + "." + b64(p)
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, is.Key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return signed + "." + b64(sig)
}
