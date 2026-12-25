package server

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/cosign"
	"github.com/pipozzz/flotila/internal/provenance"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// SLSA provenance of builds (#749): once a build succeeds, before it is
// deployed, the control plane writes an in-toto Statement v1 with a SLSA
// v1 predicate about the image's digest (source, commit, builder and the
// digest of its input, build argument names, platforms, times) and
// attaches it to the image as a cosign attestation, signed with the
// project's key when the project signs its builds. A record per build in
// flotila/provenance/<app> (the app that owns the build job) lets the
// Builds tab and the security checklist show it without reading the
// registry. With signatures.require_provenance a deploy also needs a
// provenance attestation signed by a trusted key (verifyImage).

const provenanceKeep = 50

func provenancePath(appID string) string { return "flotila/provenance/" + appID }

// provenanceRecord is what was attested for one build.
type provenanceRecord struct {
	Image  string    `json:"image"`
	Digest string    `json:"digest,omitempty"`
	Signed bool      `json:"signed"`
	At     time.Time `json:"at"`
	Error  string    `json:"error,omitempty"`
}

// state is the record as the builds list shows it.
func (r provenanceRecord) state() string {
	switch {
	case r.Error != "":
		return "failed"
	case r.Signed:
		return "signed"
	}
	return "unsigned"
}

// provenanceRecords reads an app's records by build ID.
func (s *Server) provenanceRecords(appID string) map[string]provenanceRecord {
	items, err := s.store.GetVar("default", provenancePath(appID))
	if err != nil || items == nil {
		return nil
	}
	out := map[string]provenanceRecord{}
	for k, v := range items {
		var r provenanceRecord
		if json.Unmarshal([]byte(v), &r) == nil {
			out[k] = r
		}
	}
	return out
}

func (s *Server) putProvenanceRecord(appID, build string, rec provenanceRecord) {
	items, err := s.store.GetVar("default", provenancePath(appID))
	if err != nil {
		slog.Warn("provenance: record", "app", appID, "err", err)
		return
	}
	if items == nil {
		items = map[string]string{}
	}
	b, _ := json.Marshal(rec)
	items[build] = string(b)
	for len(items) > provenanceKeep { // build IDs start with their time
		delete(items, slices.Sorted(maps.Keys(items))[0])
	}
	if err := s.store.PutVar("default", provenancePath(appID), items); err != nil {
		slog.Warn("provenance: record", "app", appID, "err", err)
	}
}

// buildInputLine finds the builder and input digest a build printed
// (render.BuildInputMark): "<builder> <sha256 hex>".
func buildInputLine(out []byte) (builder, digest string) {
	for _, line := range bytes.Split(out, []byte("\n")) {
		v, ok := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte(render.BuildInputMark))
		if !ok {
			continue
		}
		b, d, _ := strings.Cut(strings.TrimSpace(string(v)), " ")
		if (b == app.BuilderDockerfile || b == app.BuilderRailpack || b == app.BuilderStatic) && len(d) == 64 && strings.Trim(d, "0123456789abcdef") == "" {
			builder, digest = b, d
		}
	}
	return builder, digest
}

// attestBuild writes the provenance of a succeeded build of src (the app
// that owns the build job) once; errors are logged and recorded, never
// returned: the deploy's policy decides what a missing one means.
func (s *Server) attestBuild(ctx context.Context, src *app.App, b buildView) {
	if src == nil || src.Source == nil || b.ID == "" || b.Image == "" || s.buildOpts().Registry == "" {
		return
	}
	if r, ok := s.provenanceRecords(src.ID)[b.ID]; ok && r.Error == "" {
		return
	}
	rec, err := s.makeAttestation(ctx, src, b)
	if err != nil {
		slog.Warn("provenance", "app", src.ID, "build", b.ID, "err", err)
		rec.Error = err.Error()
	} else {
		slog.Info("provenance attested", "app", src.ID, "build", b.ID, "digest", rec.Digest, "signed", rec.Signed)
	}
	s.putProvenanceRecord(src.ID, b.ID, rec)
}

