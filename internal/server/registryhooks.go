package server

// Registry webhooks for deploy hooks: a push to a registry (Docker Hub,
// GitHub's package events for GHCR, Harbor, Quay, or a generic
// {"image","tag"}) is read into the repository and the tag (or digest)
// it pushed. The hook checks the repository against the app's image and
// deploys the tag through its normal path.

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
)

// registryPush is what a registry's webhook says was pushed.
type registryPush struct {
	Source string // dockerhub | github | harbor | quay | generic
	Repo   string // the repository as the payload names it
	// PathOnly: Repo has no registry host (Harbor without a resource
	// URL); it matches the path of the app's image on any host.
	PathOnly bool
	Tags     []string
	Digest   string
	// Ignore is set for events that are not pushes (a GitHub ping, a
	// Harbor pull): answered 200 with the reason and nothing deployed.
	Ignore string
}

// parseRegistryPush reads a registry's webhook from its headers and JSON
// body. It answers nil, nil for a body that is no registry's payload
// (a plain {"tag"} or {"ref"} call, or none).
func parseRegistryPush(h http.Header, body []byte) (*registryPush, error) {
	switch ev := h.Get("X-GitHub-Event"); ev {
	case "ping", "package", "registry_package":
		return parseGitHubPackage(ev, body)
	case "":
	default:
		// Other GitHub events (a push to a git app's hook) stay plain
		// calls, as before registry webhooks.
		return nil, nil
	}
	if len(body) == 0 {
		return nil, nil
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(body, &v) != nil {
		return nil, nil
	}
	switch {
	case v["push_data"] != nil:
		return parseDockerHub(body)
	case v["event_data"] != nil && v["type"] != nil:
		return parseHarbor(body)
	case v["updated_tags"] != nil:
		return parseQuay(body)
	case v["image"] != nil:
		return parseGeneric(body)
	}
	return nil, nil
}

func parseGitHubPackage(event string, body []byte) (*registryPush, error) {
	p := &registryPush{Source: "github"}
	if event == "ping" {
		p.Ignore = "ping"
		return p, nil
	}
	var v struct {
		Action string `json:"action"`
		Pkg    *ghPkg `json:"package"`
		RegPkg *ghPkg `json:"registry_package"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("GitHub %s event: %v", event, err)
	}
	pk := v.Pkg
	if pk == nil {
		pk = v.RegPkg
	}
	if pk == nil {
		return nil, fmt.Errorf("GitHub %s event without a package", event)
	}
	if v.Action != "published" {
		p.Ignore = "package " + v.Action
		return p, nil
	}
	if t := strings.ToLower(pk.PackageType); t != "container" && t != "docker" {
		p.Ignore = "package type " + pk.PackageType + " is not a container"
		return p, nil
	}
	pv := pk.PackageVersion
	if u := pv.PackageURL; u != "" {
		// ghcr.io/owner/name:tag (or @sha256:…): the repository as pulled.
		repo, tag, digest := splitImageRef(u)
		p.Repo = repo
		if tag != "" {
			p.Tags = append(p.Tags, tag)
		}
		p.Digest = digest
	}
	if p.Repo == "" {
		owner := pk.Namespace
		if owner == "" {
			owner = pk.Owner.Login
		}
		if owner == "" || pk.Name == "" {
			return nil, errors.New("GitHub package event without an owner or name")
		}
		host := "ghcr.io"
		if pk.Registry.URL != "" {
			host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(pk.Registry.URL, "https://"), "http://"), "/")
		}
		p.Repo = strings.ToLower(host + "/" + owner + "/" + pk.Name)
	}
	if t := pv.ContainerMetadata.Tag.Name; t != "" && !slices.Contains(p.Tags, t) {
		p.Tags = append([]string{t}, p.Tags...)
	}
	if p.Digest == "" {
		p.Digest = cmp.Or(pv.ContainerMetadata.Tag.Digest, digestOf(pv.Version), digestOf(pv.Name))
	}
	return p, nil
}

type ghPkg struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	PackageType string `json:"package_type"`
	Owner       struct {
		Login string `json:"login"`
	} `json:"owner"`
	Registry struct {
		URL string `json:"url"`
	} `json:"registry"`
	PackageVersion struct {
		Name              string `json:"name"`
		Version           string `json:"version"`
		PackageURL        string `json:"package_url"`
		ContainerMetadata struct {
			Tag struct {
				Name   string `json:"name"`
				Digest string `json:"digest"`
			} `json:"tag"`
		} `json:"container_metadata"`
	} `json:"package_version"`
}

func parseDockerHub(body []byte) (*registryPush, error) {
	var v struct {
		PushData struct {
			Tag string `json:"tag"`
		} `json:"push_data"`
		Repository struct {
			RepoName  string `json:"repo_name"`
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("Docker Hub payload: %v", err)
	}
	repo := v.Repository.RepoName
	if repo == "" && v.Repository.Name != "" {
		repo = strings.Trim(v.Repository.Namespace+"/"+v.Repository.Name, "/")
	}
	if repo == "" || v.PushData.Tag == "" {
		return nil, errors.New("Docker Hub payload without repository.repo_name or push_data.tag")
	}
	return &registryPush{Source: "dockerhub", Repo: "docker.io/" + repo, Tags: []string{v.PushData.Tag}}, nil
}

func parseHarbor(body []byte) (*registryPush, error) {
	var v struct {
		Type      string `json:"type"`
		EventData struct {
			Resources []struct {
				Digest      string `json:"digest"`
				Tag         string `json:"tag"`
				ResourceURL string `json:"resource_url"`
			} `json:"resources"`
			Repository struct {
				RepoFullName string `json:"repo_full_name"`
			} `json:"repository"`
		} `json:"event_data"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("Harbor payload: %v", err)
	}
	p := &registryPush{Source: "harbor"}
	if v.Type != "PUSH_ARTIFACT" && v.Type != "pushImage" {
		p.Ignore = "Harbor event " + v.Type + " is not a push"
		return p, nil
	}
	for _, r := range v.EventData.Resources {
		if r.ResourceURL != "" && p.Repo == "" {
			p.Repo, _, _ = splitImageRef(r.ResourceURL)
		}
		if r.Tag != "" && !slices.Contains(p.Tags, r.Tag) {
			p.Tags = append(p.Tags, r.Tag)
		}
		if p.Digest == "" {
			p.Digest = digestOf(r.Digest)
		}
	}
	if p.Repo == "" {
		// No host without a resource URL: matched by path only.
		p.Repo, p.PathOnly = v.EventData.Repository.RepoFullName, true
	}
	if p.Repo == "" || (len(p.Tags) == 0 && p.Digest == "") {
		return nil, errors.New("Harbor payload without a repository or tag")
	}
	return p, nil
}

func parseQuay(body []byte) (*registryPush, error) {
	var v struct {
		Repository  string   `json:"repository"`
		DockerURL   string   `json:"docker_url"`
		UpdatedTags []string `json:"updated_tags"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("Quay payload: %v", err)
	}
	repo := v.DockerURL
	if repo == "" && v.Repository != "" {
		repo = "quay.io/" + v.Repository
	}
	if repo == "" || len(v.UpdatedTags) == 0 {
		return nil, errors.New("Quay payload without docker_url or updated_tags")
	}
	return &registryPush{Source: "quay", Repo: repo, Tags: v.UpdatedTags}, nil
}

func parseGeneric(body []byte) (*registryPush, error) {
	var v struct {
		Image  string `json:"image"`
		Tag    string `json:"tag"`
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("payload: %v", err)
	}
	repo, tag, digest := splitImageRef(v.Image)
	if repo == "" {
		return nil, errors.New("image: a repository like ghcr.io/acme/web")
	}
	p := &registryPush{Source: "generic", Repo: repo, Digest: cmp.Or(digestOf(v.Digest), digest)}
	if t := cmp.Or(v.Tag, tag); t != "" {
		p.Tags = []string{t}
	}
	if len(p.Tags) == 0 && p.Digest == "" {
		return nil, errors.New("tag: give a tag or a digest (or image with :tag)")
	}
	return p, nil
}

// pick chooses what to deploy: the first tag the hook's filters take
// (any tag without filters), else the digest when there are no filters.
// "" with a reason when nothing fits.
func (p *registryPush) pick(filters []string) (string, string) {
	for _, t := range p.Tags {
		if tagAllowed(filters, t) {
			return t, ""
		}
	}
	if len(p.Tags) == 0 && p.Digest != "" && len(filters) == 0 {
		return p.Digest, ""
	}
	if len(p.Tags) == 0 {
		return "", "a push without a tag; the hook takes only tags " + strings.Join(filters, ", ")
	}
	return "", fmt.Sprintf("tag %s does not match the hook's tags %s", strings.Join(p.Tags, ", "), strings.Join(filters, ", "))
}

// tagAllowed: no filters take every tag; else any glob (path.Match) does.
func tagAllowed(filters []string, tag string) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		if ok, _ := path.Match(f, tag); ok {
			return true
		}
	}
	return false
}

// splitImageRef splits host/path[:tag][@sha256:…] into the repository,
// the tag and the digest.
func splitImageRef(ref string) (repo, tag, digest string) {
	ref = strings.TrimSpace(ref)
	ref = strings.TrimPrefix(strings.TrimPrefix(ref, "https://"), "http://")
	if i := strings.Index(ref, "@"); i >= 0 {
		ref, digest = ref[:i], digestOf(ref[i+1:])
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref, tag = ref[:i], ref[i+1:]
	}
	return ref, tag, digest
}

// normalRepo is a repository in one spelling: lowercase, Docker Hub's
// short names and aliases as docker.io/<namespace>/<name>.
func normalRepo(repo string) string {
	repo = strings.ToLower(strings.Trim(repo, "/"))
	host, rest, ok := strings.Cut(repo, "/")
	if !ok || (!strings.ContainsAny(host, ".:") && host != "localhost") {
		host, rest = "docker.io", repo
	}
	switch host {
	case "index.docker.io", "registry-1.docker.io", "registry.hub.docker.com", "hub.docker.com":
		host = "docker.io"
	}
	if host == "docker.io" && !strings.Contains(rest, "/") {
		rest = "library/" + rest
	}
	return host + "/" + rest
}

// matches: does the pushed repository name the app's image's?
func (p *registryPush) matches(image string) bool {
	appRepo, _, _ := splitImageRef(image)
	a := normalRepo(appRepo)
	if p.PathOnly {
		_, path, _ := strings.Cut(a, "/")
		return strings.EqualFold(strings.Trim(p.Repo, "/"), path)
	}
	return normalRepo(p.Repo) == a
}

// hookSigned checks a call to a hook with a secret: GitHub's
// X-Hub-Signature-256 (an HMAC of the body, also for any caller that
// computes it), or the secret as Harbor's auth header (Authorization:
// Bearer <secret>, or the bare secret).
func hookSigned(h http.Header, body []byte, secret string) bool {
	if sig, ok := strings.CutPrefix(h.Get("X-Hub-Signature-256"), "sha256="); ok {
		got, err := hex.DecodeString(sig)
		if err != nil {
			return false
		}
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		return hmac.Equal(got, m.Sum(nil))
	}
	if a := h.Get("Authorization"); a != "" {
		a = strings.TrimPrefix(a, "Bearer ")
		return subtle.ConstantTimeCompare([]byte(a), []byte(secret)) == 1
	}
	return false
}

func digestOf(s string) string {
	if strings.HasPrefix(s, "sha256:") && len(s) == 71 {
		return s
	}
	return ""
}
