// Package seal encrypts env values for flotila.yaml (sealed values): a
// value sealed with the cluster's public key can sit in a repository and
// only the control plane, which keeps the private key, opens it.
//
// The format is "sealed:v1:" + base64url (no padding) of a NaCl sealed box
// (X25519 + XSalsa20-Poly1305, an ephemeral sender key per value, the
// nonce derived from both public keys) over a JSON payload
// {"k": env key, "p": project or "", "v": value}. The key name (and the
// project, when given) is bound inside the ciphertext, so a sealed value
// copied to another key or project does not open there. The version
// prefix leaves room for another construction later.
package seal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/crypto/nacl/box"
)

// Prefix starts every sealed value.
const Prefix = "sealed:v1:"

// MaxLen bounds a sealed value (the text after the prefix).
const MaxLen = 64 << 10

// Key is one of the cluster's key pairs (base64 std of the 32-byte keys).
type Key struct {
	ID      string    `json:"id"`
	Public  string    `json:"public"`
	Private string    `json:"private"`
	Created time.Time `json:"created"`
}

// Payload is what a sealed value carries.
type Payload struct {
	Key     string `json:"k"`
	Project string `json:"p,omitempty"`
	Value   string `json:"v"`
}

// NewKey makes a key pair.
func NewKey() (Key, error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return Key{}, err
	}
	return Key{
		ID:      KeyID(pub[:]),
		Public:  base64.StdEncoding.EncodeToString(pub[:]),
		Private: base64.StdEncoding.EncodeToString(priv[:]),
		Created: time.Now().UTC().Truncate(time.Second),
	}, nil
}

// KeyID names a public key: the first 12 hex digits of its SHA-256.
func KeyID(pub []byte) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:])[:12]
}

// ParsePublic reads a public key (base64 std or url, padded or not).
func ParsePublic(s string) (*[32]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == 32 {
			var k [32]byte
			copy(k[:], b)
			return &k, nil
		}
	}
	return nil, errors.New("public key: 32 bytes in base64")
}

// Seal encrypts value for env key `key` (and project, when not "") with
// the public key pub (base64).
func Seal(pub, key, project, value string) (string, error) {
	if !app.ValidEnvName(key) {
		return "", fmt.Errorf("key %q: letters, digits and _, not starting with a digit", key)
	}
	if project != "" {
		if err := app.ValidProject(project); err != nil {
			return "", err
		}
	}
	pk, err := ParsePublic(pub)
	if err != nil {
		return "", err
	}
	msg, _ := json.Marshal(Payload{Key: key, Project: project, Value: value})
	out, err := box.SealAnonymous(nil, msg, pk, rand.Reader)
	if err != nil {
		return "", err
	}
	s := base64.RawURLEncoding.EncodeToString(out)
	if len(s) > MaxLen {
		return "", fmt.Errorf("value too long (at most about %d KiB)", MaxLen*3/4>>10)
	}
	return Prefix + s, nil
}

// IsSealed tells a sealed value from plain text.
func IsSealed(s string) bool { return strings.HasPrefix(s, Prefix) }

// ErrNoKey: none of the keys opens the value (sealed for another cluster,
// or with a key that was deleted, or changed on the way).
var ErrNoKey = errors.New("does not open with this cluster's keys (sealed for another cluster, with a deleted key, or altered)")

// Open decrypts a sealed value with the first of keys that opens it and
// returns the payload and that key's ID. It checks the format only; the
// caller checks Payload.Key and Payload.Project against where the value is.
func Open(keys []Key, s string) (Payload, string, error) {
	if !IsSealed(s) {
		if strings.HasPrefix(s, "sealed:") {
			return Payload{}, "", errors.New("unknown sealed format (this server reads sealed:v1:)")
		}
		return Payload{}, "", errors.New("not a sealed value")
	}
	enc := s[len(Prefix):]
	if len(enc) > MaxLen {
		return Payload{}, "", errors.New("sealed value too long")
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(raw) <= box.AnonymousOverhead {
		return Payload{}, "", errors.New("sealed value: not valid base64url of a sealed box")
	}
	for _, k := range keys {
		pub, err1 := ParsePublic(k.Public)
		privB, err2 := base64.StdEncoding.DecodeString(k.Private)
		if err1 != nil || err2 != nil || len(privB) != 32 {
			continue
		}
		var priv [32]byte
		copy(priv[:], privB)
		msg, ok := box.OpenAnonymous(nil, raw, pub, &priv)
		if !ok {
			continue
		}
		var p Payload
		if err := json.Unmarshal(msg, &p); err != nil || p.Key == "" {
			return Payload{}, "", errors.New("sealed value: unknown payload")
		}
		return p, k.ID, nil
	}
	return Payload{}, "", ErrNoKey
}

// Public is a key without its private half, as the API shows it.
type Public struct {
	ID      string    `json:"key_id"`
	Public  string    `json:"public_key"`
	Created time.Time `json:"created"`
}

// Strip drops the private key.
func (k Key) Strip() Public { return Public{ID: k.ID, Public: k.Public, Created: k.Created} }