func (s *Server) makeAttestation(ctx context.Context, src *app.App, b buildView) (provenanceRecord, error) {
	rec := provenanceRecord{Image: b.Image, At: time.Now().UTC()}
	ctx, cancel := context.WithTimeout(ctx, signatureTimeout)
	defer cancel()
	g := src.Source
	in := provenance.Input{App: src.ID, Project: src.Project, Environment: src.Environment, Build: b.ID,
		Ref: b.Ref, Context: strings.Trim(g.Context, "/"), Dockerfile: cmp.Or(g.Dockerfile, "Dockerfile"),
		BuildSecrets: g.BuildSecrets, Cache: b.Cache, Version: Version, Started: b.Started, Finished: b.Finished}
	for k := range g.BuildArgs {
		in.BuildArgs = append(in.BuildArgs, k)
	}
	if strings.HasPrefix(b.Ref, "upload:") || g.Upload {
		in.Upload = true
	} else {
		in.Repository = g.Repo
	}
	if b.allocID != "" {
		if al, _, err := s.nomad.Allocations().Info(b.allocID, sysQ); err == nil {
			out := s.logFiles(al, "build", "stdout", 64<<10)
			in.Commit = commitLine(out)
			in.Builder, in.InputDigest = buildInputLine(out)
			if in.Finished.IsZero() {
				if ts := al.TaskStates["build"]; ts != nil && !ts.FinishedAt.IsZero() {
					in.Finished = ts.FinishedAt
				}
			}
		}
	}
	if in.Builder == "" {
		in.Builder = g.Builder
	}
	if in.Commit == "" && shaRe.MatchString(b.Ref) {
		in.Commit = b.Ref
	}
	c := s.registryClient()
	digest, err := c.Digest(ctx, b.Image)
	if err != nil {
		return rec, err
	}
	rec.Digest = digest
	ref := registry.Parse(b.Image)
	in.Image, in.Digest, in.Tag = ref.Host+"/"+ref.Repo, digest, ref.Tag
	if ps, err := c.PlatformManifests(ctx, b.Image, digest); err == nil {
		for _, p := range ps {
			if p.Platform != "" {
				in.Platforms = append(in.Platforms, p.Platform)
			}
		}
	}
	in.BuildKit, _ = c.BuildKitAttestations(ctx, b.Image, digest)
	st, err := provenance.Make(in)
	if err != nil {
		return rec, err
	}
	body, err := json.Marshal(st)
	if err != nil {
		return rec, err
	}
	var key *ecdsa.PrivateKey
	if p, err := s.store.GetProject(src.Project); err == nil && p.Signatures != nil && p.Signatures.SignBuilds {
		priv, _, err := s.projectKey(src.Project, true)
		if err != nil {
			return rec, err
		}
		if key, err = cosign.ParsePrivateKey(priv); err != nil {
			return rec, err
		}
	}
	if err := cosign.Attest(ctx, c, b.Image, digest, body, key); err != nil {
		return rec, err
	}
	rec.Signed = key != nil
	return rec, nil
}

// buildOwner is the app whose build job made an app's builds: its own,
// or a follower's source.
func (s *Server) buildOwner(a *app.App) *app.App {
	if f := a.FollowsApp(); f != "" {
		src, err := s.store.Get(f)
		if err != nil {
			return nil
		}
		return src
	}
	return a
}

// provenanceFacts: what was attested for the build a runs (nil when a
// does not run a build of its own or its source's).
func (s *Server) provenanceFacts(a *app.App) *app.ProvenanceFacts {
	if a.Source == nil || a.Image == "" {
		return nil
	}
	owner := s.buildOwner(a)
	if owner == nil {
		return nil
	}
	f := &app.ProvenanceFacts{}
	var newest string
	for id, rec := range s.provenanceRecords(owner.ID) {
		if rec.Image != a.Image || id < newest {
			continue
		}
		newest = id
		f.Found, f.Signed, f.Error = rec.Error == "", rec.Signed, rec.Error
	}
	return f
}

// verifyProvenance checks the image at digest for SLSA provenance signed
// by one of keys.
func (s *Server) verifyProvenance(ctx context.Context, image, digest string, keys []cosign.Key) (*app.ProvenanceCheck, error) {
	att, err := cosign.VerifyAttestation(ctx, s.registryClient(), image, digest, provenance.PredicateType, keys)
	if err != nil {
		return nil, err
	}
	st, err := provenance.Parse(att.Statement)
	if err != nil {
		return nil, err
	}
	sum := st.Summarize()
	return &app.ProvenanceCheck{Key: att.Key, BuilderID: sum.BuilderID, Repository: sum.Repository, Commit: sum.Commit, Build: sum.Build}, nil
}

// buildProvenance: GET /api/apps/{name}/builds/{id}/provenance → the
// build's provenance as stored with its image, and whether a trusted key
// signed it.
func (s *Server) buildProvenance(w http.ResponseWriter, r *http.Request) {
	name, id := r.PathValue("name"), r.PathValue("id")
	a, err := s.store.Get(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	bs, err := s.builds(name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	var b *buildView
	for i := range bs {
		if bs[i].ID == id {
			b = &bs[i]
		}
	}
	if b == nil || b.Image == "" {
		httpErr(w, 404, errors.New("build not found"))
		return
	}
	out := map[string]any{"app": a.ID, "build": id, "image": b.Image, "attested": false, "signed": false, "verified": false}
	owner := s.buildOwner(a)
	if owner != nil {
		if rec, ok := s.provenanceRecords(owner.ID)[id]; ok {
			out["recorded"] = rec
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), signatureTimeout)
	defer cancel()
	c := s.registryClient()
	digest, err := c.Digest(ctx, b.Image)
	if err != nil {
		out["error"] = err.Error()
		writeJSON(w, out)
		return
	}
	out["digest"] = digest
	var keys []cosign.Key
	if p, err := s.store.GetProject(a.Project); err == nil {
		sp := p.Signatures
		if sp == nil {
			sp = &app.SignaturePolicy{}
		}
		if keys, err = s.trustedKeys(a.Project, sp); err != nil {
			out["key_error"] = err.Error()
		}
	}
	as, err := cosign.Attestations(ctx, c, b.Image, digest, provenance.PredicateType, keys)
	if err != nil {
		out["error"] = err.Error()
		writeJSON(w, out)
		return
	}
	if len(as) == 0 {
		writeJSON(w, out)
		return
	}
	pick := as[len(as)-1] // the newest
	for _, at := range as {
		if at.Key != "" {
			pick = at
			break
		}
	}
	out["attested"], out["signed"], out["verified"] = true, pick.Signed, pick.Key != ""
	if pick.Key != "" {
		out["key"] = pick.Key
	}
	out["statement"] = json.RawMessage(pick.Statement)
	out["envelope"] = pick.Envelope
	if st, err := provenance.Parse(pick.Statement); err == nil {
		out["summary"] = st.Summarize()
	}
	writeJSON(w, out)
}
