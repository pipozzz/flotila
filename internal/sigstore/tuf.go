// Package sigstore verifies keyless signatures of the Sigstore public
// good instance: a short-lived Fulcio certificate naming the signer's
// OIDC identity, and the signature's entry in the Rekor transparency log
// (its signed entry timestamp). The trust root (Fulcio's CA certificates
// and Rekor's keys) comes from Sigstore's TUF repository, which rotates
// them; a copy ships in the binary for when that cannot be reached.
package sigstore

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// TUFURL is Sigstore's public TUF repository.
const TUFURL = "https://tuf-repo-cdn.sigstore.dev"

// EmbeddedRoot is the TUF root the binary trusts first; EmbeddedTrustedRoot
// the trusted root that root's repository served when it was built.
var (
	//go:embed embed/root.json
	EmbeddedRoot []byte
	//go:embed embed/trusted_root.json
	EmbeddedTrustedRoot []byte
)

// TUF fetches trusted_root.json from a TUF repository (the TUF
// specification's client workflow, without delegations: Sigstore lists
// it among the top-level targets): newer roots one by one, each signed by
// a threshold of the previous root's keys and of its own, then timestamp,
// snapshot and targets, and the target itself checked against its length
// and hash.
type TUF struct {
	URL    string
	Client *http.Client
	Now    func() time.Time
}

const maxMetadata = 2 << 20

// Update starts from trusted root (a root.json the caller trusts: the
// embedded one, or the newest one an earlier update verified) and returns
// the newest verified root.json and the trusted_root.json it leads to.
func (t *TUF) Update(ctx context.Context, trusted []byte) (root, trustedRoot []byte, err error) {
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	cur, err := parseMeta[rootSigned](trusted, "root")
	if err != nil {
		return nil, nil, fmt.Errorf("trusted root: %w", err)
	}
	root = trusted
	for i := 0; i < 1000; i++ {
		next := cur.Signed.Version + 1
		raw, err := t.get(ctx, fmt.Sprintf("%d.root.json", next))
		if errors.Is(err, errNotFound) {
			break
		} else if err != nil {
			return nil, nil, err
		}
		n, err := parseMeta[rootSigned](raw, "root")
		if err != nil {
			return nil, nil, fmt.Errorf("root %d: %w", next, err)
		}
		if err := cur.Signed.verify(n.raw, n.Signatures, "root"); err != nil {
			return nil, nil, fmt.Errorf("root %d not signed by root %d: %w", next, cur.Signed.Version, err)
		}
		if err := n.Signed.verify(n.raw, n.Signatures, "root"); err != nil {
			return nil, nil, fmt.Errorf("root %d not signed by itself: %w", next, err)
		}
		if n.Signed.Version != next {
			return nil, nil, fmt.Errorf("root %d says version %d", next, n.Signed.Version)
		}
		cur, root = n, raw
	}
	if !cur.Signed.Expires.After(now()) {
		return nil, nil, fmt.Errorf("TUF root %d expired %s", cur.Signed.Version, cur.Signed.Expires.Format(time.DateOnly))
	}
	rs := cur.Signed

	raw, err := t.get(ctx, "timestamp.json")
	if err != nil {
		return nil, nil, err
	}
	ts, err := parseMeta[metaSigned](raw, "timestamp")
	if err != nil {
		return nil, nil, err
	}
	if err := rs.verify(ts.raw, ts.Signatures, "timestamp"); err != nil {
		return nil, nil, fmt.Errorf("timestamp: %w", err)
	}
	if !ts.Signed.Expires.After(now()) {
		return nil, nil, errors.New("timestamp metadata expired")
	}
	snapMeta, ok := ts.Signed.Meta["snapshot.json"]
	if !ok {
		return nil, nil, errors.New("timestamp names no snapshot")
	}

	raw, err = t.get(ctx, metaName(rs.ConsistentSnapshot, snapMeta.Version, "snapshot.json"))
	if err != nil {
		return nil, nil, err
	}
	if err := snapMeta.check(raw); err != nil {
		return nil, nil, fmt.Errorf("snapshot: %w", err)
	}
	snap, err := parseMeta[metaSigned](raw, "snapshot")
	if err != nil {
		return nil, nil, err
	}
	if err := rs.verify(snap.raw, snap.Signatures, "snapshot"); err != nil {
		return nil, nil, fmt.Errorf("snapshot: %w", err)
	}
	if snap.Signed.Version != snapMeta.Version || !snap.Signed.Expires.After(now()) {
		return nil, nil, errors.New("snapshot: wrong version or expired")
	}
	tgMeta, ok := snap.Signed.Meta["targets.json"]
	if !ok {
		return nil, nil, errors.New("snapshot names no targets")
	}

	raw, err = t.get(ctx, metaName(rs.ConsistentSnapshot, tgMeta.Version, "targets.json"))
	if err != nil {
		return nil, nil, err
	}
	if err := tgMeta.check(raw); err != nil {
		return nil, nil, fmt.Errorf("targets: %w", err)
	}
	tg, err := parseMeta[targetsSigned](raw, "targets")
	if err != nil {
		return nil, nil, err
	}
	if err := rs.verify(tg.raw, tg.Signatures, "targets"); err != nil {
		return nil, nil, fmt.Errorf("targets: %w", err)
	}
	if tg.Signed.Version != tgMeta.Version || !tg.Signed.Expires.After(now()) {
		return nil, nil, errors.New("targets: wrong version or expired")
	}
	target, ok := tg.Signed.Targets["trusted_root.json"]
	if !ok || target.Hashes["sha256"] == "" {
		return nil, nil, errors.New("targets list no trusted_root.json")
	}
	name := "trusted_root.json"
	if rs.ConsistentSnapshot {
		name = target.Hashes["sha256"] + "." + name
	}
	raw, err = t.get(ctx, "targets/"+name)
	if err != nil {
		return nil, nil, err
	}
	if err := target.check(raw); err != nil {
		return nil, nil, fmt.Errorf("trusted_root.json: %w", err)
	}
	return root, raw, nil
}

