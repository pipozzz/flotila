package provenance

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const dig = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestMakeAndSummarize(t *testing.T) {
	start := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	in := Input{Image: "reg:5000/shop--prod--web", Digest: dig, Tag: "20261225-100000-abcdef",
		App: "shop--prod--web", Project: "shop", Environment: "prod", Build: "20261225-100000-abcdef",
		Repository: "https://user:pass@github.com/acme/web?x=1#frag", Ref: "main", Commit: strings.Repeat("a", 40),
		Builder: "dockerfile", Dockerfile: "Dockerfile", InputDigest: strings.Repeat("b", 64),
		BuildArgs: []string{"VERSION", "NODE_ENV", "VERSION"}, BuildSecrets: []string{"NPM_TOKEN"},
		Platforms: []string{"linux/amd64", "linux/arm64"}, Cache: "registry", Version: "1.2.3",
		BuildKit: []string{"sha256:" + strings.Repeat("c", 64)}, Started: start, Finished: start.Add(90 * time.Second)}
	st, err := Make(in)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(st)
	js := string(b)
	for _, want := range []string{`"_type":"https://in-toto.io/Statement/v1"`, `"predicateType":"https://slsa.dev/provenance/v1"`,
		`"sha256":"0123456789abcdef`, `"uri":"git+https://github.com/acme/web@main"`, `"gitCommit":"aaaa`,
		`"buildArgs":["NODE_ENV","VERSION"]`, `"buildSecrets":["NPM_TOKEN"]`, `"invocationId":"20261225-100000-abcdef"`,
		`"startedOn":"2026-12-25T10:00:00Z"`, `"id":"https://flotila.dev/builder"`} {
		if !strings.Contains(js, want) {
			t.Errorf("missing %s in %s", want, js)
		}
	}
	// Never credentials of the repository URL.
	if strings.Contains(js, "pass") || strings.Contains(js, "frag") {
		t.Fatalf("credentials in the statement: %s", js)
	}
	back, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	s := back.Summarize()
	if s.Digest != dig || s.Repository != "https://github.com/acme/web" || s.Commit != in.Commit || s.Builder != "dockerfile" ||
		s.InputName != "Dockerfile" || s.InputDigest != "sha256:"+in.InputDigest || !slices.Equal(s.Platforms, in.Platforms) ||
		s.Build != in.Build || s.Version != "1.2.3" || len(s.BuildKit) != 1 || s.Finished == nil || !s.Finished.Equal(start.Add(90*time.Second)) {
		t.Fatalf("summary: %+v", s)
	}

	// An upload: no repository, no commit dependency.
	st, err = Make(Input{Image: "r/x", Digest: dig, Build: "b", Ref: "upload:abc", Upload: true, Builder: "railpack", InputDigest: strings.Repeat("d", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if s := st.Summarize(); !s.Upload || s.Repository != "" || s.Commit != "" || s.InputName != "railpack-plan.json" || s.Dockerfile != "" {
		t.Fatalf("upload: %+v", s)
	}
	if _, err := Make(Input{Image: "r/x", Digest: "latest", Build: "b"}); err == nil {
		t.Fatal("bad digest accepted")
	}
	if _, err := Parse([]byte(`{"_type":"https://in-toto.io/Statement/v1","predicateType":"https://cyclonedx.org/bom"}`)); err == nil {
		t.Fatal("other predicate parsed")
	}
}
