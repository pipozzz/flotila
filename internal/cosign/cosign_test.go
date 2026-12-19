package cosign

import (
	"context"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
)

func TestSignAndVerify(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	reg.User, reg.Pass = "u", "p"
	c := &registry.Client{Auth: func(string) (string, string) { return "u", "p" }}
	ctx := context.Background()
	img := reg.Host() + "/acme/web:1"
	digest := reg.PutImage("acme/web", "1", []byte(`{"schemaVersion":2,"layers":[]}`))

	priv, pubPEM, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	k, err := ParsePrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParsePublicKey(pubPEM)
	if err != nil {
		t.Fatal(err)
	}
	keys := []Key{{Name: "project", Pub: pub}}
	if _, err := Verify(ctx, c, img, keys); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("unsigned: %v", err)
	}
	if err := Attach(ctx, c, img, digest, k); err != nil {
		t.Fatal(err)
	}
	v, err := Verify(ctx, c, img, keys)
	if err != nil || v.Digest != digest || v.Key != "project" {
		t.Fatalf("verify: %+v %v", v, err)
	}
	// A second key's signature is added next to the first.
	priv2, pub2PEM, _ := GenerateKey()
	k2, _ := ParsePrivateKey(priv2)
	pub2, _ := ParsePublicKey(pub2PEM)
	if err := Attach(ctx, c, img, digest, k2); err != nil {
		t.Fatal(err)
	}
	if v, err := Verify(ctx, c, img, []Key{{Name: "other", Pub: pub2}}); err != nil || v.Key != "other" {
		t.Fatalf("second key: %+v %v", v, err)
	}
	if v, err := Verify(ctx, c, img, keys); err != nil || v.Key != "project" {
		t.Fatalf("first key kept: %+v %v", v, err)
	}
	// An untrusted key, and a tag moved to an unsigned image.
	_, pub3PEM, _ := GenerateKey()
	pub3, _ := ParsePublicKey(pub3PEM)
	if _, err := Verify(ctx, c, img, []Key{{Name: "x", Pub: pub3}}); err == nil || !strings.Contains(err.Error(), "trusted key") {
		t.Fatalf("untrusted: %v", err)
	}
	reg.PutImage("acme/web", "1", []byte(`{"schemaVersion":2,"layers":[{}]}`))
	if _, err := Verify(ctx, c, img, keys); err == nil {
		t.Fatal("moved tag verified")
	}
	// The signature of another repository does not count for this one.
	d2 := reg.PutImage("acme/other", "1", []byte(`{"schemaVersion":2,"layers":[]}`))
	if err := Attach(ctx, c, reg.Host()+"/acme/other:1", d2, k); err != nil {
		t.Fatal(err)
	}
	raw, _, err := c.Manifest(ctx, reg.Host()+"/acme/other:1", SignatureTag(d2))
	if err != nil {
		t.Fatal(err)
	}
	reg.PutImage("acme/web", "copy", []byte(`{"schemaVersion":2,"layers":[]}`)) // the digest of acme/other:1
	if err := c.PutManifest(ctx, reg.Host()+"/acme/web", SignatureTag(d2), "application/vnd.oci.image.manifest.v1+json", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, c, reg.Host()+"/acme/web:copy", keys); err == nil {
		t.Fatal("a signature copied from another repository verified")
	}
	// Re-signing with the same key replaces its signature.
	if err := Attach(ctx, c, reg.Host()+"/acme/other:1", d2, k); err != nil {
		t.Fatal(err)
	}
	raw2, _, _ := c.Manifest(ctx, reg.Host()+"/acme/other:1", SignatureTag(d2))
	if strings.Count(string(raw2), SignatureAnnotation) != 1 {
		t.Fatalf("re-sign: %s", raw2)
	}
}

func TestParsePublicKey(t *testing.T) {
	if _, err := ParsePublicKey("nope"); err == nil {
		t.Fatal("garbage accepted")
	}
	if Payload("ghost:5", "sha256:ab") == nil || !strings.Contains(string(Payload("ghost:5", "sha256:ab")), `"docker-reference":"index.docker.io/library/ghost"`) {
		t.Fatalf("payload %s", Payload("ghost:5", "sha256:ab"))
	}
}
