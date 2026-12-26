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
