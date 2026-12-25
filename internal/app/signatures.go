package app

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SignaturePolicy is a project's image signature policy: deploys in its
// environments need an image signed with cosign by a trusted key, or
// keyless (Sigstore: a Fulcio certificate, recorded in Rekor) by a
// trusted identity, and the image runs pinned to the digest that was
// verified.
type SignaturePolicy struct {
	// Require: deploys of unsigned or untrusted images are refused.
	Require bool `json:"require"`
	// Environments the requirement covers (empty = all of the project's).
	Environments []string `json:"environments,omitempty"`
	// Keys: trusted public keys (PEM, as cosign writes them).
	Keys []TrustedKey `json:"keys,omitempty"`
	// Identities: trusted keyless signers (an OIDC issuer and a subject
	// pattern, e.g. a GitHub Actions workflow).
	Identities []SignerIdentity `json:"identities,omitempty"`
	// SignBuilds: flotila signs the images it builds for the project with
	// the project's own key (made on first use; trusted too).
	SignBuilds bool `json:"sign_builds,omitempty"`
	// PublicKey is the project's own signing key (set by flotila).
	PublicKey string `json:"public_key,omitempty"`
	// RequireProvenance: where signatures are required, the image also
	// needs SLSA v1 provenance (an in-toto attestation) signed by a
	// trusted key: flotila's builds with sign_builds, or a CI's
	// `cosign attest --type slsaprovenance1`.
	RequireProvenance bool `json:"require_provenance,omitempty"`
}

// TrustedKey is a named public key.
type TrustedKey struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

// SignerIdentity is a keyless signer: the certificate's OIDC issuer
// (exact) and subject (its email or URI; a regular expression matching
// all of it).
type SignerIdentity struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

// Common OIDC issuers of keyless signatures.
const (
	IssuerGitHubActions = "https://token.actions.githubusercontent.com"
	IssuerGitLab        = "https://gitlab.com"
	IssuerGoogle        = "https://accounts.google.com"
)

const maxIdentities = 20

// ProjectKeyName names the project's own key in verification results.
const ProjectKeyName = "flotila"

var keyNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// Applies reports whether deploys to env need a signature.
func (sp *SignaturePolicy) Applies(env string) bool {
	return sp != nil && sp.Require && (len(sp.Environments) == 0 || slices.Contains(sp.Environments, env))
}

func (sp *SignaturePolicy) validate(envs []string) []error {
	if sp == nil {
		return nil
	}
	var errs []error
	for _, e := range sp.Environments {
		if !slices.Contains(envs, e) {
			errs = append(errs, fmt.Errorf("signatures: no environment %q", e))
		}
	}
	for i, k := range sp.Keys {
		if !keyNameRe.MatchString(k.Name) || k.Name == ProjectKeyName {
			errs = append(errs, fmt.Errorf("signatures: key name %q: lowercase letters, digits and -, not %q", k.Name, ProjectKeyName))
		}
		if slices.ContainsFunc(sp.Keys[:i], func(o TrustedKey) bool { return o.Name == k.Name }) {
			errs = append(errs, fmt.Errorf("signatures: key %q twice", k.Name))
		}
		if !strings.Contains(k.PublicKey, "BEGIN PUBLIC KEY") || len(k.PublicKey) > 4096 {
			errs = append(errs, fmt.Errorf("signatures: key %q: a PEM public key (cosign.pub)", k.Name))
		}
	}
	if len(sp.Identities) > maxIdentities {
		errs = append(errs, fmt.Errorf("signatures: at most %d identities", maxIdentities))
	}
	for i := range sp.Identities {
		id := &sp.Identities[i]
		id.Issuer, id.Subject = strings.TrimSpace(id.Issuer), strings.TrimSpace(id.Subject)
		if u, err := url.Parse(id.Issuer); err != nil || u.Scheme != "https" || u.Host == "" || len(id.Issuer) > 200 {
			errs = append(errs, fmt.Errorf("signatures: identity issuer %q: an https URL, e.g. %s", id.Issuer, IssuerGitHubActions))
		}
		if id.Subject == "" || len(id.Subject) > 500 {
			errs = append(errs, errors.New("signatures: identity subject: a pattern of the signer's email or URI"))
		} else if _, err := regexp.Compile(`^(?:` + id.Subject + `)$`); err != nil {
			errs = append(errs, fmt.Errorf("signatures: identity subject %q: %v", id.Subject, err))
		}
	}
	if sp.RequireProvenance && !sp.Require {
		errs = append(errs, errors.New("signatures: require_provenance needs require"))
	}
	if sp.RequireProvenance && len(sp.Keys) == 0 && !sp.SignBuilds && sp.PublicKey == "" {
		errs = append(errs, errors.New("signatures: require_provenance needs a trusted key or sign_builds (keyless attestations are not checked)"))
	}
	if sp.Require && len(sp.Keys) == 0 && len(sp.Identities) == 0 && !sp.SignBuilds && sp.PublicKey == "" {
		errs = append(errs, errors.New("signatures: require needs a trusted key or identity, or sign_builds"))
	}
	return errs
}

// ImageCheck is the signature check of the image an app runs: the digest
// it is pinned to, or why it could not deploy.
type ImageCheck struct {
	Image  string `json:"image"`
	Digest string `json:"digest,omitempty"`
	Key    string `json:"key,omitempty"` // the trusted key that signed it
	// Identity and Issuer: the keyless signer (a certificate's subject).
	Identity string    `json:"identity,omitempty"`
	Issuer   string    `json:"issuer,omitempty"`
	Checked  time.Time `json:"checked"`
	Error    string    `json:"error,omitempty"`
	// Provenance: the image's verified SLSA provenance (require_provenance).
	Provenance *ProvenanceCheck `json:"provenance,omitempty"`
}

// ProvenanceCheck is a verified provenance attestation: the key that
// signed it and the source it names.
type ProvenanceCheck struct {
	Key        string `json:"key"`
	BuilderID  string `json:"builder_id,omitempty"`
	Repository string `json:"repository,omitempty"`
	Commit     string `json:"commit,omitempty"`
	Build      string `json:"build,omitempty"`
}

// ImageRef is the image a's tasks run: pinned to the verified digest
// when its signature was checked.
func (a *App) ImageRef() string {
	if c := a.Signature; c != nil && c.Image == a.Image && c.Digest != "" && c.Error == "" {
		name, _, _ := strings.Cut(a.Image, "@")
		return name + "@" + c.Digest
	}
	return a.Image
}
