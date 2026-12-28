// Package registry lists image tags (OCI distribution API: anonymous, with
// a bearer token the registry hands out, or with stored credentials) and
// picks upgrades.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
)

// Ref is an image reference split up.
type Ref struct {
	Host string // registry host, e.g. registry-1.docker.io
	Repo string // e.g. library/ghost
	Tag  string // "" if none (latest)
	Name string // as written, without the tag: ghost, ghcr.io/x/y
}

// Parse splits an image reference. Digests are not tags: Tag is "".
func Parse(image string) Ref {
	name, _, _ := strings.Cut(image, "@")
	var tag string
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	r := Ref{Name: name, Tag: tag}
	first, rest, ok := strings.Cut(name, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		r.Host, r.Repo = first, rest
	} else {
		r.Host, r.Repo = "registry-1.docker.io", name
		if !strings.Contains(name, "/") {
			r.Repo = "library/" + name
		}
	}
	if r.Host == "docker.io" || r.Host == "index.docker.io" {
		r.Host = "registry-1.docker.io"
	}
	return r
}

// Client lists tags. Insecure hosts are reached over plain HTTP.
type Client struct {
	HTTP     *http.Client
	Insecure []string
	MaxPages int // default 30 (30 000 tags)
	// Auth returns the credentials stored for a host ("" if none).
	Auth func(host string) (username, password string)
	// Current gives the name an image has now (nil: as written): images
	// signed under the build registry's earlier host still count.
	Current func(image string) string
}

// defaultHTTP reaches registries on private networks (the build
// registry), never loopback, link-local, metadata or the cluster's ports
// (netguard): image references come from users.
var defaultHTTP = netguard.Private.Client(60 * time.Second)

