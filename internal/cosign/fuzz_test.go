package cosign

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// FuzzParseKeys: PEM keys from a project's signature settings parse or
// fail cleanly; a public key that parses checks signatures without a
// panic, and a private key that parses signs what its public key checks.
func FuzzParseKeys(f *testing.F) {
	priv, pub, err := GenerateKey()
	if err != nil {
		f.Fatal(err)
	}
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(edPub)
	ed := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	for _, s := range []string{pub, priv, ed, "", "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n",
		"-----BEGIN PRIVATE KEY-----\n-----END PRIVATE KEY-----\n", "-----BEGIN PUBLIC KEY-----\n", pub[:len(pub)/2]} {
		f.Add(s, "MEUCIQ==")
	}
	f.Fuzz(func(t *testing.T, text, sig string) {
		if len(text)+len(sig) > 64<<10 {
			t.Skip()
		}
		pl := Payload("ghcr.io/acme/shop:1.0", "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
		if k, err := ParsePublicKey(text); err == nil {
			verifySig(k, pl, sig)
		}
		if k, err := ParsePrivateKey(text); err == nil {
			s, err := Sign(k, pl)
			if err != nil {
				t.Fatal(err)
			}
			if !verifySig(&k.PublicKey, pl, s) {
				t.Fatal("own signature does not verify")
			}
		}
	})
}
