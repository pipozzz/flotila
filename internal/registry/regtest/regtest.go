// Package regtest is an in-memory OCI registry for tests: manifests by
// tag or digest, blobs, monolithic uploads, optional basic auth.
package regtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
)

// Registry serves /v2/.
type Registry struct {
	*httptest.Server
	User, Pass string // basic auth when set
	// Deleted lists the manifests deleted (repo@digest), in order.
	Deleted []string

	mu        sync.Mutex
	manifests map[string][]byte // repo + "@" + tag or digest
	types     map[string]string
	blobs     map[string][]byte
}

// New starts a registry; Close it.
func New() *Registry {
	r := &Registry{manifests: map[string][]byte{}, types: map[string]string{}, blobs: map[string][]byte{}}
	r.Server = httptest.NewServer(http.HandlerFunc(r.serve))
	return r
}

// Host is the registry's host:port (127.0.0.1: plain HTTP).
func (r *Registry) Host() string { return strings.TrimPrefix(r.URL, "http://") }

func digestOf(b []byte) string {
	h := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(h[:])
}

// PutImage stores a manifest under repo:tag and returns its digest.
func (r *Registry) PutImage(repo, tag string, manifest []byte) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := digestOf(manifest)
	for _, ref := range []string{tag, d} {
		r.manifests[repo+"@"+ref] = manifest
		r.types[repo+"@"+ref] = "application/vnd.oci.image.manifest.v1+json"
	}
	return d
}

