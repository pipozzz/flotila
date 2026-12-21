package server

import (
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// The edge job renders as many certificate files as the control plane
// hands out slots.
func TestEdgeCertSlots(t *testing.T) {
	src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`dynamic "template" \{\s+for_each = range\((\d+)\)\s+content \{\s+destination = "secrets/certs/\$\{template.value\}.pem"`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no certificate templates in the edge job")
	}
	if n, _ := strconv.Atoi(string(m[1])); n != store.EdgeCertSlots {
		t.Fatalf("edge job: %d slots, store.EdgeCertSlots %d", n, store.EdgeCertSlots)
	}
	if !regexp.MustCompile(`\{\{ \.cert_\$\{template.value\}\.Value \}\}`).Match(src) {
		t.Fatal("the certificate templates do not read cert_<slot>")
	}
}

func TestEdgeCertSitesItem(t *testing.T) {
	t0 := time.Now().Add(1000 * time.Hour)
	got := store.EdgeCertSites([]*app.Certificate{
		{ID: "a", Slot: 2, Domains: []string{"b.example.com", "*.example.com"}, NotAfter: t0},
		{ID: "b", Slot: 0, Domains: []string{"b.example.com"}, NotAfter: t0.Add(time.Hour)},
	})
	if got != "*.example.com=2 b.example.com=0" {
		t.Fatalf("sites: %q", got)
	}
}

func TestJudgeUploaded(t *testing.T) {
	now := time.Now()
	c := &app.Certificate{ID: "c1", Fingerprint: "aa", NotAfter: now.Add(100 * 24 * time.Hour)}
	for _, tc := range []struct {
		probe certView
		cert  app.Certificate
		want  string
	}{
		{certView{Status: "untrusted", Fingerprint: "aa"}, *c, "ok"}, // a company CA
		{certView{Status: "ok", Fingerprint: "bb"}, *c, "pending"},   // ACME's still
		{certView{Status: "missing"}, *c, "missing"},
		{certView{Status: "untrusted", Fingerprint: "aa"}, app.Certificate{ID: "c1", Fingerprint: "aa", NotAfter: now.Add(3 * 24 * time.Hour)}, "expiring"},
		{certView{Status: "expired", Fingerprint: "aa"}, app.Certificate{ID: "c1", Fingerprint: "aa", NotAfter: now.Add(-time.Hour)}, "expired"},
	} {
		v := tc.probe
		judgeUploaded(&v, &tc.cert, now)
		if v.Status != tc.want || v.Source != "uploaded" || v.CertID != "c1" {
			t.Errorf("%+v → %+v, want %s", tc.probe, v, tc.want)
		}
	}
}
