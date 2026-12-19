package sigstore

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func trustedRoot(t *testing.T) *TrustedRoot {
	t.Helper()
	tr, err := ParseTrustedRoot(EmbeddedTrustedRoot)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// testdata/classic.*: cosign v2.4.1's own image signature, made keyless by
// its release workflow (a Google service account), stored as
// sha256-<hex>.sig.
func TestVerifyClassic(t *testing.T) {
	tr := trustedRoot(t)
	raw, _ := os.ReadFile("testdata/classic.sig.json")
	payload, _ := os.ReadFile("testdata/classic.payload")
	var m struct {
		Layers []struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	a := m.Layers[1].Annotations // the keyless one (layer 0 is signed with a key)
	sig, cert, bundle := a["dev.cosignproject.cosign/signature"], a["dev.sigstore.cosign/certificate"], a["dev.sigstore.cosign/bundle"]
	google := Identity{Issuer: "https://accounts.google.com", Subject: `keyless@projectsigstore\.iam\.gserviceaccount\.com`}
	res, err := tr.VerifyClassic(payload, sig, cert, bundle, []Identity{google})
	if err != nil {
		t.Fatal(err)
	}
	if res.Subject != "keyless@projectsigstore.iam.gserviceaccount.com" || res.Issuer != "https://accounts.google.com" || res.LogIndex == 0 || res.Time.Year() != 2024 {
		t.Fatalf("%+v", res)
	}
	for name, ids := range map[string][]Identity{
		"other subject": {{Issuer: google.Issuer, Subject: `someone@example\.com`}},
		"other issuer":  {{Issuer: "https://token.actions.githubusercontent.com", Subject: google.Subject}},
		"partial match": {{Issuer: google.Issuer, Subject: `keyless`}},
		"none":          nil,
	} {
		if _, err := tr.VerifyClassic(payload, sig, cert, bundle, ids); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	// Another payload, or a bundle of another entry, does not verify.
	if _, err := tr.VerifyClassic(bytes.Replace(payload, []byte("v2.4.1"), []byte("v2.4.2"), 1), sig, cert, bundle, []Identity{google}); err == nil {
		t.Error("changed payload verified")
	}
	if _, err := tr.VerifyClassic(payload, sig, cert, strings.Replace(bundle, `"logIndex":`, `"logIndex":1`, 1), []Identity{google}); err == nil {
		t.Error("changed log entry verified")
	}
	if _, err := tr.VerifyClassic(payload, sig, cert, "", []Identity{google}); err == nil {
		t.Error("no log entry verified")
	}
}

// testdata/bundle.json: a cosign 3 bundle (DSSE, keyless, the same Google
// service account) of cosign v3.0.5's image index.
func TestVerifyBundle(t *testing.T) {
	tr := trustedRoot(t)
	raw, _ := os.ReadFile("testdata/bundle.json")
	const digest = "be924970ba7438c22e18067dec5637946d6566eac711f5bedd1584e7137008fb"
	var subject string
	{
		var b bundleJSON
		json.Unmarshal(raw, &b)
		_, subject = certIdentityOf(t, b.VerificationMaterial.Certificate.RawBytes)
	}
	sa := Identity{Issuer: "https://accounts.google.com", Subject: `keyless@projectsigstore\.iam\.gserviceaccount\.com`}
	res, err := tr.VerifyBundle(raw, digest, []Identity{sa}, nil)
	if err != nil {
		t.Fatalf("%v (subject %s)", err, subject)
	}
	if res.Subject != subject || res.Issuer != sa.Issuer || res.Time.Year() != 2026 {
		t.Fatalf("%+v", res)
	}
	if _, err := tr.VerifyBundle(raw, strings.Repeat("0", 64), []Identity{sa}, nil); err == nil {
		t.Error("another digest verified")
	}
	if _, err := tr.VerifyBundle(raw, digest, []Identity{{Issuer: "https://token.actions.githubusercontent.com", Subject: `.+`}}, nil); err == nil {
		t.Error("another identity verified")
	}
	if _, err := tr.VerifyBundle(bytes.Replace(raw, []byte(`"integratedTime":"`), []byte(`"integratedTime":"1`), 1), digest, []Identity{sa}, nil); err == nil {
		t.Error("changed log entry verified")
	}
}

func certIdentityOf(t *testing.T, der []byte) (string, string) {
	t.Helper()
	c, err := parseDER(der)
	if err != nil {
		t.Fatal(err)
	}
	return CertIdentity(c)
}

// testdata/github2021.*: a 2021 signature of cosign's image by its GitHub
// Actions workflow: a URI subject, the v1 issuer extension, the first
// Fulcio CA and a rekord log entry.
func TestVerifyClassicGitHub(t *testing.T) {
	tr := trustedRoot(t)
	raw, _ := os.ReadFile("testdata/github2021.sig.json")
	payload, _ := os.ReadFile("testdata/github2021.payload")
	var m struct {
		Layers []struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"layers"`
	}
	json.Unmarshal(raw, &m)
	a := m.Layers[0].Annotations
	id := Identity{Issuer: "https://token.actions.githubusercontent.com", Subject: `https://github\.com/sigstore/cosign/\.github/workflows/github-oidc\.yaml@refs/heads/main`}
	res, err := tr.VerifyClassic(payload, a["dev.cosignproject.cosign/signature"], a["dev.sigstore.cosign/certificate"], a["dev.sigstore.cosign/bundle"], []Identity{id})
	if err != nil {
		t.Fatal(err)
	}
	if res.Subject != "https://github.com/sigstore/cosign/.github/workflows/github-oidc.yaml@refs/heads/main" || res.Time.Year() != 2021 {
		t.Fatalf("%+v", res)
	}
}
