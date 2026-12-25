package server

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/cosign"
	"github.com/pipozzz/flotila/internal/provenance"
	"github.com/pipozzz/flotila/internal/registry/regtest"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestBuildInputLine(t *testing.T) {
	h := strings.Repeat("ab", 32)
	out := []byte("flotila: builder dockerfile\n" + render.BuildInputMark + "dockerfile " + h + "\r\n" +
		render.BuildInputMark + "evil " + h + "\n" + render.BuildInputMark + "railpack nothex\n")
	if b, d := buildInputLine(out); b != "dockerfile" || d != h {
		t.Fatalf("%q %q", b, d)
	}
	if b, d := buildInputLine([]byte("no marks")); b != "" || d != "" {
		t.Fatal(b, d)
	}
}

// A build's provenance is attached to its image (signed with the
// project's key when it signs builds), recorded per build, and a
// project that requires provenance deploys only images with one a
// trusted key signed.
func TestBuildProvenance(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	reg := regtest.New()
	defer reg.Close()
	s := &Server{nomad: nc, store: store.New(nc), build: render.BuildOpts{Registry: reg.Host()}}
	ctx := context.Background()
	const id = "shop--prod--web"
	pol := &app.SignaturePolicy{Require: true, SignBuilds: true, RequireProvenance: true}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod"}, Signatures: pol}); err != nil {
		t.Fatal(err)
	}
	src := &app.App{ID: id, Name: "web", Project: "shop", Environment: "prod",
		Source: &app.GitSource{Repo: "https://github.com/acme/web", Ref: "main", BuildArgs: map[string]string{"VERSION": "secret-ish"}, BuildSecrets: []string{"NPM_TOKEN"}}}
	img := reg.Host() + "/" + id + ":20261225-100000-aaaaaa"
	digest := reg.PutImage(id, "20261225-100000-aaaaaa", []byte(`{"schemaVersion":2,"layers":[]}`))
	sha := strings.Repeat("1", 40)
	b := buildView{ID: "20261225-100000-aaaaaa", Ref: sha, Image: img, Cache: "registry", Started: time.Now().Add(-time.Minute)}
	if err := s.signBuild(ctx, src, img); err != nil {
		t.Fatal(err)
	}
	// Signed but no provenance yet: refused.
	if _, err := s.verifyImage(ctx, "shop", pol, img); err == nil || !strings.Contains(err.Error(), "provenance required") {
		t.Fatalf("without provenance: %v", err)
	}
	s.attestBuild(ctx, src, b)
	rec, ok := s.provenanceRecords(id)[b.ID]
	if !ok || rec.Error != "" || !rec.Signed || rec.Digest != digest || rec.state() != "signed" {
		t.Fatalf("record: %+v", rec)
	}
	c, err := s.verifyImage(ctx, "shop", pol, img)
	if err != nil || c.Provenance == nil || c.Provenance.Key != app.ProjectKeyName || c.Provenance.Commit != sha || c.Provenance.Repository != "https://github.com/acme/web" {
		t.Fatalf("verify: %+v %v", c, err)
	}
	keys, _ := s.trustedKeys("shop", pol)
	as, _ := cosign.Attestations(ctx, s.registryClient(), img, digest, provenance.PredicateType, keys)
	if len(as) != 1 || strings.Contains(string(as[0].Statement), "secret-ish") || !strings.Contains(string(as[0].Statement), `"buildArgs":["VERSION"]`) {
		t.Fatalf("statement: %+v", as)
	}
	// Attested once: a second call changes nothing.
	s.attestBuild(ctx, src, b)
	if as, _ := cosign.Attestations(ctx, s.registryClient(), img, digest, "", nil); len(as) != 1 {
		t.Fatalf("attested again: %d", len(as))
	}
	// The security checklist's facts follow the record.
	run := &app.App{ID: id, Source: src.Source, Image: img}
	if f := s.provenanceFacts(run); f == nil || !f.Found || !f.Signed {
		t.Fatalf("facts: %+v", f)
	}
	sec := app.Security(run, app.SecurityFacts{Provenance: s.provenanceFacts(run)})
	if !hasCheck(sec, app.SecProvenance, app.SecPass) {
		t.Fatalf("checklist: %+v", sec.Checks)
	}
	run.Image = reg.Host() + "/" + id + ":other"
	if f := s.provenanceFacts(run); f == nil || f.Found {
		t.Fatalf("other image: %+v", f)
	}

	// Without sign_builds the provenance is a record, not a proof.
	pol2 := &app.SignaturePolicy{}
	if err := s.store.PutProject(&app.Project{Name: "blog", Environments: []string{"prod"}, Signatures: pol2}); err != nil {
		t.Fatal(err)
	}
	blog := &app.App{ID: "blog--prod--web", Project: "blog", Environment: "prod", Source: &app.GitSource{Repo: "https://github.com/acme/blog"}}
	img2 := reg.Host() + "/blog--prod--web:1"
	reg.PutImage("blog--prod--web", "1", []byte(`{"schemaVersion":2,"layers":[{}]}`))
	s.attestBuild(ctx, blog, buildView{ID: "20261225-100000-bbbbbb", Ref: "main", Image: img2})
	if rec := s.provenanceRecords(blog.ID)["20261225-100000-bbbbbb"]; rec.Signed || rec.Error != "" || rec.state() != "unsigned" {
		t.Fatalf("unsigned record: %+v", rec)
	}
	sec = app.Security(&app.App{ID: blog.ID, Source: blog.Source, Image: img2}, app.SecurityFacts{Provenance: s.provenanceFacts(&app.App{ID: blog.ID, Source: blog.Source, Image: img2})})
	if !hasCheck(sec, app.SecProvenance, app.SecWarn) {
		t.Fatalf("unsigned checklist: %+v", sec.Checks)
	}
}

func hasCheck(sec app.AppSecurity, id, status string) bool {
	for _, c := range sec.Checks {
		if c.ID == id {
			return c.Status == status
		}
	}
	return false
}
