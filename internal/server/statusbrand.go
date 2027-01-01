package server

// Status page branding: a logo and a favicon (an https URL or an uploaded
// PNG, JPEG, WebP or SVG), an accent color, a theme, header links and a
// footer line. Owners never write HTML or CSS: every value is validated
// and the page's template escapes it. Uploads live in their own variables
// and are served at /status/<page>/logo and /favicon as images under a
// CSP of their own (an SVG never runs: it is only ever an <img>, and the
// route sandboxes it when opened directly).

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

const (
	// brandImageMax is the most base64 an upload may be: its variable
	// holds at most 64 KiB.
	brandImageMax  = 48 << 10
	brandLinksMax  = 5
	brandLabelMax  = 40
	brandFooterMax = 200
	brandURLMax    = 500
)

var (
	brandKinds   = []string{"logo", "favicon"}
	brandTypes   = []string{"image/png", "image/jpeg", "image/webp", "image/svg+xml"}
	brandThemes  = []string{"auto", "light", "dark"}
	accentRE     = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	svgHandlerRE = regexp.MustCompile(`(?i)[\s/"']on[a-z]+\s*=`)
	// External references in an SVG: href/src to anything but a fragment
	// (#id), CSS url() of anything but a fragment, and @import.
	svgExternalRE = regexp.MustCompile(`(?i)(href|src)\s*=\s*["']\s*[^#"'\s]|url\(\s*["']?\s*[^#"'\s)]|@import`)
)

// brandImage returns the image of kind ("logo" or "favicon").
func brandImage(b *store.StatusBranding, kind string) **store.BrandImage {
	if kind == "favicon" {
		return &b.Favicon
	}
	return &b.Logo
}

// validBranding checks and normalizes a page's branding. Uploads (Data)
// are decoded into assets to store; images given by hash only are
// returned in keep for the caller to check against the stored ones.
func validBranding(b *store.StatusBranding) (uploads map[string]*store.StatusAsset, keep map[string]string, err error) {
	if b == nil {
		return nil, nil, nil
	}
	b.Accent = strings.ToLower(strings.TrimSpace(b.Accent))
	if b.Accent != "" && !accentRE.MatchString(b.Accent) {
		return nil, nil, fmt.Errorf("branding.accent %q: a color as #rrggbb", b.Accent)
	}
	if b.Theme == "" {
		b.Theme = "auto"
	}
	if !slices.Contains(brandThemes, b.Theme) {
		return nil, nil, fmt.Errorf("branding.theme %q: one of %s", b.Theme, strings.Join(brandThemes, ", "))
	}
	b.Footer = strings.TrimSpace(b.Footer)
	if utf8.RuneCountInString(b.Footer) > brandFooterMax {
		return nil, nil, fmt.Errorf("branding.footer: at most %d characters", brandFooterMax)
	}
	if len(b.Links) > brandLinksMax {
		return nil, nil, fmt.Errorf("branding.links: at most %d", brandLinksMax)
	}
	for i := range b.Links {
		l := &b.Links[i]
		l.Label, l.URL = strings.TrimSpace(l.Label), strings.TrimSpace(l.URL)
		if l.Label == "" || utf8.RuneCountInString(l.Label) > brandLabelMax {
			return nil, nil, fmt.Errorf("branding.links[%d].label: 1 to %d characters", i, brandLabelMax)
		}
		if err := brandLinkURL(l.URL); err != nil {
			return nil, nil, fmt.Errorf("branding.links[%d].url: %w", i, err)
		}
	}
	uploads, keep = map[string]*store.StatusAsset{}, map[string]string{}
	for _, kind := range brandKinds {
		img := brandImage(b, kind)
		im := *img
		if im == nil {
			continue
		}
		im.URL, im.Data = strings.TrimSpace(im.URL), strings.TrimSpace(im.Data)
		switch {
		case im.URL != "" && im.Data != "":
			return nil, nil, fmt.Errorf("branding.%s: a url or an upload, not both", kind)
		case im.URL != "":
			if err := httpsURL(im.URL); err != nil {
				return nil, nil, fmt.Errorf("branding.%s.url: %w", kind, err)
			}
			*img = &store.BrandImage{URL: im.URL}
		case im.Data != "":
			a, err := decodeBrandImage(im.Data)
			if err != nil {
				return nil, nil, fmt.Errorf("branding.%s: %w", kind, err)
			}
			uploads[kind] = a
			*img = &store.BrandImage{Type: a.Type, Hash: a.Hash, Size: len(a.Data)}
		case im.Hash != "":
			keep[kind] = im.Hash
		default:
			*img = nil
		}
	}
	return uploads, keep, nil
}

func httpsURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(s) > brandURLMax {
		return fmt.Errorf("%q: an https URL of at most %d characters", s, brandURLMax)
	}
	return nil
}

func brandLinkURL(s string) error {
	if strings.HasPrefix(strings.ToLower(s), "mailto:") {
		if u, err := url.Parse(s); err == nil && u.Opaque != "" && strings.Contains(u.Opaque, "@") && len(s) <= brandURLMax {
			return nil
		}
		return fmt.Errorf("%q: a mailto: address", s)
	}
	if err := httpsURL(s); err != nil {
		return fmt.Errorf("%q: an https or mailto URL", s)
	}
	return nil
}

// decodeBrandImage reads a data: URL (data:image/png;base64,...): the
// type must be one of brandTypes and match the bytes.
func decodeBrandImage(s string) (*store.StatusAsset, error) {
	head, b64, ok := strings.Cut(s, ",")
	ctype, isB64 := strings.CutSuffix(strings.TrimPrefix(head, "data:"), ";base64")
	if !ok || !strings.HasPrefix(head, "data:") || !isB64 {
		return nil, errors.New("an upload is a data: URL with base64 (data:image/png;base64,...)")
	}
	ctype = strings.ToLower(ctype)
	if !slices.Contains(brandTypes, ctype) {
		return nil, fmt.Errorf("type %q: PNG, JPEG, WebP or SVG", ctype)
	}
	if len(b64) > brandImageMax {
		return nil, fmt.Errorf("at most %d KiB as base64 (about %d KiB of image)", brandImageMax>>10, brandImageMax*3/4>>10)
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("base64: %w", err)
	}
	if got := sniffBrandImage(data); got != ctype {
		return nil, fmt.Errorf("the data is not a %s image", ctype)
	}
	if ctype == "image/svg+xml" {
		if err := checkSVG(data); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256(data)
	return &store.StatusAsset{Type: ctype, Hash: hex.EncodeToString(sum[:8]), Data: data}, nil
}

func sniffBrandImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	t := bytes.TrimSpace(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))
	if utf8.Valid(t) && bytes.HasPrefix(t, []byte("<")) && bytes.Contains(bytes.ToLower(t), []byte("<svg")) {
		return "image/svg+xml"
	}
	return ""
}

// checkSVG refuses SVGs with scripts, event handlers, javascript: or
// external references. They could not run anyway (the page shows the
// image as an <img>, the logo route sandboxes it), but nobody should be
// able to publish one under the page's domain.
func checkSVG(b []byte) error {
	low := bytes.ToLower(b)
	for _, bad := range []string{"<script", "javascript:", "<foreignobject", "<!entity", "<iframe", "<embed", "<object"} {
		if bytes.Contains(low, []byte(bad)) {
			return fmt.Errorf("the SVG contains %s; only plain drawings are allowed", strings.TrimPrefix(bad, "<"))
		}
	}
	if svgHandlerRE.Match(b) {
		return errors.New("the SVG has event handler attributes (on...=); only plain drawings are allowed")
	}
	if m := svgExternalRE.Find(b); m != nil {
		return fmt.Errorf("the SVG refers to something outside it (%s); only plain drawings are allowed", m)
	}
	return nil
}

