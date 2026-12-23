package sigstore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const maxFuzzInput = 64 << 10

func seedFile(f *testing.F, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		f.Fatal(err)
	}
	return b
}

// classicSeed is the keyless layer of testdata/classic.sig.json: payload,
// signature, certificate and bundle as cosign stores them.
func classicSeed(f *testing.F) (payload []byte, sig, cert, bundle string) {
	var m struct {
		Layers []struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(seedFile(f, "testdata/classic.sig.json"), &m); err != nil {
		f.Fatal(err)
	}
	a := m.Layers[1].Annotations
	return seedFile(f, "testdata/classic.payload"), a["dev.cosignproject.cosign/signature"], a["dev.sigstore.cosign/certificate"], a["dev.sigstore.cosign/bundle"]
}

// FuzzParseTrustedRoot: a trusted_root.json parses or fails cleanly, and
// a parsed one describes itself.
func FuzzParseTrustedRoot(f *testing.F) {
	f.Add(EmbeddedTrustedRoot)
	f.Add([]byte(`{"mediaType":"application/vnd.dev.sigstore.trustedroot+json;version=0.1","tlogs":[{"publicKey":{"rawBytes":"AAAA"}}],"certificateAuthorities":[{"certChain":{"certificates":[{"rawBytes":"AAAA"}]},"validFor":{"start":"x"}}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzInput {
			t.Skip()
		}
		tr, err := ParseTrustedRoot(raw)
		if err != nil {
			return
		}
		tr.Describe()
	})
}

// FuzzVerifyBundle: any bundle fails cleanly or verifies; nothing panics
// on malformed certificates, envelopes, log entries or keys.
func FuzzVerifyBundle(f *testing.F) {
	const digest = "be924970ba7438c22e18067dec5637946d6566eac711f5bedd1584e7137008fb"
	f.Add(seedFile(f, "testdata/bundle.json"), digest)
	f.Add([]byte(`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","verificationMaterial":{"publicKey":{"hint":"k"}},"messageSignature":{"messageDigest":{"algorithm":"SHA2_256","digest":"AAAA"},"signature":"AAAA"}}`), digest)
	f.Add([]byte(`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","verificationMaterial":{"certificate":{"rawBytes":"AAAA"},"tlogEntries":[{"logIndex":"1","integratedTime":"x","inclusionPromise":{"signedEntryTimestamp":"AAAA"},"canonicalizedBody":"e30="}]},"dsseEnvelope":{"payload":"e30=","payloadType":"application/vnd.in-toto+json","signatures":[{"sig":"AAAA"}]}}`), "zz")
	f.Add([]byte(`{"mediaType":"application/vnd.dev.sigstore.bundle+json;version=0.1"}`), "")
	tr, err := ParseTrustedRoot(EmbeddedTrustedRoot)
	if err != nil {
		f.Fatal(err)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ids := []Identity{{Issuer: "https://accounts.google.com", Subject: `keyless@projectsigstore\.iam\.gserviceaccount\.com`}}
	keys := []Key{{Name: "k", Pub: &k.PublicKey}}
	f.Fuzz(func(t *testing.T, raw []byte, digestHex string) {
		if len(raw) > maxFuzzInput || len(digestHex) > 256 {
			t.Skip()
		}
		if res, err := tr.VerifyBundle(raw, digestHex, ids, keys); err == nil && res == nil {
			t.Fatal("verified without a result")
		}
	})
}

// FuzzVerifyClassic: a cosign signature with a certificate and a Rekor
// bundle annotation fails cleanly or verifies.
func FuzzVerifyClassic(f *testing.F) {
	payload, sig, cert, bundle := classicSeed(f)
	f.Add(payload, sig, cert, bundle)
	f.Add(payload, sig, cert, "")
	f.Add([]byte("{}"), "AAAA", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", `{"SignedEntryTimestamp":"AAAA","Payload":{"body":"e30=","integratedTime":1,"logIndex":1,"logID":"zz"}}`)
	tr, err := ParseTrustedRoot(EmbeddedTrustedRoot)
	if err != nil {
		f.Fatal(err)
	}
	ids := []Identity{{Issuer: "https://accounts.google.com", Subject: `keyless@projectsigstore\.iam\.gserviceaccount\.com`}}
	f.Fuzz(func(t *testing.T, payload []byte, sig, cert, bundle string) {
		if len(payload)+len(sig)+len(cert)+len(bundle) > maxFuzzInput {
			t.Skip()
		}
		if res, err := tr.VerifyClassic(payload, sig, cert, bundle, ids); err == nil && res == nil {
			t.Fatal("verified without a result")
		}
	})
}

// FuzzTUFMeta: TUF metadata parses or fails cleanly; a parsed root's
// keys and signatures are checked without a panic, and the canonical
// form is stable.
func FuzzTUFMeta(f *testing.F) {
	files, _ := filepath.Glob("testdata/tuf/*.json")
	for _, p := range files {
		f.Add(seedFile(f, p))
	}
	f.Add(EmbeddedRoot)
	f.Add([]byte(`{"signed":{"_type":"root","roles":{"root":{"keyids":["a"],"threshold":1}},"keys":{"a":{"keytype":"ed25519","keyval":{"public":"00"}}}},"signatures":[{"keyid":"a","sig":"00"}]}`))
	f.Add([]byte(`{"signed":{"_type":"root","roles":{"root":{"keyids":["a"],"threshold":1}},"keys":{"a":{"keytype":"ecdsa","keyval":{"public":"-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----"}}}},"signatures":[{"keyid":"a","sig":"zz"}]}`))
	f.Add([]byte(`{"signed":{"_type":"timestamp","x":1.5}}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxFuzzInput {
			t.Skip()
		}
		if c, err := canonicalJSON(raw); err == nil && json.Valid(c) {
			if again, err := canonicalJSON(c); err != nil || string(again) != string(c) {
				t.Fatalf("canonical form not stable:\n%s\n%s (%v)", c, again, err)
			}
		}
		if root, err := parseMeta[rootSigned](raw, "root"); err == nil {
			root.Signed.verify(root.raw, root.Signatures, "root")
			root.Signed.verify(root.raw, root.Signatures, "timestamp")
		}
		parseMeta[metaSigned](raw, "timestamp")
		parseMeta[metaSigned](raw, "snapshot")
	})
}
