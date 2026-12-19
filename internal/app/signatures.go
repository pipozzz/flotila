package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SignaturePolicy is a project's image signature policy: deploys in its
// environments need an image signed (cosign, key pair) by a trusted key,
// and the image runs pinned to the digest that was verified.
type SignaturePolicy struct {
	// Require: deploys of unsigned or untrusted images are refused.
	Require bool `json:"require"`
	// Environments the requirement covers (empty = all of the project's).
	Environments []string `json:"environments,omitempty"`
	// Keys: trusted public keys (PEM, as cosign writes them).
	Keys []TrustedKey `json:"keys,omitempty"`
	// SignBuilds: flotila signs the images it builds for the project with
	// the project's own key (made on first use; trusted too).
	SignBuilds bool `json:"sign_builds,omitempty"`
	// PublicKey is the project's own signing key (set by flotila).
	PublicKey string `json:"public_key,omitempty"`
}

// TrustedKey is a named public key.
type TrustedKey struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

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
	if sp.Require && len(sp.Keys) == 0 && !sp.SignBuilds && sp.PublicKey == "" {
		errs = append(errs, errors.New("signatures: require needs a trusted key, or sign_builds"))
	}
	return errs
}

// ImageCheck is the signature check of the image an app runs: the digest
// it is pinned to, or why it could not deploy.
type ImageCheck struct {
	Image   string    `json:"image"`
	Digest  string    `json:"digest,omitempty"`
	Key     string    `json:"key,omitempty"` // the trusted key that signed it
	Checked time.Time `json:"checked"`
	Error   string    `json:"error,omitempty"`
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
