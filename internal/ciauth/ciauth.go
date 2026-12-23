// Package ciauth verifies the OIDC ID tokens CI systems hand their jobs
// (GitHub Actions, GitLab CI, any OIDC issuer), so a pipeline can deploy
// without a stored API token. Only issuers a project trusts are ever
// fetched: the caller checks the token's issuer against its trust rules
// before Verify.
package ciauth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
)

// Well-known issuers.
const (
	GitHubIssuer = "https://token.actions.githubusercontent.com"
	GitLabIssuer = "https://gitlab.com"
)

// Claims of a verified token.
type Claims map[string]any

// String is a claim as text ("" when missing; numbers as they read).
func (c Claims) String(k string) string {
	switch v := c[k].(type) {
	case string:
		return v
	case float64:
		return fmt.Sprint(int64(v))
	case bool:
		return fmt.Sprint(v)
	}
	return ""
}

// Unverified reads a token's issuer without checking anything: to pick
// the trust rules (and the issuer) to verify it against.
func Unverified(raw string) (iss string, err error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", errors.New("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("not a JWT")
	}
	var c struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(b, &c); err != nil || c.Iss == "" {
		return "", errors.New("token without an issuer")
	}
	return c.Iss, nil
}

// Verifier fetches and caches issuers' signing keys.
type Verifier struct {
	HTTP *http.Client
	// Now for tests.
	Now func() time.Time

	mu   sync.Mutex
	keys map[string]*keySet // by issuer
}

type keySet struct {
	keys    map[string]crypto.PublicKey // by kid
	fetched time.Time
}

const (
	keysFresh  = 10 * time.Minute
	keysRetry  = time.Minute // refetch at most this often for an unknown kid
	clockSkew  = time.Minute
	maxBody    = 1 << 20
	maxTokenTL = 24 * time.Hour // tokens valid longer than this are refused
)

func (v *Verifier) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func (v *Verifier) client() *http.Client {
	if v.HTTP != nil {
		return v.HTTP
	}
	// Issuers are a project admin's (a self-hosted GitLab may be on the
	// private network); never loopback, metadata or the cluster's ports.
	return netguard.Private.Client(10 * time.Second)
}

// Verify checks a token's signature against the issuer's keys and its
// issuer, audience and times.
func (v *Verifier) Verify(ctx context.Context, raw, issuer, audience string) (Claims, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("not a JWT")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &hdr) != nil {
		return nil, errors.New("bad JWT header")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("bad JWT payload")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("bad JWT signature")
	}
	var c Claims
	if err := json.Unmarshal(pb, &c); err != nil {
		return nil, errors.New("bad JWT payload")
	}
	if strings.TrimRight(c.String("iss"), "/") != strings.TrimRight(issuer, "/") {
		return nil, fmt.Errorf("issuer %q is not %q", c.String("iss"), issuer)
	}
	key, err := v.key(ctx, issuer, hdr.Kid)
	if err != nil {
		return nil, err
	}
	if err := verifySig(hdr.Alg, key, []byte(parts[0]+"."+parts[1]), sig); err != nil {
		return nil, err
	}
	if !audienceHas(c["aud"], audience) {
		return nil, fmt.Errorf("token audience is not %q", audience)
	}
	now := v.now()
	exp, ok := c["exp"].(float64)
	if !ok {
		return nil, errors.New("token without exp")
	}
	if now.After(time.Unix(int64(exp), 0).Add(clockSkew)) {
		return nil, errors.New("token expired")
	}
	if nbf, ok := c["nbf"].(float64); ok && now.Add(clockSkew).Before(time.Unix(int64(nbf), 0)) {
		return nil, errors.New("token not valid yet")
	}
	if iat, ok := c["iat"].(float64); ok && time.Unix(int64(exp), 0).Sub(time.Unix(int64(iat), 0)) > maxTokenTL {
		return nil, errors.New("token valid for too long (a CI job's token lasts minutes)")
	}
	return c, nil
}

func audienceHas(aud any, want string) bool {
	switch a := aud.(type) {
	case string:
		return a == want
	case []any:
		for _, x := range a {
			if s, _ := x.(string); s == want {
				return true
			}
		}
	}
	return false
}

