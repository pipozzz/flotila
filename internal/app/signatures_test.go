package app

import (
	"strings"
	"testing"
)

const testPub = "-----BEGIN PUBLIC KEY-----\nMFkw\n-----END PUBLIC KEY-----"

func TestSignaturePolicy(t *testing.T) {
	p := &Project{Name: "shop", Environments: []string{"staging", "prod"}}
	for _, tc := range []struct {
		sp  SignaturePolicy
		err string
	}{
		{SignaturePolicy{Require: true}, "needs a trusted key"},
		{SignaturePolicy{Require: true, SignBuilds: true}, ""},
		{SignaturePolicy{Require: true, Keys: []TrustedKey{{Name: "ci", PublicKey: testPub}}}, ""},
		{SignaturePolicy{Keys: []TrustedKey{{Name: "flotila", PublicKey: testPub}}}, "key name"},
		{SignaturePolicy{Keys: []TrustedKey{{Name: "ci", PublicKey: testPub}, {Name: "ci", PublicKey: testPub}}}, "twice"},
		{SignaturePolicy{Keys: []TrustedKey{{Name: "ci", PublicKey: "x"}}}, "PEM"},
		{SignaturePolicy{SignBuilds: true, Environments: []string{"qa"}}, "no environment"},
	} {
		p.Signatures = &tc.sp
		err := p.Validate()
		if (tc.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%+v: %v, want %q", tc.sp, err, tc.err)
		}
	}
	sp := &SignaturePolicy{Require: true, Environments: []string{"prod"}}
	if !sp.Applies("prod") || sp.Applies("staging") || (&SignaturePolicy{Require: true}).Applies("x") == false || (*SignaturePolicy)(nil).Applies("prod") {
		t.Fatal("Applies")
	}
}

func TestImageRef(t *testing.T) {
	a := &App{Image: "r.example.com/web:1"}
	if a.ImageRef() != a.Image {
		t.Fatal("unchecked image pinned")
	}
	a.Signature = &ImageCheck{Image: "r.example.com/web:1", Digest: "sha256:ab"}
	if a.ImageRef() != "r.example.com/web:1@sha256:ab" {
		t.Fatal(a.ImageRef())
	}
	a.Image = "r.example.com/web:2" // changed since the check
	if a.ImageRef() != "r.example.com/web:2" {
		t.Fatal(a.ImageRef())
	}
	a.Image, a.Signature.Image = "r.example.com/web@sha256:cd", "r.example.com/web@sha256:cd"
	if a.ImageRef() != "r.example.com/web@sha256:ab" {
		t.Fatal(a.ImageRef())
	}
}
