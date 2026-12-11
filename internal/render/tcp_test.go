package render

import (
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestTCPService(t *testing.T) {
	a := edgeApp(app.Service{TCPPort: 10022, AllowIPs: []string{"10.0.0.0/8"}})
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	s := AppJob(a).TaskGroups[0].Services[0]
	if !slices.Contains(s.Tags, "flotila.tcp=10022") || slices.ContainsFunc(s.Tags, func(t string) bool { return strings.HasPrefix(t, DomainTag) }) {
		t.Fatalf("tags %v", s.Tags)
	}
	if c := s.Checks[0]; c.Type != "tcp" || c.Path != "" || c.Header != nil {
		t.Fatalf("check %+v", c)
	}
	if s.Meta["flotila_allow"] != "10.0.0.0/8" {
		t.Fatalf("meta %v", s.Meta)
	}
}

func TestTCPServiceInvalid(t *testing.T) {
	for name, sv := range map[string]app.Service{
		"below range":    {TCPPort: 9999},
		"above range":    {TCPPort: 11000},
		"with domain":    {TCPPort: 10022, Domains: []string{"git.example.com"}},
		"with redirect":  {TCPPort: 10022, RedirectFrom: []string{"a.example.com"}},
		"with auth":      {TCPPort: 10022, BasicAuth: []app.BasicAuth{{User: "u", PasswordHash: "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ01234"}}},
		"rps autoscaled": {TCPPort: 10022, Autoscale: &app.Autoscale{Min: 1, Max: 2, RPS: 10}},
	} {
		if err := edgeApp(sv).Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	a := edgeApp(app.Service{TCPPort: 10022})
	w := a.Services[0]
	w.Name = "other"
	a.Services = append(a.Services, w)
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "tcp_port 10022 twice") {
		t.Fatalf("duplicate port: %v", err)
	}
	// A worker (no port) cannot publish one.
	b := edgeApp(app.Service{TCPPort: 10022})
	b.Services[0].Port = 0
	if err := b.Validate(); err == nil {
		t.Fatal("worker with tcp_port: no error")
	}
}
