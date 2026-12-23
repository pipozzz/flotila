package server

// Join credentials for new client nodes. bootstrap.sh (v0.28.0 and newer)
// on the first node sets up a Nomad JWT auth method "flotila-join" that
// trusts an ECDSA P-256 key kept in flotila/cluster/join; its binding rule gives
// a login the policy flotila-join-client (read the client join bundle only)
// for at most 10 minutes. flotila signs a JWT per new autoscaled server
// (valid as long as its introduction token) and per join command (24 h), so
// no credential that outlives them sits in cloud user data or a command.
// Clusters whose first node ran an older bootstrap.sh still have the
// long-lived token, used until bootstrap.sh runs again there and revokes it.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// Must match bootstrap.sh (autoscale_join): the auth method's bound issuer
// and audience.
const (
	joinIssuer   = "flotila"
	joinAudience = "flotila-join"
)

// joinCredential returns what a new node passes as --join-token: a JWT for
// subject sub valid for ttl, or (clusters not migrated yet) the long-lived
// token, with a zero expiry.
func joinCredential(js store.JoinSettings, sub string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	if js.Key == "" {
		return js.Token, time.Time{}, nil
	}
	exp := now.Add(ttl).Truncate(time.Second)
	jwt, err := signJoinJWT(js.Key, sub, now, exp)
	if err != nil {
		return "", time.Time{}, err
	}
	return jwt, exp, nil
}

// signJoinJWT signs a compact ES256 JWT with the PEM key. (Nomad 2.1's JWT
// auth method reads only RSA and ECDSA public keys, not Ed25519.)
func signJoinJWT(keyPEM, sub string, now, exp time.Time) (string, error) {
	key, err := parseJoinKey(keyPEM)
	if err != nil {
		return "", err
	}
	jti := make([]byte, 16)
	rand.Read(jti)
	enc := base64.RawURLEncoding
	hdr, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": joinIssuer, "aud": joinAudience, "sub": sub, "jti": hex.EncodeToString(jti),
		"iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(), "exp": exp.Unix(),
	})
	in := enc.EncodeToString(hdr) + "." + enc.EncodeToString(claims)
	h := sha256.Sum256([]byte(in))
	r, sv, err := ecdsa.Sign(rand.Reader, key, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64) // JWS: r and s, 32 bytes each
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return in + "." + enc.EncodeToString(sig), nil
}

func parseJoinKey(keyPEM string) (*ecdsa.PrivateKey, error) {
	b, _ := pem.Decode([]byte(keyPEM))
	if b == nil {
		return nil, errors.New("join key (flotila/cluster/join jwt_key): not PEM; run bootstrap.sh again on the first node")
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, errors.New("join key (flotila/cluster/join jwt_key): not a PKCS #8 key; run bootstrap.sh again on the first node")
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("join key (flotila/cluster/join jwt_key): not an ECDSA P-256 key; run bootstrap.sh again on the first node")
	}
	return ec, nil
}
