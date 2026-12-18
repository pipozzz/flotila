package app

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// BuilderStatic builds a static site: the files (optionally produced by a
// build command) served by Caddy (render.StaticDockerfile).
const BuilderStatic = "static"

// StaticSite configures a static site build (source.static).
type StaticSite struct {
	// Dir holds the files to serve, relative to the context ("dist",
	// "public"); default the context itself.
	Dir string `json:"dir,omitempty"`
	// Command builds them (a shell command, e.g. "npm ci && npm run
	// build") in Image; without one the files are served as they are.
	Command string `json:"command,omitempty"`
	// Image the command runs in; default DefaultStaticImage.
	Image string `json:"image,omitempty"`
	// SPA answers unknown paths with /index.html (client-side routing);
	// otherwise they get /404.html when the site has one.
	SPA       bool             `json:"spa,omitempty"`
	Redirects []StaticRedirect `json:"redirects,omitempty"`
}

// StaticRedirect sends a path (or a prefix ending in *) elsewhere.
type StaticRedirect struct {
	From string `json:"from"`
	To   string `json:"to"`
	Code int    `json:"code,omitempty"` // 301 (default), 302, 307 or 308
}

// DefaultStaticImage runs a static site's build command.
const DefaultStaticImage = "node:22-alpine"

// MaxStaticRedirects bounds a site's redirect list.
const MaxStaticRedirects = 200

var (
	staticFromRe  = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()+,;=:@%/-]*\*?$`)
	staticToRe    = regexp.MustCompile(`^(/|https?://[A-Za-z0-9.-]+(:[0-9]+)?(/|$))[A-Za-z0-9._~!$&'()*+,;=:@%/?#-]*$`)
	staticImageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]{0,254}$`)
)

func (s *StaticSite) normalize() {
	s.Dir = strings.Trim(s.Dir, "/")
	if s.Dir == "." {
		s.Dir = ""
	}
	s.Command = strings.TrimSpace(s.Command)
	if s.Command != "" && s.Image == "" {
		s.Image = DefaultStaticImage
	}
	for i := range s.Redirects {
		if s.Redirects[i].Code == 0 {
			s.Redirects[i].Code = 301
		}
	}
}

func (s *StaticSite) validate() []error {
	var errs []error
	if s.Dir != "" && (path.Clean(s.Dir) != s.Dir || strings.HasPrefix(s.Dir, "..") || !HostPathRe.MatchString("/"+s.Dir)) {
		errs = append(errs, errors.New("source.static.dir: a directory inside the context, like dist or public"))
	}
	if len(s.Command) > 2000 {
		errs = append(errs, errors.New("source.static.command: at most 2000 characters"))
	}
	for _, l := range strings.Split(s.Command, "\n") {
		if strings.TrimSpace(l) == "FLOTILA" {
			errs = append(errs, errors.New("source.static.command: a line may not be just FLOTILA"))
		}
	}
	if s.Image != "" && !staticImageRe.MatchString(s.Image) {
		errs = append(errs, errors.New("source.static.image: an image reference like node:22-alpine"))
	}
	if len(s.Redirects) > MaxStaticRedirects {
		errs = append(errs, fmt.Errorf("source.static.redirects: at most %d", MaxStaticRedirects))
	}
	for i, r := range s.Redirects {
		pre := fmt.Sprintf("source.static.redirects[%d]: ", i)
		if !staticFromRe.MatchString(r.From) {
			errs = append(errs, errors.New(pre+"from: a path like /old or /blog/*"))
		}
		if !staticToRe.MatchString(r.To) {
			errs = append(errs, errors.New(pre+"to: a path like /new or an https:// URL"))
		}
		if r.Code != 301 && r.Code != 302 && r.Code != 307 && r.Code != 308 {
			errs = append(errs, errors.New(pre+"code: 301, 302, 307 or 308"))
		}
	}
	return errs
}