func metaName(consistent bool, version int64, name string) string {
	if consistent {
		return strconv.FormatInt(version, 10) + "." + name
	}
	return name
}

var errNotFound = errors.New("not found")

func (t *TUF) get(ctx context.Context, name string) ([]byte, error) {
	base := t.URL
	if base == "" {
		base = TUFURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	c := t.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// A missing next root is a 404 (or 403 from some object stores).
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("TUF %s: %s", name, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadata+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxMetadata {
		return nil, fmt.Errorf("TUF %s: too large", name)
	}
	return b, nil
}

// ---------- metadata ----------

type signature struct {
	KeyID string `json:"keyid"`
	Sig   string `json:"sig"`
}

type envelope[T any] struct {
	Signed     T           `json:"signed"`
	Signatures []signature `json:"signatures"`
	raw        []byte      // the canonical form of "signed"
}

type common struct {
	Type    string    `json:"_type"`
	Version int64     `json:"version"`
	Expires time.Time `json:"expires"`
}

type tufKey struct {
	KeyType string `json:"keytype"`
	Scheme  string `json:"scheme"`
	KeyVal  struct {
		Public string `json:"public"`
	} `json:"keyval"`
}

type role struct {
	KeyIDs    []string `json:"keyids"`
	Threshold int      `json:"threshold"`
}

type rootSigned struct {
	common
	ConsistentSnapshot bool              `json:"consistent_snapshot"`
	Keys               map[string]tufKey `json:"keys"`
	Roles              map[string]role   `json:"roles"`
}

type fileMeta struct {
	Version int64             `json:"version"`
	Length  int64             `json:"length"`
	Hashes  map[string]string `json:"hashes"`
}

type metaSigned struct {
	common
	Meta map[string]fileMeta `json:"meta"`
}

type targetsSigned struct {
	common
	Targets map[string]fileMeta `json:"targets"`
}

// check compares b with the length and sha256 the metadata lists (when
// it lists them).
func (m fileMeta) check(b []byte) error {
	if m.Length > 0 && int64(len(b)) != m.Length {
		return fmt.Errorf("length %d, want %d", len(b), m.Length)
	}
	if h := m.Hashes["sha256"]; h != "" {
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != h {
			return errors.New("sha256 does not match")
		}
	}
	return nil
}

func parseMeta[T any](raw []byte, typ string) (*envelope[T], error) {
	var e struct {
		Signed     json.RawMessage `json:"signed"`
		Signatures []signature     `json:"signatures"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, err
	}
	var c common
	if err := json.Unmarshal(e.Signed, &c); err != nil {
		return nil, err
	}
	if c.Type != typ {
		return nil, fmt.Errorf("metadata type %q, want %q", c.Type, typ)
	}
	out := &envelope[T]{Signatures: e.Signatures}
	if err := json.Unmarshal(e.Signed, &out.Signed); err != nil {
		return nil, err
	}
	canon, err := canonicalJSON(e.Signed)
	if err != nil {
		return nil, err
	}
	out.raw = canon
	return out, nil
}

// verify checks that a threshold of the role's keys signed canon.
func (r *rootSigned) verify(canon []byte, sigs []signature, roleName string) error {
	rl, ok := r.Roles[roleName]
	if !ok || rl.Threshold < 1 {
		return fmt.Errorf("no role %q", roleName)
	}
	good := map[string]bool{}
	for _, s := range sigs {
		if good[s.KeyID] || !slices.Contains(rl.KeyIDs, s.KeyID) {
			continue
		}
		k, ok := r.Keys[s.KeyID]
		if !ok {
			continue
		}
		pub, err := k.public()
		if err != nil {
			continue
		}
		sig, err := hex.DecodeString(s.Sig)
		if err != nil {
			continue
		}
		if verifyBytes(pub, canon, sig) {
			good[s.KeyID] = true
		}
	}
	if len(good) < rl.Threshold {
		return fmt.Errorf("%d of %d signatures needed", len(good), rl.Threshold)
	}
	return nil
}

func (k tufKey) public() (crypto.PublicKey, error) {
	switch k.KeyType {
	case "ed25519":
		b, err := hex.DecodeString(k.KeyVal.Public)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, errors.New("bad ed25519 key")
		}
		return ed25519.PublicKey(b), nil
	case "ecdsa", "ecdsa-sha2-nistp256", "rsa":
		b, _ := pem.Decode([]byte(k.KeyVal.Public))
		if b == nil {
			return nil, errors.New("bad PEM key")
		}
		return x509.ParsePKIXPublicKey(b.Bytes)
	}
	return nil, fmt.Errorf("key type %q", k.KeyType)
}

// verifyBytes verifies sig over msg (SHA-256 for ECDSA and RSA).
func verifyBytes(pub crypto.PublicKey, msg, sig []byte) bool {
	switch k := pub.(type) {
	case ed25519.PublicKey:
		return ed25519.Verify(k, msg, sig)
	case *ecdsa.PublicKey:
		h := sha256.Sum256(msg)
		return ecdsa.VerifyASN1(k, h[:], sig)
	case *rsa.PublicKey:
		h := sha256.Sum256(msg)
		return rsa.VerifyPSS(k, crypto.SHA256, h[:], sig, nil) == nil || rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) == nil
	}
	return false
}

// canonicalJSON is the OLPC canonical form TUF signs: keys sorted, no
// whitespace, strings escaping only the quote and the backslash, integers
// only.
func canonicalJSON(raw []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := writeCanonical(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeCanonical(b *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case json.Number:
		if _, err := strconv.ParseInt(string(x), 10, 64); err != nil {
			return fmt.Errorf("canonical JSON: %s is not an integer", x)
		}
		b.WriteString(string(x))
	case string:
		b.WriteByte('"')
		for i := 0; i < len(x); i++ {
			if x[i] == '"' || x[i] == '\\' {
				b.WriteByte('\\')
			}
			b.WriteByte(x[i])
		}
		b.WriteByte('"')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonical(b, k) // a string: cannot fail
			b.WriteByte(':')
			if err := writeCanonical(b, x[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("canonical JSON: %T", v)
	}
	return nil
}
