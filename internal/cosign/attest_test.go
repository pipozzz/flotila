package cosign

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
)

// The DSSE spec's example of the pre-authentication encoding.
func TestPAE(t *testing.T) {
	got := string(PAE("http://example.com/HelloWorld", []byte("hello world")))
	if got != "DSSEv1 29 http://example.com/HelloWorld 11 hello world" {
		t.Fatal(got)
	}
}

func statementFor(digest, predicate, marker string) []byte {
	b, _ := json.Marshal(map[string]any{"_type": StatementV1, "predicateType": predicate,
		"subject":   []any{map[string]any{"name": "x/y", "digest": map[string]string{"sha256": strings.TrimPrefix(digest, "sha256:")}}},
		"predicate": map[string]any{"marker": marker}})
	return b
}

// Attestations are stored as cosign stores them, verify with the signing
// key only, replace their own earlier ones and unsigned ones, keep other
// keys' and other predicate types', and never count for another digest.
func TestAttestAndVerify(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	c := &registry.Client{}
	ctx := context.Background()
	img := reg.Host() + "/acme/web:1"
	digest := reg.PutImage("acme/web", "1", []byte(`{"schemaVersion":2,"layers":[]}`))
	const slsa = "https://slsa.dev/provenance/v1"

	priv, pubPEM, _ := GenerateKey()
	k, _ := ParsePrivateKey(priv)
	pub, _ := ParsePublicKey(pubPEM)
	keys := []Key{{Name: "flotila", Pub: pub}}
	if _, err := VerifyAttestation(ctx, c, img, digest, slsa, keys); err == nil || !strings.Contains(err.Error(), "no https://slsa.dev/provenance/v1 attestation") {
		t.Fatalf("none: %v", err)
	}
	// A statement about another digest is refused.
	if err := Attest(ctx, c, img, digest, statementFor("sha256:"+strings.Repeat("a", 64), slsa, "x"), k); err == nil {
		t.Fatal("other digest attested")
	}
	// Unsigned: listed, not verified.
	if err := Attest(ctx, c, img, digest, statementFor(digest, slsa, "unsigned"), nil); err != nil {
		t.Fatal(err)
	}
	if as, err := Attestations(ctx, c, img, digest, slsa, keys); err != nil || len(as) != 1 || as[0].Signed || as[0].Key != "" {
		t.Fatalf("unsigned: %+v %v", as, err)
	}
	if _, err := VerifyAttestation(ctx, c, img, digest, slsa, keys); err == nil || !strings.Contains(err.Error(), "signed by a trusted key") {
		t.Fatalf("unsigned verified: %v", err)
	}
	// Signed: replaces the unsigned one.
	if err := Attest(ctx, c, img, digest, statementFor(digest, slsa, "one"), k); err != nil {
		t.Fatal(err)
	}
	a, err := VerifyAttestation(ctx, c, img, digest, slsa, keys)
	if err != nil || a.Key != "flotila" || !strings.Contains(string(a.Statement), `"one"`) {
		t.Fatalf("verify: %+v %v", a, err)
	}
	if as, _ := Attestations(ctx, c, img, digest, "", nil); len(as) != 1 {
		t.Fatalf("unsigned not replaced: %d", len(as))
	}
	// The layout cosign reads: the .att tag, a DSSE layer with the
	// predicate type, a signature over the PAE.
	raw, _, err := c.Manifest(ctx, img, AttestationTag(digest))
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	json.Unmarshal(raw, &m)
	if len(m.Layers) != 1 || m.Layers[0].MediaType != EnvelopeType || m.Layers[0].Annotations[PredicateAnnotation] != slsa {
		t.Fatalf("manifest: %s", raw)
	}
	blob, _ := c.Blob(ctx, img, m.Layers[0].Digest)
	var env Envelope
	json.Unmarshal(blob, &env)
	st, _ := base64.StdEncoding.DecodeString(env.Payload)
	if env.PayloadType != InTotoPayloadType || len(env.Signatures) != 1 || !verifySig(pub, PAE(env.PayloadType, st), env.Signatures[0].Sig) {
		t.Fatalf("envelope: %s", blob)
	}

	// Another key's attestation and another predicate type stay; the
	// same key's newer one replaces its older one.
	priv2, pub2PEM, _ := GenerateKey()
	k2, _ := ParsePrivateKey(priv2)
	pub2, _ := ParsePublicKey(pub2PEM)
	if err := Attest(ctx, c, img, digest, statementFor(digest, slsa, "ci"), k2); err != nil {
		t.Fatal(err)
	}
	if err := Attest(ctx, c, img, digest, statementFor(digest, "https://cyclonedx.org/bom", "sbom"), k); err != nil {
		t.Fatal(err)
	}
	if err := Attest(ctx, c, img, digest, statementFor(digest, slsa, "two"), k); err != nil {
		t.Fatal(err)
	}
	all, _ := Attestations(ctx, c, img, digest, "", nil)
	if len(all) != 3 {
		t.Fatalf("attestations: %d", len(all))
	}
	if a, err := VerifyAttestation(ctx, c, img, digest, slsa, keys); err != nil || !strings.Contains(string(a.Statement), `"two"`) {
		t.Fatalf("newer: %+v %v", a, err)
	}
	if a, err := VerifyAttestation(ctx, c, img, digest, slsa, []Key{{Name: "ci", Pub: pub2}}); err != nil || a.Key != "ci" || !strings.Contains(string(a.Statement), `"ci"`) {
		t.Fatalf("ci key: %+v %v", a, err)
	}
	// Another image's digest has none.
	d2 := reg.PutImage("acme/web", "2", []byte(`{"schemaVersion":2,"layers":[{}]}`))
	if _, err := VerifyAttestation(ctx, c, reg.Host()+"/acme/web:2", d2, slsa, keys); err == nil {
		t.Fatal("other digest verified")
	}
	// A statement copied under another digest's tag does not count.
	reg.Tag("acme/web", AttestationTag(d2), mustDigest(t, c, img, AttestationTag(digest)))
	if _, err := VerifyAttestation(ctx, c, reg.Host()+"/acme/web:2", d2, slsa, keys); err == nil {
		t.Fatal("copied attestation verified")
	}
}

func mustDigest(t *testing.T, c *registry.Client, img, tag string) string {
	t.Helper()
	raw, _, err := c.Manifest(context.Background(), img, tag)
	if err != nil {
		t.Fatal(err)
	}
	return registry.DigestOf(raw)
}
