package cosign

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/registry"
)

// Attestations the way `cosign attest --key` stores them: an in-toto
// Statement wrapped in a DSSE envelope, the envelope a layer of the
// manifest tagged sha256-<hex>.att in the image's repository, the
// statement's predicate type in the layer's annotations. Attestations
// made here verify with `cosign verify-attestation --key`.

const (
	// EnvelopeType is the media type of an attestation layer.
	EnvelopeType = "application/vnd.dsse.envelope.v1+json"
	// InTotoPayloadType is the DSSE payload type of an in-toto Statement.
	InTotoPayloadType = "application/vnd.in-toto+json"
	// PredicateAnnotation holds a layer's predicate type.
	PredicateAnnotation = "predicateType"
	// StatementV1 is the in-toto Statement's _type.
	StatementV1 = "https://in-toto.io/Statement/v1"
	maxEnvelope = 1 << 20
)

// AttestationTag is the tag cosign stores an image digest's attestations under.
func AttestationTag(digest string) string { return strings.Replace(digest, ":", "-", 1) + ".att" }

// Envelope is a DSSE envelope.
type Envelope struct {
	PayloadType string        `json:"payloadType"`
	Payload     string        `json:"payload"` // base64
	Signatures  []EnvelopeSig `json:"signatures"`
}

// EnvelopeSig is one signature of an envelope.
type EnvelopeSig struct {
	KeyID string `json:"keyid"`
	Sig   string `json:"sig"` // base64
}

// PAE is DSSE's pre-authentication encoding of a payload: what is signed.
func PAE(payloadType string, payload []byte) []byte {
	var b bytes.Buffer
	b.WriteString("DSSEv1 ")
	b.WriteString(strconv.Itoa(len(payloadType)))
	b.WriteByte(' ')
	b.WriteString(payloadType)
	b.WriteByte(' ')
	b.WriteString(strconv.Itoa(len(payload)))
	b.WriteByte(' ')
	b.Write(payload)
	return b.Bytes()
}

// SignStatement wraps an in-toto statement in an envelope signed with k;
// nil k leaves it unsigned (a record, not a proof).
func SignStatement(k *ecdsa.PrivateKey, statement []byte) (Envelope, error) {
	env := Envelope{PayloadType: InTotoPayloadType, Payload: base64.StdEncoding.EncodeToString(statement), Signatures: []EnvelopeSig{}}
	if k == nil {
		return env, nil
	}
	h := sha256.Sum256(PAE(InTotoPayloadType, statement))
	sig, err := ecdsa.SignASN1(rand.Reader, k, h[:])
	if err != nil {
		return env, err
	}
	env.Signatures = append(env.Signatures, EnvelopeSig{Sig: base64.StdEncoding.EncodeToString(sig)})
	return env, nil
}

// statementHead is what is checked of a statement.
type statementHead struct {
	Type    string `json:"_type"`
	Subject []struct {
		Name   string            `json:"name"`
		Digest map[string]string `json:"digest"`
	} `json:"subject"`
	PredicateType string `json:"predicateType"`
}

// covers reports whether the statement's subjects name digest.
func (s statementHead) covers(digest string) bool {
	hexd := strings.TrimPrefix(digest, "sha256:")
	for _, sub := range s.Subject {
		if sub.Digest["sha256"] == hexd {
			return true
		}
	}
	return false
}

// Attestation is one attestation of an image digest.
type Attestation struct {
	PredicateType string
	Statement     []byte // the in-toto statement (JSON)
	Envelope      Envelope
	// Key is the trusted key whose signature verified ("" when none did).
	Key string
	// Signed: the envelope carries at least one signature.
	Signed bool
}

// readAttestations reads the .att manifest of digest; nil when there is none.
func readAttestations(ctx context.Context, c *registry.Client, image, digest string) (*manifest, error) {
	raw, _, err := c.Manifest(ctx, image, AttestationTag(digest))
	if errors.Is(err, registry.ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("attestation manifest: %w", err)
	}
	return &m, nil
}