// checkKeptImages: an image given by hash only must be the stored one.
func (s *Server) checkKeptImages(page string, b *store.StatusBranding, keep map[string]string) error {
	for kind, hash := range keep {
		a, err := s.store.GetStatusAsset(page, kind)
		if errors.Is(err, store.ErrNotFound) || (err == nil && a.Hash != hash) {
			return fmt.Errorf("branding.%s: no uploaded image %s on this page; upload it again", kind, hash)
		} else if err != nil {
			return err
		}
		*brandImage(b, kind) = &store.BrandImage{Type: a.Type, Hash: a.Hash, Size: len(a.Data)}
	}
	return nil
}

// defaultLook: a checked branding that changes nothing.
func defaultLook(b *store.StatusBranding) bool {
	return b.Logo == nil && b.Favicon == nil && b.Accent == "" && b.Theme == "auto" && len(b.Links) == 0 && b.Footer == ""
}

// dropUnusedImages removes the uploads the page no longer shows.
func (s *Server) dropUnusedImages(p *store.StatusPage) {
	for _, kind := range brandKinds {
		if p.Branding == nil || *brandImage(p.Branding, kind) == nil || (*brandImage(p.Branding, kind)).Hash == "" {
			s.store.DeleteStatusAsset(p.Name, kind)
		}
	}
}

// brandingView is what the public page's template needs of the branding.
type brandingView struct {
	Logo, Favicon string // image sources ("" = none)
	Accent        template.CSS
	Theme         string
	Links         []store.BrandLink
	Footer        string
	imgSrc        []string // origins of the external images (the CSP)
}

// brandingFor resolves the branding of a page served under base
// ("/status/<page>", or "" on its own domain).
func brandingFor(b *store.StatusBranding, base string) brandingView {
	v := brandingView{Accent: "#0969da", Theme: "auto"}
	if b == nil {
		return v
	}
	if b.Accent != "" && accentRE.MatchString(b.Accent) {
		v.Accent = template.CSS(b.Accent)
	}
	if slices.Contains(brandThemes, b.Theme) {
		v.Theme = b.Theme
	}
	v.Links, v.Footer = b.Links, b.Footer
	for _, kind := range brandKinds {
		im := *brandImage(b, kind)
		src := ""
		switch {
		case im == nil:
		case im.URL != "":
			src = im.URL
			if u, err := url.Parse(im.URL); err == nil {
				v.imgSrc = append(v.imgSrc, "https://"+u.Host)
			}
		case im.Hash != "":
			src = base + "/" + kind + "?v=" + im.Hash
		}
		if kind == "favicon" {
			v.Favicon = src
		} else {
			v.Logo = src
		}
	}
	return v
}

// statusCSP is the public page's policy: no scripts at all, images from
// the page itself and the branding's own image hosts.
func statusCSP(bv brandingView) string {
	img := slices.Compact(slices.Sorted(slices.Values(bv.imgSrc)))
	return "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:" + strings.Join(append([]string{""}, img...), " ") +
		"; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
}

type cachedAsset struct {
	a  *store.StatusAsset
	at time.Time
}

// serveStatusAsset serves GET <page>/logo and <page>/favicon (uploads).
func (s *Server) serveStatusAsset(w http.ResponseWriter, r *http.Request, name, kind string) {
	key := name + "/" + kind
	now := time.Now()
	s.statusPages.mu.Lock()
	ca, ok := s.statusPages.assets[key]
	s.statusPages.mu.Unlock()
	if !ok || now.Sub(ca.at) > statusTTL {
		a, err := s.store.GetStatusAsset(name, kind)
		if errors.Is(err, store.ErrNotFound) {
			a = nil
		} else if err != nil {
			httpErr(w, 503, err)
			return
		}
		ca = cachedAsset{a, now}
		s.statusPages.mu.Lock()
		if s.statusPages.assets == nil {
			s.statusPages.assets = map[string]cachedAsset{}
		}
		s.statusPages.assets[key] = ca
		s.statusPages.mu.Unlock()
	}
	if ca.a == nil || !slices.Contains(brandTypes, ca.a.Type) {
		http.NotFound(w, r)
		return
	}
	etag := `"` + ca.a.Hash + `"`
	h := w.Header()
	h.Set("Content-Type", ca.a.Type)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("ETag", etag)
	if r.URL.Query().Get("v") == ca.a.Hash {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=300")
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(ca.a.Data)
}
