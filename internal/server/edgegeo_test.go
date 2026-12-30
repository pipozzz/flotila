package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

func TestVerifyGeoDB(t *testing.T) {
	db := append(bytes.Repeat([]byte{1}, 300<<10), append(mmdbMarker, "\xe0metadata"...)...)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(db)
	zw.Close()
	files := map[string][]byte{"/country.mmdb": db, "/country.mmdb.gz": gz.Bytes(), "/x.csv": []byte("1.0.0.0,1.0.0.255,AU\n")}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	ctx := context.Background()
	for _, tc := range []struct {
		path, sum, err string
	}{
		{"/country.mmdb", sum(db), ""},
		{"/country.mmdb.gz", sum(gz.Bytes()), ""}, // the file at the URL, as Nomad checks it
		{"/country.mmdb.gz", sum(db), "SHA-256 is"},
		{"/x.csv", sum(files["/x.csv"]), "not a MaxMind DB"},
		{"/missing.mmdb", sum(db), "404"},
	} {
		err := verifyGeoDB(ctx, srv.URL+tc.path, tc.sum)
		if (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: %v, want %q", tc.path, err, tc.err)
		}
	}
}

func TestCheckGeoURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://download.example.com/dbip-country-lite-2026-12.mmdb.gz": true,
		"https://example.com/GeoLite2-Country.tar.gz":                    false,
		"ftp://example.com/x.mmdb":                                       false,
		"https://user:pw@example.com/x.mmdb":                             false,
		"https://example.com/x.mmdb?archive=zip":                         false,
		"https://example.com/x.mmdb.GZ":                                  false,
	} {
		if err := checkGeoURL(raw); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestJobGeo(t *testing.T) {
	dest, src := "local/geo/country.mmdb", "https://example.com/c.mmdb"
	job := &api.Job{TaskGroups: []*api.TaskGroup{{Tasks: []*api.Task{{Name: "caddy", Meta: map[string]string{"flotila_geo": "1"},
		Artifacts: []*api.TaskArtifact{{GetterSource: &src, RelativeDest: &dest, GetterOptions: map[string]string{"checksum": "sha256:ab"}}}}}}}}
	if g := jobGeo(job); !g.On || g.URL != src || g.SHA256 != "ab" {
		t.Errorf("%+v", g)
	}
	job.TaskGroups[0].Tasks[0].Meta = nil // an edge job without the database
	if g := jobGeo(job); g.On || g.URL != "" {
		t.Errorf("%+v", g)
	}
	if !geoImageOK([]string{"ghcr.io/pipozzz/flotila-caddy:2.11-7"}) || geoImageOK([]string{"ghcr.io/pipozzz/flotila-caddy:2.11-6"}) ||
		!geoImageOK([]string{"registry.local/my-caddy:2.10-1"}) {
		t.Error("geoImageOK")
	}
}

func TestDBIPMonth(t *testing.T) {
	for url, want := range map[string]string{
		"https://download.db-ip.com/free/dbip-country-lite-2026-12.mmdb.gz": "2026-12",
		"https://download.db-ip.com/free/dbip-country-lite-2026-13.mmdb.gz": "",
		"https://download.db-ip.com/free/dbip-city-lite-2026-12.mmdb.gz":    "",
		"https://files.example.com/dbip-country-lite-2026-12.mmdb.gz":       "",
		"": "",
	} {
		if got := dbipMonth(url); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
}

func TestLatestDBIP(t *testing.T) {
	db := append(bytes.Repeat([]byte{1}, 1000), append(mmdbMarker, "\xe0metadata"...)...)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(db)
	zw.Close()
	month, code := "2026-12", 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code != 0 {
			w.WriteHeader(code)
			return
		}
		if r.URL.Path != "/dbip-country-lite-"+month+".mmdb.gz" {
			http.NotFound(w, r)
			return
		}
		w.Write(gz.Bytes())
	}))
	defer srv.Close()
	defer func(b string) { dbipBase = b }(dbipBase)
	dbipBase = srv.URL + "/"
	at := func(s string) time.Time { d, _ := time.Parse(time.RFC3339, s); return d }
	sum := sha256.Sum256(gz.Bytes())
	for _, now := range []string{"2026-12-30T10:00:00Z", "2027-01-01T03:00:00Z"} { // the new file is not out yet
		url, got, err := latestDBIP(context.Background(), at(now))
		if err != nil || dbipMonth(url) != "2026-12" || got != hex.EncodeToString(sum[:]) {
			t.Errorf("%s: %s %s %v", now, url, got, err)
		}
	}
	if _, _, err := latestDBIP(context.Background(), at("2027-02-01T03:00:00Z")); err == nil {
		t.Error("two months later: want an error")
	}
	code = 503 // an outage is not "not out yet"
	if _, _, err := latestDBIP(context.Background(), at("2026-12-30T10:00:00Z")); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("outage: %v", err)
	}
}

func TestGeoDBDue(t *testing.T) {
	at := func(s string) time.Time { d, _ := time.Parse(time.RFC3339, s); return d }
	for _, c := range []struct {
		month, now string
		due        bool
	}{
		{"2026-12", "2026-12-30T03:00:00Z", false},
		{"2026-12", "2027-01-02T03:00:00Z", true},
		{"2026-12", "2027-01-02T12:00:00Z", false}, // still downloadable: at night
		{"2026-11", "2027-01-02T12:00:00Z", true},
		{"", "2027-01-02T12:00:00Z", true}, // the edge lost it
	} {
		if got := geoDBDue(edgeGeo{Month: c.month, On: c.month != ""}, at(c.now)); got != c.due {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestGeoHealth(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	status := func(g edgeGeo, users ...string) string {
		if c := geoHealth(g, users, now); len(c) == 1 {
			return c[0].Status
		}
		return ""
	}
	for _, c := range []struct{ got, want string }{
		{status(edgeGeo{}), ""},
		{status(edgeGeo{}, "a/web"), "fail"},
		{status(edgeGeo{On: true, Month: "2026-12"}, "a/web"), "ok"},
		{status(edgeGeo{On: true, Month: "2026-11"}, "a/web"), "warn"},
		{status(edgeGeo{On: true, URL: "https://x/c.mmdb"}, "a/web"), "ok"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}