// Attestations lists the attestations of the image at digest whose
// predicate type is predicateType ("" = any) and whose statement names
// the digest, each with the first of keys that verified it. Layers that
// are not envelopes, too large or unreadable are left out.
func Attestations(ctx context.Context, c *registry.Client, image, digest, predicateType string, keys []Key) ([]Attestation, error) {
	m, err := readAttestations(ctx, c, image, digest)
	if err != nil || m == nil {
		return nil, err
	}
	var out []Attestation
	for _, l := range m.Layers {
		if l.MediaType != EnvelopeType || l.Size > maxEnvelope {
			continue
		}
		if predicateType != "" && l.Annotations[PredicateAnnotation] != "" && l.Annotations[PredicateAnnotation] != predicateType {
			continue
		}
		b, err := c.Blob(ctx, image, l.Digest)
		if err != nil {
			continue
		}
		var env Envelope
		if json.Unmarshal(b, &env) != nil || env.PayloadType != InTotoPayloadType {
			continue
		}
		st, err := base64.StdEncoding.DecodeString(env.Payload)
		if err != nil {
			continue
		}
		var head statementHead
		if json.Unmarshal(st, &head) != nil || !head.covers(digest) {
			continue
		}
		if predicateType != "" && head.PredicateType != predicateType {
			continue
		}
		a := Attestation{PredicateType: head.PredicateType, Statement: st, Envelope: env, Signed: len(env.Signatures) > 0}
		pae := PAE(env.PayloadType, st)
	keys:
		for _, k := range keys {
			for _, s := range env.Signatures {
				if verifySig(k.Pub, pae, s.Sig) {
					a.Key = k.Name
					break keys
				}
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// VerifyAttestation finds an attestation of the image at digest with the
// predicate type, signed by one of keys.
func VerifyAttestation(ctx context.Context, c *registry.Client, image, digest, predicateType string, keys []Key) (*Attestation, error) {
	if len(keys) == 0 {
		return nil, errors.New("no trusted keys")
	}
	as, err := Attestations(ctx, c, image, digest, predicateType, keys)
	if err != nil {
		return nil, err
	}
	for i := range as {
		if as[i].Key != "" {
			return &as[i], nil
		}
	}
	if len(as) == 0 {
		return nil, fmt.Errorf("%s (%s) has no %s attestation", image, short(digest), predicateType)
	}
	return nil, fmt.Errorf("%s (%s) has no %s attestation signed by a trusted key", image, short(digest), predicateType)
}

// Attest stores a statement about the image at digest as an attestation,
// signed with k (nil: unsigned). Earlier attestations of the same
// predicate type that k signed, and unsigned ones, are replaced, like cosign attest --replace; others stay.
func Attest(ctx context.Context, c *registry.Client, image, digest string, statement []byte, k *ecdsa.PrivateKey) error {
	var head statementHead
	if err := json.Unmarshal(statement, &head); err != nil {
		return fmt.Errorf("statement: %w", err)
	}
	if head.Type != StatementV1 || head.PredicateType == "" || !head.covers(digest) {
		return errors.New("statement: an in-toto Statement v1 naming the image's digest")
	}
	env, err := SignStatement(k, statement)
	if err != nil {
		return err
	}
	eb, _ := json.Marshal(env)
	if len(eb) > maxEnvelope {
		return errors.New("attestation: envelope too large")
	}
	old, err := readAttestations(ctx, c, image, digest)
	if err != nil {
		return err
	}
	if old == nil {
		old = &manifest{}
	}
	ed, err := c.PutBlob(ctx, image, eb)
	if err != nil {
		return err
	}
	layers := []descriptor{}
	for _, l := range old.Layers {
		if l.Digest == ed || l.MediaType == EnvelopeType && l.Annotations[PredicateAnnotation] == head.PredicateType && replaces(ctx, c, image, l, k) {
			continue
		}
		layers = append(layers, l)
	}
	layers = append(layers, descriptor{MediaType: EnvelopeType, Size: len(eb), Digest: ed,
		Annotations: map[string]string{SignatureAnnotation: "", PredicateAnnotation: head.PredicateType}})
	diffIDs := make([]string, len(layers))
	for i, l := range layers {
		diffIDs[i] = l.Digest
	}
	cfg, _ := json.Marshal(map[string]any{"architecture": "", "os": "", "config": map[string]any{},
		"rootfs": map[string]any{"type": "layers", "diff_ids": diffIDs}})
	cd, err := c.PutBlob(ctx, image, cfg)
	if err != nil {
		return err
	}
	out, _ := json.Marshal(manifest{SchemaVersion: 2, MediaType: manifestType,
		Config: descriptor{MediaType: configType, Size: len(cfg), Digest: cd}, Layers: layers})
	return c.PutManifest(ctx, image, AttestationTag(digest), manifestType, out)
}

// replaces reports whether an earlier attestation layer is one a new one
// made with k takes the place of: unsigned, or signed by k.
func replaces(ctx context.Context, c *registry.Client, image string, l descriptor, k *ecdsa.PrivateKey) bool {
	if l.Size > maxEnvelope {
		return false
	}
	b, err := c.Blob(ctx, image, l.Digest)
	if err != nil {
		return false
	}
	var env Envelope
	if json.Unmarshal(b, &env) != nil {
		return false
	}
	if len(env.Signatures) == 0 {
		return true // an unsigned record proves nothing: always replaced
	}
	if k == nil {
		return false
	}
	st, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return false
	}
	pae := PAE(env.PayloadType, st)
	for _, s := range env.Signatures {
		if verifySig(&k.PublicKey, pae, s.Sig) {
			return true
		}
	}
	return false
}
