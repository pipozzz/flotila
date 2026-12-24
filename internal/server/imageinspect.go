package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/registry"
)

// Image inspection (#681): the config of an image read from its registry
// with the stored credentials, and what the app form can take from it
// (port, volumes, user, health check). Env values never leave: only names.

type imageInspectCache struct {
	mu sync.Mutex
	m  map[string]imageInspectEntry
}

type imageInspectEntry struct {
	cfg   *registry.ImageConfig
	until time.Time
}

const (
	inspectTagTTL    = 5 * time.Minute // a tag may move
	inspectDigestTTL = 24 * time.Hour  // a digest never does
	inspectCacheMax  = 500
)

// ImageHints is what the app form fills in from an image's config.
type ImageHints struct {
	Port       int      `json:"port,omitempty"`      // the lowest exposed TCP port
	UDPPorts   []int    `json:"udp_ports,omitempty"` // exposed UDP ports
	ExtraPorts []int    `json:"extra_ports,omitempty"`
	Volumes    []string `json:"volumes,omitempty"`
	UID        *int     `json:"uid,omitempty"`  // numeric user (volume ownership)
	User       string   `json:"user,omitempty"` // as written in the image
	RunsAsRoot bool     `json:"runs_as_root"`
	HealthPath string   `json:"health_path,omitempty"` // from a HEALTHCHECK calling curl/wget on localhost
	HealthPort int      `json:"health_port,omitempty"`
	Summary    []string `json:"summary"` // "port 8080", "volume /data", "runs as uid 1000"
}

type imageInspectResult struct {
	*registry.ImageConfig
	Hints ImageHints `json:"hints"`
}

