package cosign

import (
	"context"
	"strings"
	"testing"

	"encoding/json"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/registry/regtest"
	"github.com/pipozzz/flotila/internal/sigstore"
	"os"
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
	if _, err := Verify(ctx, c, img, Policy{Keys: keys}); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("unsigned: %v", err)
	}
	if err := Attach(ctx, c, img, digest, k); err != nil {
		t.Fatal(err)
	}
	v, err := Verify(ctx, c, img, Policy{Keys: keys})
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
	if v, err := Verify(ctx, c, img, Policy{Keys: []Key{{Name: "other", Pub: pub2}}}); err != nil || v.Key != "other" {
		t.Fatalf("second key: %+v %v", v, err)
	}
	if v, err := Verify(ctx, c, img, Policy{Keys: keys}); err != nil || v.Key != "project" {
		t.Fatalf("first key kept: %+v %v", v, err)
	}
	// An untrusted key, and a tag moved to an unsigned image.
	_, pub3PEM, _ := GenerateKey()
	pub3, _ := ParsePublicKey(pub3PEM)
	if _, err := Verify(ctx, c, img, Policy{Keys: []Key{{Name: "x", Pub: pub3}}}); err == nil || !strings.Contains(err.Error(), "trusted key") {
		t.Fatalf("untrusted: %v", err)
	}
	reg.PutImage("acme/web", "1", []byte(`{"schemaVersion":2,"layers":[{}]}`))
	if _, err := Verify(ctx, c, img, Policy{Keys: keys}); err == nil {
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
	if _, err := Verify(ctx, c, reg.Host()+"/acme/web:copy", Policy{Keys: keys}); err == nil {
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

// A cosign 3 keyless signature: testdata holds cosign v3.0.5's image index
// and the Sigstore bundle signing it, attached as a referrer (the tag
// fallback, as on registries without the referrers API).
func TestVerifyKeylessBundle(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	c := &registry.Client{}
	ctx := context.Background()
	index, _ := os.ReadFile("testdata/index.json")
	bm, _ := os.ReadFile("testdata/bundle.manifest.json")
	bundle, _ := os.ReadFile("testdata/bundle.json")
	img := reg.Host() + "/sigstore/cosign:v3.0.5"
	digest := reg.PutImage("sigstore/cosign", "v3.0.5", index)
	id := sigstore.Identity{Issuer: "https://accounts.google.com", Subject: `keyless@projectsigstore\.iam\.gserviceaccount\.com`}
	if _, err := Verify(ctx, c, img, Policy{Identities: []sigstore.Identity{id}}); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("unsigned: %v", err)
	}
	if _, err := c.PutBlob(ctx, img, bundle); err != nil {
		t.Fatal(err)
	}
	if err := c.PutManifest(ctx, img, registry.DigestOf(bm), "application/vnd.oci.image.manifest.v1+json", bm); err != nil {
		t.Fatal(err)
	}
	refs, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": []any{
		map[string]any{"mediaType": "application/vnd.oci.image.manifest.v1+json", "digest": registry.DigestOf(bm), "size": len(bm),
			"artifactType": "application/vnd.dev.sigstore.bundle.v0.3+json"}}})
	if err := c.PutManifest(ctx, img, strings.Replace(digest, ":", "-", 1), "application/vnd.oci.image.index.v1+json", refs); err != nil {
		t.Fatal(err)
	}
	v, err := Verify(ctx, c, img, Policy{Identities: []sigstore.Identity{id}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Digest != digest || v.Identity != "keyless@projectsigstore.iam.gserviceaccount.com" || v.Issuer != id.Issuer {
		t.Fatalf("%+v", v)
	}
	// Another identity, or only keys: not verified, with the reason.
	other := sigstore.Identity{Issuer: "https://token.actions.githubusercontent.com", Subject: ".+"}
	if _, err := Verify(ctx, c, img, Policy{Identities: []sigstore.Identity{other}}); err == nil || !strings.Contains(err.Error(), "not a trusted identity") {
		t.Fatalf("other identity: %v", err)
	}
}

// A multi-platform build's index is signed with each platform's image.
func TestAttachAllIndex(t *testing.T) {
	reg := regtest.New()
	defer reg.Close()
	c := &registry.Client{}
	ctx := context.Background()
	repo := reg.Host() + "/acme/web"
	idx, kids := reg.PutIndex("acme/web", "1", map[string][]byte{
		"linux/amd64": []byte(`{"schemaVersion":2,"layers":[{"size":1}]}`),
		"linux/arm64": []byte(`{"schemaVersion":2,"layers":[{"size":2}]}`)})
	priv, pubPEM, _ := GenerateKey()
	k, _ := ParsePrivateKey(priv)
	pub, _ := ParsePublicKey(pubPEM)
	signed, err := AttachAll(ctx, c, repo+":1", idx, k)
	if err != nil || len(signed) != 3 || signed[0] != idx {
		t.Fatalf("signed %v %v", signed, err)
	}
	pol := Policy{Keys: []Key{{Name: "project", Pub: pub}}}
	for _, ref := range []string{repo + ":1", repo + "@" + kids["linux/amd64"], repo + "@" + kids["linux/arm64"]} {
		if v, err := Verify(ctx, c, ref, pol); err != nil || v.Key != "project" {
			t.Fatalf("%s: %+v %v", ref, v, err)
		}
	}
	// A single image: just itself.
	one := reg.PutImage("acme/web", "2", []byte(`{"schemaVersion":2,"layers":[]}`))
	if signed, err := AttachAll(ctx, c, repo+":2", one, k); err != nil || len(signed) != 1 {
		t.Fatalf("single: %v %v", signed, err)
	}
}
