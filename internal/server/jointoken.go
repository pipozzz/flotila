package server

// Join credentials for new client nodes. bootstrap.sh (v0.28.0 and newer)
// on the first node sets up a Nomad JWT auth method "flotila-join" that
// trusts an ed25519 key kept in flotila/cluster/join; its binding rule gives
// a login the policy flotila-join-client (read the client join bundle only)
// for at most 10 minutes. flotila signs a JWT per new autoscaled server
// (valid as long as its introduction token) and per join command (24 h), so
// no credential that outlives them sits in cloud user data or a command.
// Clusters whose first node ran an older bootstrap.sh still have the
// long-lived token, used until bootstrap.sh runs again there and revokes it.

import (
	"crypto/ed25519"
	"crypto/rand"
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

// signJoinJWT signs a compact EdDSA JWT with the PEM key.
func signJoinJWT(keyPEM, sub string, now, exp time.Time) (string, error) {
	key, err := parseJoinKey(keyPEM)
	if err != nil {
		return "", err
	}
	jti := make([]byte, 16)
	rand.Read(jti)
	enc := base64.RawURLEncoding
	hdr, _ := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss": joinIssuer, "aud": joinAudience, "sub": sub, "jti": hex.EncodeToString(jti),
		"iat": now.Unix(), "nbf": now.Add(-time.Minute).Unix(), "exp": exp.Unix(),
	})
	in := enc.EncodeToString(hdr) + "." + enc.EncodeToString(claims)
	return in + "." + enc.EncodeToString(ed25519.Sign(key, []byte(in))), nil
}

func parseJoinKey(keyPEM string) (ed25519.PrivateKey, error) {
	b, _ := pem.Decode([]byte(keyPEM))
	if b == nil {
		return nil, errors.New("join key (flotila/cluster/join jwt_key): not PEM; run bootstrap.sh again on the first node")
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, errors.New("join key (flotila/cluster/join jwt_key): not a PKCS #8 key; run bootstrap.sh again on the first node")
	}
	ed, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("join key (flotila/cluster/join jwt_key): not an ed25519 key; run bootstrap.sh again on the first node")
	}
	return ed, nil
}
