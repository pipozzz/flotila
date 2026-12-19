// Package regtest is an in-memory OCI registry for tests: manifests by
// tag or digest, blobs, monolithic uploads, optional basic auth.
package regtest

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// Registry serves /v2/.
type Registry struct {
	*httptest.Server
	User, Pass string // basic auth when set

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
