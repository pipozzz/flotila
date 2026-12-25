package server

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/cosign"
	"github.com/pipozzz/flotila/internal/sigstore"
	"github.com/pipozzz/flotila/internal/store"
)

// Image signatures (app.SignaturePolicy): a project can require images
// signed with cosign by a trusted key. The check runs when an app's image
// changes (putApp, a build's deploy); a verified image runs pinned to the
// digest that was checked (App.ImageRef), so moving the tag afterwards
// changes nothing. flotila can sign the images it builds with the
// project's own key, which it then trusts too.

const signatureTimeout = 30 * time.Second

// projectKey returns the project's own signing key and its public PEM
// (nil, "" when it has none; create makes one).
func (s *Server) projectKey(project string, create bool) (priv string, pub string, err error) {
	if create {
		priv, err = s.store.EnsureSigningKey(project, func() (string, error) {
			k, _, err := cosign.GenerateKey()
			return k, err
		})
	} else {
		priv, err = s.store.SigningKey(project)
	}
	if err != nil || priv == "" {
		return "", "", err
	}
	k, err := cosign.ParsePrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return "", "", err
	}
	return priv, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}

// trustedKeys are the policy's keys and the project's own.
func (s *Server) trustedKeys(project string, sp *app.SignaturePolicy) ([]cosign.Key, error) {
	var keys []cosign.Key
	for _, k := range sp.Keys {
		pub, err := cosign.ParsePublicKey(k.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("key %s: %w", k.Name, err)
		}
		keys = append(keys, cosign.Key{Name: k.Name, Pub: pub})
	}
	if _, pubPEM, err := s.projectKey(project, false); err != nil {
		return nil, err
	} else if pubPEM != "" {
		pub, err := cosign.ParsePublicKey(pubPEM)
		if err != nil {
			return nil, err
		}
		keys = append(keys, cosign.Key{Name: app.ProjectKeyName, Pub: pub})
	}
	return keys, nil
}

// checkSignature sets a.Signature for a's image: kept from old when the
// image is the one checked before, verified otherwise. Without a policy
// for a's environment it clears it.
func (s *Server) checkSignature(ctx context.Context, a, old *app.App) error {
	a.Signature = nil
	if a.Image == "" {
		return nil
	}
	p, err := s.store.GetProject(a.Project)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if !p.Signatures.Applies(a.Environment) {
		return nil
	}
	if old != nil && old.Image == a.Image {
		// The image the app already runs: kept as it was (checked, or from
		// before the policy, like the scan policy's redeploys).
		if old.Signature != nil && old.Signature.Image == a.Image {
			a.Signature = old.Signature
		}
		return nil
	}
	c, err := s.verifyImage(ctx, a.Project, p.Signatures, a.Image)
	if err != nil {
		return fmt.Errorf("project %s requires signed images: %w", a.Project, err)
	}
	a.Signature = c
	return nil
}

// verifyImage checks an image against the project's trusted keys and
// keyless identities.
func (s *Server) verifyImage(ctx context.Context, project string, sp *app.SignaturePolicy, image string) (*app.ImageCheck, error) {
	keys, err := s.trustedKeys(project, sp)
	if err != nil {
		return nil, err
	}
	pol := cosign.Policy{Keys: keys}
	for _, id := range sp.Identities {
		pol.Identities = append(pol.Identities, sigstore.Identity{Issuer: id.Issuer, Subject: id.Subject})
	}
	if len(pol.Identities) > 0 {
		pol.Root, _ = s.sigstoreRoot(ctx, false)
	}
	ctx, cancel := context.WithTimeout(ctx, signatureTimeout)
	defer cancel()
	v, err := cosign.Verify(ctx, s.registryClient(), image, pol)
	if err != nil {
		return nil, err
	}
	c := &app.ImageCheck{Image: image, Digest: v.Digest, Key: v.Key, Identity: v.Identity, Issuer: v.Issuer, Checked: time.Now().UTC()}
	if sp.RequireProvenance {
		// SLSA provenance of the same digest, signed by a trusted key
		// (provenance.go).
		pc, err := s.verifyProvenance(ctx, image, v.Digest, keys)
		if err != nil {
			return nil, fmt.Errorf("provenance required: %w", err)
		}
		c.Provenance = pc
	}
	return c, nil
}

// signBuild signs an image flotila built for a's project with the
// project's key, when its policy asks for that.
func (s *Server) signBuild(ctx context.Context, a *app.App, image string) error {
	p, err := s.store.GetProject(a.Project)
	if err != nil || p.Signatures == nil || !p.Signatures.SignBuilds {
		return nil
	}
	priv, _, err := s.projectKey(a.Project, true)
	if err != nil {
		return err
	}
	k, err := cosign.ParsePrivateKey(priv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, signatureTimeout)
	defer cancel()
	c := s.registryClient()
	digest, err := c.Digest(ctx, image)
	if err != nil {
		return fmt.Errorf("sign %s: %w", image, err)
	}
	signed, err := cosign.AttachAll(ctx, c, image, digest, k)
	if err != nil {
		return fmt.Errorf("sign %s: %w", image, err)
	}
	slog.Info("signed build", "app", a.ID, "image", image, "digest", digest, "manifests", len(signed))
	return nil
}

// prepareBuild signs a build's image (when the project signs builds) and
// checks it against the signature and license policies, setting
// a.Signature for it. a is not changed on an error.
func (s *Server) prepareBuild(ctx context.Context, a *app.App, image string) error {
	if err := s.signBuild(ctx, a, image); err != nil {
		slog.Warn("sign build", "app", a.ID, "err", err)
	}
	cand := *a
	cand.Image = image
	if err := s.checkSignature(ctx, &cand, a); err != nil {
		return err
	}
	ps, err := s.policiesFor(a.Project)
	if err != nil {
		return err
	}
	lic, _, err := s.checkLicenses(ps, &cand, a)
	if err != nil {
		return err
	}
	nr := s.checkNonRoot(ctx, ps, &cand)
	lic.Deny, lic.Warn = append(lic.Deny, nr.Deny...), append(lic.Warn, nr.Warn...)
	if err := lic.Error(); err != nil {
		return err
	}
	for _, m := range lic.Warn {
		slog.Warn("build: policy", "app", a.ID, "image", image, "warning", m)
	}
	a.Signature = cand.Signature
	return nil
}

// verifySignature: POST /api/projects/{project}/signatures/verify
// {"image"} → what a deploy of that image would find.
func (s *Server) verifySignature(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")
	p, err := s.store.GetProject(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var body struct {
		Image string `json:"image"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || strings.TrimSpace(body.Image) == "" {
		httpErr(w, 400, errors.New("body: {\"image\": \"...\"}"))
		return
	}
	sp := p.Signatures
	if sp == nil {
		sp = &app.SignaturePolicy{}
	}
	c, err := s.verifyImage(r.Context(), name, sp, strings.TrimSpace(body.Image))
	if err != nil {
		writeJSON(w, map[string]any{"image": body.Image, "verified": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"image": body.Image, "verified": true, "digest": c.Digest, "key": c.Key, "identity": c.Identity, "issuer": c.Issuer, "provenance": c.Provenance})
}
