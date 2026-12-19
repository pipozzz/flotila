package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/sigstore"
)

// Keyless image signatures need Sigstore's trust root (Fulcio's CA
// certificates, Rekor's keys). It comes from Sigstore's TUF repository,
// refreshed at most daily when a policy needs it, and is kept in
// flotila/sigstore (the newest verified TUF root.json, so a rotation is
// followed from there, and the trusted_root.json it led to). When the
// repository cannot be reached the stored copy is used, else the one built
// into the binary.

// SigstoreTUF (FLOTILA_SIGSTORE_TUF) is the TUF repository: empty for
// Sigstore's public one, a URL for a mirror, "off" for the built-in trust
// root only (air-gapped clusters).
var SigstoreTUF string

const (
	sigstoreVarPath = "flotila/sigstore"
	sigstoreMaxAge  = 24 * time.Hour
)

type trustRootInfo struct {
	Source      string    `json:"source"` // tuf | stored | embedded
	Fetched     time.Time `json:"fetched,omitzero"`
	RootVersion int64     `json:"root_version,omitempty"`
	URL         string    `json:"url,omitempty"`
	Error       string    `json:"error,omitempty"`
	CAs         []string  `json:"certificate_authorities"`
	Logs        []string  `json:"logs"`
}

type sigstoreCache struct {
	sigMu   sync.Mutex
	sigRoot *sigstore.TrustedRoot
	sigInfo trustRootInfo
	sigAt   time.Time
}

func rootVersion(raw []byte) int64 {
	var r struct {
		Signed struct {
			Version int64 `json:"version"`
		} `json:"signed"`
	}
	json.Unmarshal(raw, &r)
	return r.Signed.Version
}

// sigstoreRoot returns the trust root (refresh: ask the TUF repository
// now, whatever the age of the copy).
func (s *Server) sigstoreRoot(ctx context.Context, refresh bool) (*sigstore.TrustedRoot, trustRootInfo) {
	s.sigMu.Lock()
	defer s.sigMu.Unlock()
	if s.sigRoot != nil && !refresh && time.Since(s.sigAt) < time.Hour {
		return s.sigRoot, s.sigInfo
	}
	use := func(raw []byte, info trustRootInfo) bool {
		tr, err := sigstore.ParseTrustedRoot(raw)
		if err != nil {
			return false
		}
		info.CAs, info.Logs = tr.Describe()
		s.sigRoot, s.sigInfo, s.sigAt = tr, info, time.Now()
		return true
	}
	embedded := func(why string) (*sigstore.TrustedRoot, trustRootInfo) {
		if !use(sigstore.EmbeddedTrustedRoot, trustRootInfo{Source: "embedded", RootVersion: rootVersion(sigstore.EmbeddedRoot), Error: why}) {
			panic("sigstore: the embedded trust root does not parse")
		}
		return s.sigRoot, s.sigInfo
	}
	if SigstoreTUF == "off" {
		return embedded("")
	}

	// The stored copy: used as it is while fresh.
	var stored struct{ root, trusted []byte }
	var fetched time.Time
	if v, _, err := s.nomad.Variables().Peek(sigstoreVarPath, nil); err == nil && v != nil {
		stored.root, stored.trusted = []byte(v.Items["root"]), []byte(v.Items["trusted_root"])
		fetched, _ = time.Parse(time.RFC3339, v.Items["fetched"])
	}
	if len(stored.trusted) > 0 && !refresh && time.Since(fetched) < sigstoreMaxAge &&
		use(stored.trusted, trustRootInfo{Source: "tuf", Fetched: fetched, RootVersion: rootVersion(stored.root), URL: SigstoreTUF}) {
		return s.sigRoot, s.sigInfo
	}

	// Update from the newest root this cluster or this build trusts.
	start := sigstore.EmbeddedRoot
	if rootVersion(stored.root) > rootVersion(start) {
		start = stored.root
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	root, trusted, err := (&sigstore.TUF{URL: SigstoreTUF}).Update(ctx, start)
	if err == nil {
		if _, perr := sigstore.ParseTrustedRoot(trusted); perr != nil {
			err = perr
		}
	}
	if err != nil {
		slog.Warn("sigstore trust root", "err", err)
		if len(stored.trusted) > 0 && use(stored.trusted, trustRootInfo{Source: "stored", Fetched: fetched, RootVersion: rootVersion(stored.root), URL: SigstoreTUF, Error: err.Error()}) {
			return s.sigRoot, s.sigInfo
		}
		return embedded(err.Error())
	}
	now := time.Now().UTC()
	if s.writable() == nil {
		if _, _, werr := s.nomad.Variables().Update(&api.Variable{Path: sigstoreVarPath, Items: api.VariableItems{
			"root": string(root), "trusted_root": string(trusted), "fetched": now.Format(time.RFC3339)}}, nil); werr != nil {
			slog.Warn("sigstore trust root: store", "err", werr)
		}
	}
	use(trusted, trustRootInfo{Source: "tuf", Fetched: now, RootVersion: rootVersion(root), URL: SigstoreTUF})
	return s.sigRoot, s.sigInfo
}

// GET /api/signatures/trust-root[?refresh=true] (refresh: admin).
func (s *Server) getTrustRoot(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh") == "true" && who(r).global().Allows(auth.Admin)
	_, info := s.sigstoreRoot(r.Context(), refresh)
	writeJSON(w, info)
}
