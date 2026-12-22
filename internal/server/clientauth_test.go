package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func clientCAPEM(t *testing.T, cn string, notAfter time.Time) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: notAfter, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func mtlsApp(t *testing.T, name string, svcs ...app.Service) *app.App {
	t.Helper()
	for i := range svcs {
		svcs[i].Port, svcs[i].Count, svcs[i].CPU, svcs[i].MemoryMB = 8080, 1, 100, 64
	}
	a := &app.App{ID: app.MakeID("shop", "prod", name), Name: name, Project: "shop", Environment: "prod", Image: "acme/web:1", Services: svcs}
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	return a
}

// client_auth is per domain: apps sharing one agree, checked for what a
// save adds or changes.
func TestClientAuthConflict(t *testing.T) {
	now := time.Now()
	caA := clientCAPEM(t, "A", now.Add(time.Hour*24*365))
	caB := clientCAPEM(t, "B", now.Add(time.Hour*24*365))
	front := mtlsApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, ClientAuth: &app.ClientAuth{CA: caA}})
	same := mtlsApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api", ClientAuth: &app.ClientAuth{CA: caA}})
	if err := clientAuthConflict(same, nil, []*app.App{front}); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]*app.App{
		"none":  mtlsApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api"}),
		"other": mtlsApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api", ClientAuth: &app.ClientAuth{CA: caB}}),
		"mode":  mtlsApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api", ClientAuth: &app.ClientAuth{Mode: "verify_if_given", CA: caA}}),
	} {
		err := clientAuthConflict(a, nil, []*app.App{front})
		if err == nil || !strings.Contains(err.Error(), "shared with app shop--prod--front (service web), which has client_auth require") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The other way round: turning it on next to an app without it.
	plain := mtlsApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api"})
	if err := clientAuthConflict(front, nil, []*app.App{plain}); err == nil || !strings.Contains(err.Error(), "which has no client_auth") {
		t.Fatal(err)
	}
	// A save that keeps a domain's settings is not refused for a
	// disagreement it did not make; other domains do not matter.
	if err := clientAuthConflict(front, front, []*app.App{plain}); err != nil {
		t.Fatal(err)
	}
	elsewhere := mtlsApp(t, "x", app.Service{Name: "web", Domains: []string{"x.example.com"}})
	if err := clientAuthConflict(front, nil, []*app.App{elsewhere}); err != nil {
		t.Fatal(err)
	}
}

// Expired CAs: refused when added or changed, kept when unchanged.
func TestCheckClientAuth(t *testing.T) {
	now := time.Now()
	expired := clientCAPEM(t, "Old", now.Add(-time.Hour))
	a := mtlsApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, ClientAuth: &app.ClientAuth{CA: expired}})
	if err := checkClientAuth(a, nil, now); err == nil || !strings.Contains(err.Error(), "service web: client_auth: ca: certificate 1 (Old) expired") {
		t.Fatal(err)
	}
	if err := checkClientAuth(a, a, now); err != nil {
		t.Fatal(err)
	}
	// Facts and the cert_expiring alert of the CAs.
	soon := mtlsApp(t, "soon", app.Service{Name: "web", Domains: []string{"s.example.com"}, ClientAuth: &app.ClientAuth{CA: clientCAPEM(t, "Soon", now.Add(5*24*time.Hour))}})
	later := mtlsApp(t, "later", app.Service{Name: "web", Domains: []string{"l.example.com"}, ClientAuth: &app.ClientAuth{CA: clientCAPEM(t, "Later", now.Add(90*24*time.Hour))}})
	obs := clientCAObservations([]*app.App{a, soon, later}, now)
	if len(obs) != 2 || obs[0].kind != "cert_expiring" || !strings.HasPrefix(obs[0].target, "client-ca/shop--prod--front/web/") ||
		!strings.Contains(obs[0].detail(0), "expired") || !strings.Contains(obs[1].detail(0), "in 4 days") || obs[1].project != "shop" {
		t.Fatalf("%+v", obs)
	}
	if v := clientCAViews(later, now); len(v["web"]) != 1 || v["web"][0].Subject != "CN=Later" {
		t.Fatalf("%+v", v)
	}
	if sets := clientCASets(later); len(sets) != 1 || sets[later.Services[0].ClientAuth.Hash()] == "" {
		t.Fatalf("%v", sets)
	}
}

func TestClientAuthChanged(t *testing.T) {
	ca := clientCAPEM(t, "A", time.Now().Add(time.Hour*24*365))
	on := mtlsApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, ClientAuth: &app.ClientAuth{CA: ca}})
	opt := mtlsApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, ClientAuth: &app.ClientAuth{Mode: "verify_if_given", CA: ca}})
	off := mtlsApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}})
	for _, c := range []struct {
		a, old *app.App
		want   bool
	}{{on, nil, true}, {on, off, true}, {opt, on, true}, {on, on, false}, {off, on, false}, {off, nil, false}} {
		if got := clientAuthChanged(c.a, c.old); got != c.want {
			t.Errorf("%v -> %v: %v", c.old != nil, c.a.Services[0].ClientAuth != nil, got)
		}
	}
}