var linkRe = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// Tags returns every tag of the image's repository.
func (c *Client) Tags(ctx context.Context, image string) ([]string, error) {
	r := Parse(image)
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	scheme := "https"
	// Like Docker: registries on the loopback interface speak plain HTTP.
	if h, _, _ := strings.Cut(r.Host, ":"); h == "localhost" || h == "127.0.0.1" || slices.Contains(c.Insecure, r.Host) {
		scheme = "http"
	}
	next := fmt.Sprintf("%s://%s/v2/%s/tags/list?n=1000", scheme, r.Host, r.Repo)
	var user, pass string
	if c.Auth != nil {
		user, pass = c.Auth(r.Host)
	}
	var authz string // Authorization header once the registry asked for one
	var tags []string
	pages := c.MaxPages
	if pages == 0 {
		pages = 30
	}
	for page := 0; next != "" && page < pages; page++ {
		resp, err := get(ctx, hc, next, authz)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && authz == "" {
			ch := resp.Header.Get("WWW-Authenticate")
			resp.Body.Close()
			if authz, err = authorize(ctx, hc, ch, user, pass); err != nil {
				return nil, fmt.Errorf("%s: %w", r.Name, err)
			}
			page--
			continue
		}
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			return nil, fmt.Errorf("%s: tags: HTTP %d %s", r.Name, resp.StatusCode, strings.TrimSpace(string(b)))
		}
		var body struct {
			Tags []string `json:"tags"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: tags: %w", r.Name, err)
		}
		tags = append(tags, body.Tags...)
		next = ""
		if m := linkRe.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
			u, err := url.Parse(m[1])
			if err == nil {
				base, _ := url.Parse(fmt.Sprintf("%s://%s/", scheme, r.Host))
				next = base.ResolveReference(u).String()
			}
		}
	}
	return tags, nil
}

func get(ctx context.Context, hc *http.Client, u, authz string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	return hc.Do(req)
}

// authorize answers a WWW-Authenticate challenge: Basic with the stored
// credentials, or Bearer with a token from the realm (anonymous, or
// authenticated with the stored credentials).
func authorize(ctx context.Context, hc *http.Client, challenge, user, pass string) (string, error) {
	if strings.HasPrefix(strings.ToLower(challenge), "basic") {
		if user == "" {
			return "", errors.New("registry needs credentials (add them under Registries)")
		}
		req, _ := http.NewRequest(http.MethodGet, "http://x/", nil)
		req.SetBasicAuth(user, pass)
		return req.Header.Get("Authorization"), nil
	}
	token, err := fetchToken(ctx, hc, challenge, user, pass)
	if err != nil {
		return "", err
	}
	return "Bearer " + token, nil
}

var paramRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// fetchToken gets a pull token from the realm a registry names.
func fetchToken(ctx context.Context, hc *http.Client, challenge, user, pass string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(challenge), "bearer ") {
		return "", fmt.Errorf("registry auth: unsupported challenge %q", challenge)
	}
	p := map[string]string{}
	for _, m := range paramRe.FindAllStringSubmatch(challenge, -1) {
		p[m[1]] = m[2]
	}
	if p["realm"] == "" {
		return "", errors.New("registry auth: no realm")
	}
	q := url.Values{}
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	if p["scope"] != "" {
		q.Set("scope", p["scope"])
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p["realm"]+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if user == "" {
			return "", fmt.Errorf("registry auth: HTTP %d (private image? add credentials under Registries)", resp.StatusCode)
		}
		return "", fmt.Errorf("registry auth: HTTP %d (credentials rejected?)", resp.StatusCode)
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return "", err
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	return t.Token, nil
}

// Version is a tag like v1.11, 5.120.1-alpine or 17-alpine.
type Version struct {
	Prefix string // "v" or ""
	Nums   []int
	Suffix string // "-alpine", "" …
}

var verRe = regexp.MustCompile(`^(v?)(\d+(?:\.\d+)*)([-_+].*)?$`)

func ParseVersion(tag string) (Version, bool) {
	m := verRe.FindStringSubmatch(tag)
	if m == nil {
		return Version{}, false
	}
	v := Version{Prefix: m[1], Suffix: m[3]}
	for _, s := range strings.Split(m[2], ".") {
		n, err := strconv.Atoi(s)
		if err != nil {
			return Version{}, false
		}
		v.Nums = append(v.Nums, n)
	}
	return v, true
}

func (v Version) String() string {
	s := make([]string, len(v.Nums))
	for i, n := range v.Nums {
		s[i] = strconv.Itoa(n)
	}
	return v.Prefix + strings.Join(s, ".") + v.Suffix
}

// Policies: how far an upgrade may go.
const (
	Patch = "patch" // same major and minor (needs a three-part tag)
	Minor = "minor" // same major
	Major = "major" // any newer
)

// Newest returns the newest tag the policy allows over current, or "" if
// current is newest (or is not a version: latest, a digest, a name). Only
// tags of the same shape count: same prefix, number of parts and suffix,
// so 5.120-alpine never becomes 6.0 or 5.121-rc1, and the floating tag
// 5-alpine can become 6-alpine (with major).
func Newest(current string, tags []string, policy string) string {
	cur, ok := ParseVersion(current)
	if !ok {
		return ""
	}
	fixed := map[string]int{Patch: 2, Minor: 1, Major: 0}[policy]
	if policy == Patch && len(cur.Nums) < 3 {
		return ""
	}
	return newest(cur, tags, fixed)
}

// NewestInSeries returns the newest tag of current's shape whose first
// keep numbers equal current's ("" if current is newest, is not a
// version, or has no more than keep numbers: a floating tag like
// 17-alpine already follows its series). A database's minor updates keep
// the major: 16.4 → 16.6 with keep 1, 8.4.3 → 8.4.5 with keep 2.
func NewestInSeries(current string, tags []string, keep int) string {
	cur, ok := ParseVersion(current)
	if !ok || len(cur.Nums) <= keep {
		return ""
	}
	return newest(cur, tags, keep)
}

func newest(cur Version, tags []string, fixed int) string {
	best := cur
	for _, t := range tags {
		v, ok := ParseVersion(t)
		if !ok || v.Prefix != cur.Prefix || v.Suffix != cur.Suffix || len(v.Nums) != len(cur.Nums) {
			continue
		}
		if !slices.Equal(v.Nums[:min(fixed, len(v.Nums))], cur.Nums[:min(fixed, len(cur.Nums))]) {
			continue
		}
		if slices.Compare(v.Nums, best.Nums) > 0 {
			best = v
		}
	}
	if slices.Equal(best.Nums, cur.Nums) {
		return ""
	}
	return best.String()
}