// inspectImage reads (or remembers) the image's config.
func (s *Server) inspectImage(ctx context.Context, image string) (*registry.ImageConfig, error) {
	key := image
	s.imgInspect.mu.Lock()
	if e, ok := s.imgInspect.m[key]; ok && time.Now().Before(e.until) {
		s.imgInspect.mu.Unlock()
		return e.cfg, nil
	}
	s.imgInspect.mu.Unlock()
	var prefer []string
	if pools, err := s.poolArchs(false); err == nil {
		seen := map[string]bool{}
		for _, archs := range pools {
			for a := range archs {
				seen[a] = true
			}
		}
		// amd64 first when the cluster has it (the usual case), then the rest.
		if seen["amd64"] {
			prefer = append(prefer, "linux/amd64")
		}
		var rest []string
		for a := range seen {
			if a != "amd64" {
				rest = append(rest, "linux/"+a)
			}
		}
		sort.Strings(rest)
		prefer = append(prefer, rest...)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cfg, err := s.registryClient().Inspect(cctx, image, prefer...)
	if err != nil {
		return nil, err
	}
	ttl := inspectTagTTL
	if strings.Contains(image, "@sha256:") {
		ttl = inspectDigestTTL
	}
	s.imgInspect.mu.Lock()
	if s.imgInspect.m == nil || len(s.imgInspect.m) >= inspectCacheMax {
		s.imgInspect.m = map[string]imageInspectEntry{}
	}
	s.imgInspect.m[key] = imageInspectEntry{cfg: cfg, until: time.Now().Add(ttl)}
	s.imgInspect.mu.Unlock()
	return cfg, nil
}

// canInspect: images of the build registry are read with the control
// plane's push login, so only a deployer of the project the repository
// belongs to (`<project>--…`) may read them; other registries need the
// deployer role somewhere (needAny) and, with ?project=, in that project.
func canInspect(id identity, buildHost, image, project string) error {
	if project != "" && !id.roleIn(project).Allows(auth.Deployer) {
		return fmt.Errorf("project %q not found", project)
	}
	r := registry.Parse(image)
	if buildHost == "" || r.Host != buildHost {
		return nil
	}
	owner, _, ok := strings.Cut(r.Repo, app.Sep)
	if !ok {
		if id.everywhere() {
			return nil
		}
		return errors.New("images of the build registry outside a project are only readable by admins")
	}
	if !id.roleIn(owner).Allows(auth.Deployer) {
		return fmt.Errorf("image %s belongs to project %q, which you cannot deploy to", r.Name, owner)
	}
	return nil
}

// validImageRef: a reference as a PUT would take it (no spaces, a sane length).
var imageRefRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@+-]{0,254}$`)

func (s *Server) getImageInspect(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	image := strings.TrimSpace(q.Get("image"))
	if !imageRefRe.MatchString(strings.ToLower(image)) || strings.Contains(image, "..") {
		httpErr(w, 400, errors.New("image: give an image reference like nginx:1.27 or ghcr.io/org/app:tag"))
		return
	}
	buildHost, _, _ := strings.Cut(s.buildOpts().Registry, "/")
	if err := canInspect(who(r), buildHost, image, q.Get("project")); err != nil {
		httpErr(w, 403, err)
		return
	}
	cfg, err := s.inspectImage(r.Context(), image)
	if errors.Is(err, registry.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("image %s not found in its registry", image))
		return
	} else if err != nil {
		httpErr(w, 502, fmt.Errorf("reading %s: %w", image, err))
		return
	}
	writeJSON(w, imageInspectResult{ImageConfig: cfg, Hints: imageHints(cfg)})
}

// healthCmdRe finds a curl/wget call on the container's own address.
var healthCmdRe = regexp.MustCompile(`\b(?:curl|wget)\b[^|;&]*?\bhttps?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\])(?::(\d{1,5}))?(/[^\s'"|;&]*)?`)

// imageHints works out what the app form fills in.
func imageHints(c *registry.ImageConfig) ImageHints {
	h := ImageHints{Summary: []string{}}
	for _, p := range c.ExposedPorts {
		n, proto, _ := strings.Cut(p, "/")
		v, err := strconv.Atoi(n)
		if err != nil || v < 1 || v > 65535 {
			continue
		}
		switch proto {
		case "udp":
			h.UDPPorts = append(h.UDPPorts, v)
		default:
			if h.Port == 0 {
				h.Port = v
			} else {
				h.ExtraPorts = append(h.ExtraPorts, v)
			}
		}
	}
	h.Volumes = slices.Clone(c.Volumes)
	h.User = c.User
	user, _, _ := strings.Cut(c.User, ":")
	switch {
	case user == "" || user == "root" || user == "0":
		h.RunsAsRoot = true
	default:
		if v, err := strconv.Atoi(user); err == nil && v >= 0 {
			h.UID = &v
		}
	}
	if hc := c.Healthcheck; hc != nil && len(hc.Test) > 1 {
		if m := healthCmdRe.FindStringSubmatch(strings.Join(hc.Test[1:], " ")); m != nil {
			h.HealthPath = m[2]
			if h.HealthPath == "" {
				h.HealthPath = "/"
			}
			if v, err := strconv.Atoi(m[1]); err == nil {
				h.HealthPort = v
			}
		}
	}
	if h.Port != 0 {
		h.Summary = append(h.Summary, fmt.Sprintf("port %d", h.Port))
	}
	for _, p := range h.ExtraPorts {
		h.Summary = append(h.Summary, fmt.Sprintf("port %d", p))
	}
	for _, p := range h.UDPPorts {
		h.Summary = append(h.Summary, fmt.Sprintf("port %d/udp", p))
	}
	for _, v := range h.Volumes {
		h.Summary = append(h.Summary, "volume "+v)
	}
	switch {
	case h.RunsAsRoot:
		h.Summary = append(h.Summary, "runs as root")
	case h.UID != nil:
		h.Summary = append(h.Summary, fmt.Sprintf("runs as uid %d", *h.UID))
	default:
		h.Summary = append(h.Summary, "runs as user "+user)
	}
	if h.HealthPath != "" {
		h.Summary = append(h.Summary, "health check "+h.HealthPath)
	}
	return h
}
