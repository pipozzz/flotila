package templates

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchUpstream(t *testing.T) {
	files := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(b))
	}))
	defer srv.Close()
	ctx, base := context.Background(), srv.URL+"/"

	if up, err := FetchUpstream(ctx, srv.Client(), base); up != nil || err != nil {
		t.Fatalf("a registry without it: %v %v", up, err)
	}
	files["/site/stats.json"] = `{"projects": {
	  "ghost": {"repo": "https://github.com/TryGhost/Ghost", "site": "https://ghost.org", "stars": 56116, "license": "MIT",
	    "release": "v6.85.2", "released": "2026-12-27", "active": "2026-12-31", "logo": true},
	  "evil": {"repo": "javascript:alert(1)", "site": "https://u:p@x.example", "stars": -4, "release": "a\u0007b",
	    "released": "yesterday", "license": "` + strings.Repeat("x", 101) + `", "archived": true, "logo": false},
	  "Bad/../Name": {"stars": 1}}}`
	up, err := FetchUpstream(ctx, srv.Client(), base)
	if err != nil || len(up) != 2 {
		t.Fatalf("%v %v", up, err)
	}
	if g := *up["ghost"]; g != (Upstream{Repo: "https://github.com/TryGhost/Ghost", Site: "https://ghost.org", Stars: 56116, License: "MIT",
		Release: "v6.85.2", Released: "2026-12-27", Active: "2026-12-31", HasLogo: true}) {
		t.Errorf("ghost: %+v", g)
	}
	if e := *up["evil"]; e != (Upstream{Archived: true}) {
		t.Errorf("evil: %+v", e)
	}
	files["/site/stats.json"] = "nope"
	if _, err := FetchUpstream(ctx, srv.Client(), base); err == nil {
		t.Error("broken JSON accepted")
	}

	files["/site/logos/ghost.webp"] = "RIFF\x04\x00\x00\x00WEBPxxxx"
	if b, err := FetchLogo(ctx, srv.Client(), base, "ghost"); err != nil || len(b) != 16 {
		t.Errorf("logo: %d %v", len(b), err)
	}
	for _, bad := range []string{"<svg onload=alert(1)>", "RIFF", "RIFF....WEBP" + strings.Repeat("x", maxLogo)} {
		files["/site/logos/bad.webp"] = bad
		if _, err := FetchLogo(ctx, srv.Client(), base, "bad"); err == nil {
			t.Errorf("accepted %.20q", bad)
		}
	}
	// A template's own source cannot claim it.
	tpl, err := Parse([]byte("name: x\nupstream: {stars: 5}\napps: {\"${name}\": {image: a}}\n"))
	if err != nil || tpl.Upstream != nil {
		t.Errorf("from the source: %+v %v", tpl, err)
	}
}
