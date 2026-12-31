package templates

// Upstream: what a registry says about the projects its templates deploy.
// Optional files next to index.json, never needed to deploy:
//
//	site/stats.json          {"projects": {"<template>": {...}}}
//	site/logos/<name>.webp   a small square logo
//
// They are outside the index's signature, so they are only shown.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/pipozzz/flotila/internal/app"
)

// Upstream is the project behind a template.
type Upstream struct {
	Repo     string `json:"repo,omitempty"`
	Site     string `json:"site,omitempty"`
	Stars    int    `json:"stars,omitempty"`
	License  string `json:"license,omitempty"`
	Release  string `json:"release,omitempty"`
	Released string `json:"released,omitempty"` // YYYY-MM-DD
	Active   string `json:"active,omitempty"`   // last activity, YYYY-MM-DD
	Archived bool   `json:"archived,omitempty"`
	// Logo: the address of the logo at this control plane ("" for none),
	// set by the server when it lists the template.
	Logo string `json:"logo,omitempty"`
	// HasLogo: the registry has a logo for it.
	HasLogo bool `json:"-"`
}

const (
	maxStats = 1 << 20
	maxLogo  = 64 << 10
	// maxUpstream projects are read from a registry.
	maxUpstream = 2000
)

var dayRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// FetchUpstream reads a registry's site/stats.json: nil without an error
// when it has none. Fields that do not look right are left out.
func FetchUpstream(ctx context.Context, c *http.Client, base string) (map[string]*Upstream, error) {
	b, err := get(ctx, c, base+"site/stats.json", maxStats)
	if errors.Is(err, errNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var doc struct {
		Projects map[string]struct {
			Upstream
			Logo bool `json:"logo"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("site/stats.json: %w", err)
	}
	if len(doc.Projects) > maxUpstream {
		return nil, fmt.Errorf("site/stats.json: more than %d projects", maxUpstream)
	}
	out := map[string]*Upstream{}
	for name, p := range doc.Projects {
		if app.ValidSegment("template", name) != nil {
			continue
		}
		u := p.Upstream
		u.Logo, u.HasLogo = "", p.Logo
		u.Repo, u.Site = webURL(u.Repo), webURL(u.Site)
		u.License, u.Release = shortText(u.License), shortText(u.Release)
		u.Released, u.Active = day(u.Released), day(u.Active)
		u.Stars = max(u.Stars, 0)
		out[name] = &u
	}
	return out, nil
}

// FetchLogo reads a template's logo; only WebP is taken.
func FetchLogo(ctx context.Context, c *http.Client, base, name string) ([]byte, error) {
	b, err := get(ctx, c, base+"site/logos/"+name+".webp", maxLogo)
	if err != nil {
		return nil, err
	}
	if len(b) < 12 || !bytes.HasPrefix(b, []byte("RIFF")) || string(b[8:12]) != "WEBP" {
		return nil, fmt.Errorf("logo of %s: not a WebP image", name)
	}
	return b, nil
}

// webURL returns s when it is a plain http(s) address, else "".
func webURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || len(s) > 300 || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func shortText(s string) string {
	if len(s) > 100 || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}

func day(s string) string {
	if !dayRe.MatchString(s) {
		return ""
	}
	return s
}