func verifySig(alg string, key crypto.PublicKey, signed, sig []byte) error {
	var h crypto.Hash
	switch alg {
	case "RS256", "ES256":
		h = crypto.SHA256
	case "RS384", "ES384":
		h = crypto.SHA384
	case "RS512":
		h = crypto.SHA512
	default:
		return fmt.Errorf("unsupported JWT alg %q", alg)
	}
	hh := h.New()
	hh.Write(signed)
	sum := hh.Sum(nil)
	switch k := key.(type) {
	case *rsa.PublicKey:
		if !strings.HasPrefix(alg, "RS") {
			return errors.New("alg does not match the key")
		}
		if rsa.VerifyPKCS1v15(k, h, sum, sig) != nil {
			return errors.New("bad token signature")
		}
	case *ecdsa.PublicKey:
		size := (k.Curve.Params().BitSize + 7) / 8
		if !strings.HasPrefix(alg, "ES") || len(sig) != 2*size {
			return errors.New("bad token signature")
		}
		r, s := new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:])
		if !ecdsa.Verify(k, sum, r, s) {
			return errors.New("bad token signature")
		}
	default:
		return errors.New("unsupported key")
	}
	return nil
}

// key finds the issuer's key kid, fetching the keys when they are stale
// or (at most once a minute) when kid is unknown.
func (v *Verifier) key(ctx context.Context, issuer, kid string) (crypto.PublicKey, error) {
	v.mu.Lock()
	ks := v.keys[issuer]
	v.mu.Unlock()
	now := v.now()
	if ks != nil && now.Sub(ks.fetched) < keysFresh {
		if k := pick(ks, kid); k != nil {
			return k, nil
		}
		if now.Sub(ks.fetched) < keysRetry {
			return nil, fmt.Errorf("no signing key %q at %s", kid, issuer)
		}
	}
	fresh, err := v.fetch(ctx, issuer)
	if err != nil {
		if ks != nil { // keep working on the old keys while the issuer is down
			if k := pick(ks, kid); k != nil {
				return k, nil
			}
		}
		return nil, err
	}
	v.mu.Lock()
	if v.keys == nil {
		v.keys = map[string]*keySet{}
	}
	v.keys[issuer] = fresh
	v.mu.Unlock()
	if k := pick(fresh, kid); k != nil {
		return k, nil
	}
	return nil, fmt.Errorf("no signing key %q at %s", kid, issuer)
}

func pick(ks *keySet, kid string) crypto.PublicKey {
	if kid == "" && len(ks.keys) == 1 {
		for _, k := range ks.keys {
			return k
		}
	}
	return ks.keys[kid]
}

func (v *Verifier) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	resp, err := v.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out)
}

func (v *Verifier) fetch(ctx context.Context, issuer string) (*keySet, error) {
	var disc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := v.getJSON(ctx, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", &disc); err != nil {
		return nil, fmt.Errorf("issuer discovery: %w", err)
	}
	if disc.JWKSURI == "" {
		return nil, errors.New("issuer discovery: no jwks_uri")
	}
	if iu, ju := mustURL(issuer), mustURL(disc.JWKSURI); iu == nil || ju == nil || (ju.Scheme != "https" && ju.Scheme != iu.Scheme) {
		return nil, errors.New("issuer discovery: jwks_uri must be https")
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"keys"`
	}
	if err := v.getJSON(ctx, disc.JWKSURI, &set); err != nil {
		return nil, fmt.Errorf("issuer keys: %w", err)
	}
	ks := &keySet{keys: map[string]crypto.PublicKey{}, fetched: v.now()}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		switch k.Kty {
		case "RSA":
			n, err1 := base64.RawURLEncoding.DecodeString(k.N)
			e, err2 := base64.RawURLEncoding.DecodeString(k.E)
			if err1 != nil || err2 != nil || len(e) > 4 {
				continue
			}
			pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
			if pub.N.BitLen() < 2048 {
				continue
			}
			ks.keys[k.Kid] = pub
		case "EC":
			var curve elliptic.Curve
			switch k.Crv {
			case "P-256":
				curve = elliptic.P256()
			case "P-384":
				curve = elliptic.P384()
			default:
				continue
			}
			x, err1 := base64.RawURLEncoding.DecodeString(k.X)
			y, err2 := base64.RawURLEncoding.DecodeString(k.Y)
			if err1 != nil || err2 != nil {
				continue
			}
			pub := &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
			if !curve.IsOnCurve(pub.X, pub.Y) {
				continue
			}
			ks.keys[k.Kid] = pub
		}
	}
	if len(ks.keys) == 0 {
		return nil, errors.New("issuer keys: no usable signing key")
	}
	return ks, nil
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// Match is a claim pattern: * matches any run of characters (slashes
// too), everything else literally.
func Match(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i, p := range parts[1:] {
		if i == len(parts)-2 {
			return strings.HasSuffix(s, p) && len(s) >= len(p)
		}
		j := strings.Index(s, p)
		if j < 0 {
			return false
		}
		s = s[j+len(p):]
	}
	return true
}