// PutIndex stores an image index under repo:tag (OCI index media type)
// with one image per platform ("linux/arm/v7" style keys; the manifests
// stored by digest) and, as BuildKit pushes them, an attestation manifest
// per platform. It returns the index's digest and the platforms' digests.
func (r *Registry) PutIndex(repo, tag string, platforms map[string][]byte) (string, map[string]string) {
	type plat struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant,omitempty"`
	}
	type entry struct {
		MediaType   string            `json:"mediaType"`
		Digest      string            `json:"digest"`
		Size        int               `json:"size"`
		Platform    plat              `json:"platform"`
		Annotations map[string]string `json:"annotations,omitempty"`
	}
	keys := make([]string, 0, len(platforms))
	for k := range platforms {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	r.mu.Lock()
	defer r.mu.Unlock()
	children := map[string]string{}
	var entries []entry
	for _, k := range keys {
		m := platforms[k]
		d := digestOf(m)
		children[k] = d
		r.manifests[repo+"@"+d], r.types[repo+"@"+d] = m, "application/vnd.oci.image.manifest.v1+json"
		parts := strings.SplitN(k, "/", 3)
		p := plat{OS: parts[0], Architecture: parts[1]}
		if len(parts) == 3 {
			p.Variant = parts[2]
		}
		entries = append(entries, entry{MediaType: "application/vnd.oci.image.manifest.v1+json", Digest: d, Size: len(m), Platform: p})
	}
	for _, k := range keys {
		att := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"size":1},"layers":[{"size":7}],"subject":"` + children[k] + `"}`)
		d := digestOf(att)
		r.manifests[repo+"@"+d], r.types[repo+"@"+d] = att, "application/vnd.oci.image.manifest.v1+json"
		entries = append(entries, entry{MediaType: "application/vnd.oci.image.manifest.v1+json", Digest: d, Size: len(att),
			Platform:    plat{OS: "unknown", Architecture: "unknown"},
			Annotations: map[string]string{"vnd.docker.reference.digest": children[k], "vnd.docker.reference.type": "attestation-manifest"}})
	}
	idx, _ := json.Marshal(map[string]any{"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": entries})
	d := digestOf(idx)
	for _, ref := range []string{tag, d} {
		r.manifests[repo+"@"+ref], r.types[repo+"@"+ref] = idx, "application/vnd.oci.image.index.v1+json"
	}
	return d, children
}

// PutBlob stores a blob (any repository may read it) and returns its digest.
func (r *Registry) PutBlob(b []byte) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := digestOf(b)
	r.blobs[d] = b
	return d
}

// Tag points repo:tag at the manifest already stored under digest.
func (r *Registry) Tag(repo, tag, digest string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := repo + "@" + digest
	r.manifests[repo+"@"+tag], r.types[repo+"@"+tag] = r.manifests[k], r.types[k]
}

// Has reports whether repo has a manifest for ref.
func (r *Registry) Has(repo, ref string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.manifests[repo+"@"+ref]
	return ok
}

func (r *Registry) serve(w http.ResponseWriter, q *http.Request) {
	if r.User != "" {
		if u, p, ok := q.BasicAuth(); !ok || u != r.User || p != r.Pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="regtest"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	path := strings.TrimPrefix(q.URL.Path, "/v2/")
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case path == "_catalog" && q.Method == http.MethodGet:
		repos := map[string]bool{}
		for k := range r.manifests {
			repo, _, _ := strings.Cut(k, "@")
			repos[repo] = true
		}
		out := []string{}
		for repo := range repos {
			out = append(out, repo)
		}
		sort.Strings(out)
		json.NewEncoder(w).Encode(map[string]any{"repositories": out})
	case strings.HasSuffix(path, "/tags/list") && q.Method == http.MethodGet:
		repo := strings.TrimSuffix(path, "/tags/list")
		tags := []string{}
		for k := range r.manifests {
			if rp, ref, _ := strings.Cut(k, "@"); rp == repo && !strings.HasPrefix(ref, "sha256:") {
				tags = append(tags, ref)
			}
		}
		if len(tags) == 0 {
			http.Error(w, `{"errors":[{"code":"NAME_UNKNOWN"}]}`, http.StatusNotFound)
			return
		}
		sort.Strings(tags)
		json.NewEncoder(w).Encode(map[string]any{"name": repo, "tags": tags})
	case strings.Contains(path, "/manifests/"):
		repo, ref, _ := strings.Cut(path, "/manifests/")
		key := repo + "@" + ref
		switch q.Method {
		case http.MethodGet, http.MethodHead:
			b, ok := r.manifests[key]
			if !ok {
				http.NotFound(w, q)
				return
			}
			w.Header().Set("Content-Type", r.types[key])
			w.Header().Set("Docker-Content-Digest", digestOf(b))
			if q.Method == http.MethodGet {
				w.Write(b)
			}
		case http.MethodPut:
			b, _ := io.ReadAll(q.Body)
			d := digestOf(b)
			for _, k := range []string{key, repo + "@" + d} {
				r.manifests[k], r.types[k] = b, q.Header.Get("Content-Type")
			}
			w.Header().Set("Docker-Content-Digest", d)
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			// By digest only (as the distribution spec allows), removing
			// every tag that points to it.
			if !strings.HasPrefix(ref, "sha256:") {
				http.Error(w, "delete by digest", http.StatusBadRequest)
				return
			}
			if _, ok := r.manifests[key]; !ok {
				http.NotFound(w, q)
				return
			}
			for k, b := range r.manifests {
				if rp, _, _ := strings.Cut(k, "@"); rp == repo && digestOf(b) == ref {
					delete(r.manifests, k)
					delete(r.types, k)
				}
			}
			r.Deleted = append(r.Deleted, repo+"@"+ref)
			w.WriteHeader(http.StatusAccepted)
		}
	case strings.HasSuffix(path, "/blobs/uploads/") && q.Method == http.MethodPost:
		w.Header().Set("Location", "/v2/"+path+"u1")
		w.WriteHeader(http.StatusAccepted)
	case strings.Contains(path, "/blobs/uploads/") && q.Method == http.MethodPut:
		b, _ := io.ReadAll(q.Body)
		if d := q.URL.Query().Get("digest"); d != digestOf(b) {
			http.Error(w, "digest mismatch", http.StatusBadRequest)
			return
		}
		r.blobs[digestOf(b)] = b
		w.WriteHeader(http.StatusCreated)
	case strings.Contains(path, "/blobs/"):
		_, d, _ := strings.Cut(path, "/blobs/")
		b, ok := r.blobs[d]
		if !ok {
			http.NotFound(w, q)
			return
		}
		if q.Method == http.MethodGet {
			w.Write(b)
		}
	default:
		http.NotFound(w, q)
	}
}
