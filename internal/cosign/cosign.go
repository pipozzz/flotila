// Package cosign signs and verifies container images the way cosign does
// with a key pair: a "simple signing" payload naming the image's manifest
// digest, signed with the private key, stored in the image's repository
// under the tag sha256-<hex>.sig as an OCI manifest whose layers are the
// payloads, each with its signature in an annotation. Signatures made here
// verify with `cosign verify --key`, and cosign's verify here.
//
// Keyless signatures (Fulcio certificates, Rekor) are not supported.
package cosign

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"github.com/pipozzz/flotila/internal/registry"
)

const (
	// PayloadType is the media type of a signature layer.
	PayloadType = "application/vnd.dev.cosign.simplesigning.v1+json"
	// SignatureAnnotation holds a layer's base64 signature.
	SignatureAnnotation = "dev.cosignproject.cosign/signature"
	manifestType        = "application/vnd.oci.image.manifest.v1+json"
	configType          = "application/vnd.oci.image.config.v1+json"
)

// Key is a trusted public key.
type Key struct {
	Name string
	Pub  crypto.PublicKey
}

// ParsePublicKey reads a PEM public key (as `cosign generate-key-pair`
// writes it: ECDSA, Ed25519 or RSA in PKIX form).
func ParsePublicKey(pemText string) (crypto.PublicKey, error) {
	b, _ := pem.Decode([]byte(strings.TrimSpace(pemText)))
	if b == nil {
		return nil, errors.New("not a PEM public key")
	}
	pub, err := x509.ParsePKIXPublicKey(b.Bytes)
	if err != nil {
		return nil, fmt.Errorf("public key: %w", err)
	}
	switch pub.(type) {
	case *ecdsa.PublicKey, ed25519.PublicKey, *rsa.PublicKey:
		return pub, nil
	}
	return nil, fmt.Errorf("public key: unsupported type %T", pub)
}

// GenerateKey makes an ECDSA P-256 key pair: the private key as PKCS#8
// PEM, the public key as PKIX PEM.
func GenerateKey() (privPEM, pubPEM string, err error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return "", "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})), nil
}

// ParsePrivateKey reads a PKCS#8 PEM ECDSA key (GenerateKey's).
func ParsePrivateKey(pemText string) (*ecdsa.PrivateKey, error) {
	b, _ := pem.Decode([]byte(pemText))
	if b == nil {
		return nil, errors.New("not a PEM private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("private key: %T, want ECDSA", k)
	}
	return ek, nil
}

// payload is cosign's simple signing document.
type payload struct {
	Critical struct {
		Identity struct {
			DockerReference string `json:"docker-reference"`
		} `json:"identity"`
		Image struct {
			DockerManifestDigest string `json:"docker-manifest-digest"`
		} `json:"image"`
		Type string `json:"type"`
	} `json:"critical"`
	Optional map[string]any `json:"optional"`
}

// Payload is the document signed for an image (its name without tag or
// digest) at digest.
func Payload(image, digest string) []byte {
	var p payload
	p.Critical.Identity.DockerReference = repository(image)
	p.Critical.Image.DockerManifestDigest = digest
	p.Critical.Type = "cosign container image signature"
	b, _ := json.Marshal(p)
	return b
}

// repository is the image's repository as cosign writes it in payloads:
// host/repo, Docker Hub as index.docker.io.
func repository(image string) string {
	r := registry.Parse(image)
	if r.Host == "registry-1.docker.io" {
		r.Host = "index.docker.io"
	}
	return r.Host + "/" + r.Repo
}

// Sign signs a payload with an ECDSA key (ASN.1 signature over its
// SHA-256, as cosign does), returning it base64-encoded.
func Sign(k *ecdsa.PrivateKey, pl []byte) (string, error) {
	h := sha256.Sum256(pl)
	sig, err := ecdsa.SignASN1(rand.Reader, k, h[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// verifySig checks a base64 signature of a payload with a public key.
func verifySig(pub crypto.PublicKey, pl []byte, sigB64 string) bool {
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return false
	}
	h := sha256.Sum256(pl)
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(k, h[:], sig)
	case ed25519.PublicKey:
		return ed25519.Verify(k, pl, sig)
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, h[:], sig) == nil ||
			rsa.VerifyPSS(k, crypto.SHA256, h[:], sig, nil) == nil
	}
	return false
}

// SignatureTag is the tag cosign stores an image digest's signatures under.
func SignatureTag(digest string) string { return strings.Replace(digest, ":", "-", 1) + ".sig" }

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Size        int               `json:"size"`
	Digest      string            `json:"digest"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        descriptor   `json:"config"`
	Layers        []descriptor `json:"layers"`
}

// Verified is a good signature: the digest it covers and the key's name.
type Verified struct {
	Digest string
	Key    string
}

// Verify finds a signature of the image's current digest (or the digest
// it names) made by one of keys.
func Verify(ctx context.Context, c *registry.Client, image string, keys []Key) (*Verified, error) {
	if len(keys) == 0 {
		return nil, errors.New("no trusted keys")
	}
	digest, err := c.Digest(ctx, image)
	if err != nil {
		return nil, err
	}
	raw, _, err := c.Manifest(ctx, image, SignatureTag(digest))
	if errors.Is(err, registry.ErrNotFound) {
		return nil, fmt.Errorf("%s (%s) is not signed", image, short(digest))
	} else if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("signature manifest: %w", err)
	}
	repo := repository(image)
	for _, l := range m.Layers {
		sig := l.Annotations[SignatureAnnotation]
		if sig == "" || l.MediaType != PayloadType || l.Size > 1<<20 {
			continue
		}
		pl, err := c.Blob(ctx, image, l.Digest)
		if err != nil {
			continue
		}
		var p payload
		if json.Unmarshal(pl, &p) != nil || p.Critical.Image.DockerManifestDigest != digest {
			continue
		}
		// Like cosign, the payload's reference must name this repository
		// (a signature copied from another image does not count).
		if ref := p.Critical.Identity.DockerReference; ref != "" && repository(ref) != repo {
			continue
		}
		for _, k := range keys {
			if verifySig(k.Pub, pl, sig) {
				return &Verified{Digest: digest, Key: k.Name}, nil
			}
		}
	}
	return nil, fmt.Errorf("%s (%s) has no signature by a trusted key", image, short(digest))
}

// Attach signs the image at digest with k and stores the signature next
// to those already there.
func Attach(ctx context.Context, c *registry.Client, image, digest string, k *ecdsa.PrivateKey) error {
	pl := Payload(image, digest)
	sig, err := Sign(k, pl)
	if err != nil {
		return err
	}
	var m manifest
	if raw, _, err := c.Manifest(ctx, image, SignatureTag(digest)); err == nil {
		json.Unmarshal(raw, &m)
	} else if !errors.Is(err, registry.ErrNotFound) {
		return err
	}
	pd, err := c.PutBlob(ctx, image, pl)
	if err != nil {
		return err
	}
	layers := []descriptor{}
	for _, l := range m.Layers {
		// This key's earlier signature of the same payload is replaced;
		// other keys' signatures stay.
		if l.Digest == pd && verifySig(&k.PublicKey, pl, l.Annotations[SignatureAnnotation]) {
			continue
		}
		layers = append(layers, l)
	}
	layers = append(layers, descriptor{MediaType: PayloadType, Size: len(pl), Digest: pd,
		Annotations: map[string]string{SignatureAnnotation: sig}})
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
	return c.PutManifest(ctx, image, SignatureTag(digest), manifestType, out)
}

func short(digest string) string {
	if len(digest) > 19 {
		return digest[:19]
	}
	return digest
}
