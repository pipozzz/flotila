package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]Ref{
		"ghost:5-alpine":                       {Host: "registry-1.docker.io", Repo: "library/ghost", Tag: "5-alpine", Name: "ghost"},
		"traefik/whoami:v1.11":                 {Host: "registry-1.docker.io", Repo: "traefik/whoami", Tag: "v1.11", Name: "traefik/whoami"},
		"ghcr.io/umami-software/umami:pg-1":    {Host: "ghcr.io", Repo: "umami-software/umami", Tag: "pg-1", Name: "ghcr.io/umami-software/umami"},
		"10.0.0.5:5000/flotila/x:20250101":     {Host: "10.0.0.5:5000", Repo: "flotila/x", Tag: "20250101", Name: "10.0.0.5:5000/flotila/x"},
		"localhost:5000/a@sha256:abc":          {Host: "localhost:5000", Repo: "a", Name: "localhost:5000/a"},
		"docker.io/library/postgres:17-alpine": {Host: "registry-1.docker.io", Repo: "library/postgres", Tag: "17-alpine", Name: "docker.io/library/postgres"},
	} {
		if got := Parse(in); got != want {
			t.Errorf("Parse(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestNewest(t *testing.T) {
	tags := []string{"latest", "5-alpine", "6-alpine", "6", "5.120.0-alpine", "5.120.3-alpine", "5.121.0-alpine",
		"6.0.1-alpine", "5.130.0-rc1-alpine", "5.120.4", "v1.10", "v1.11", "v1.9", "v2.0"}
	for _, c := range []struct{ cur, policy, want string }{
		{"5.120.0-alpine", Patch, "5.120.3-alpine"},
		{"5.120.0-alpine", Minor, "5.121.0-alpine"},
		{"5.120.0-alpine", Major, "6.0.1-alpine"},
		{"5.121.0-alpine", Minor, ""},
		{"5-alpine", Minor, ""},
		{"5-alpine", Major, "6-alpine"},
		{"v1.10", Minor, "v1.11"},
		{"v1.10", Patch, ""},
		{"v1.10", Major, "v2.0"},
		{"latest", Major, ""},
	} {
		if got := Newest(c.cur, tags, c.policy); got != c.want {
			t.Errorf("Newest(%s, %s) = %q, want %q", c.cur, c.policy, got, c.want)
		}
	}
}

func TestTagsTokenAndPages(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			if r.URL.Query().Get("scope") != "repository:a/b:pull" {
				t.Errorf("scope %q", r.URL.Query().Get("scope"))
			}
			w.Write([]byte(`{"token":"T"}`))
		case r.Header.Get("Authorization") != "Bearer T":
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="reg",scope="repository:a/b:pull"`)
			w.WriteHeader(401)
		case r.URL.Query().Get("last") == "":
			w.Header().Set("Link", `</v2/a/b/tags/list?n=1000&last=v1>; rel="next"`)
			w.Write([]byte(`{"tags":["v1"]}`))
		default:
			w.Write([]byte(`{"tags":["v2"]}`))
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	c := &Client{Insecure: []string{host}}
	tags, err := c.Tags(context.Background(), host+"/a/b:v1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(tags, ",") != "v1,v2" {
		t.Fatalf("tags %v", tags)
	}
}

func TestTagsWithCredentials(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		switch {
		case r.URL.Path == "/token":
			if !ok || u != "bot" || p != "pw" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"access_token":"T"}`))
		case r.URL.Path == "/v2/basic/x/tags/list":
			if !ok || u != "bot" || p != "pw" {
				w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"tags":["b1"]}`))
		case r.Header.Get("Authorization") != "Bearer T":
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="reg",scope="repository:a/b:pull"`)
			w.WriteHeader(401)
		default:
			w.Write([]byte(`{"tags":["t1"]}`))
		}
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	anon := &Client{Insecure: []string{host}}
	if _, err := anon.Tags(context.Background(), host+"/a/b:1"); err == nil {
		t.Fatal("anonymous token for a private repository")
	}
	if _, err := anon.Tags(context.Background(), host+"/basic/x:1"); err == nil {
		t.Fatal("basic auth without credentials")
	}
	c := &Client{Insecure: []string{host}, Auth: func(h string) (string, string) {
		if h != host {
			t.Errorf("auth for host %q", h)
		}
		return "bot", "pw"
	}}
	for img, want := range map[string]string{host + "/a/b:1": "t1", host + "/basic/x:1": "b1"} {
		tags, err := c.Tags(context.Background(), img)
		if err != nil || len(tags) != 1 || tags[0] != want {
			t.Fatalf("%s: %v %v", img, tags, err)
		}
	}
}

func TestNewestInSeries(t *testing.T) {
	tags := []string{"16.2", "16.4", "16.6", "16.6-alpine", "16.8-alpine", "17.2", "16", "16-alpine", "16.10rc1", "8.4.3", "8.4.5", "8.4.12", "8.5.0", "8.4.6-oracle", "latest"}
	for _, c := range []struct {
		cur  string
		keep int
		want string
	}{
		{"16.4", 1, "16.6"},
		{"16.6", 1, ""},
		{"16.6-alpine", 1, "16.8-alpine"},
		{"16", 1, ""},        // floating
		{"16-alpine", 1, ""}, // floating
		{"8.4.3", 2, "8.4.12"},
		{"8.4.3", 1, "8.5.0"},
		{"8.4", 2, ""}, // floating
		{"latest", 1, ""},
	} {
		if got := NewestInSeries(c.cur, tags, c.keep); got != c.want {
			t.Errorf("NewestInSeries(%q, %d) = %q, want %q", c.cur, c.keep, got, c.want)
		}
	}
}
