package server

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestEdgeTickets(t *testing.T) {
	s := &Server{key: []byte("0123456789abcdef0123456789abcdef")}
	now := time.Now()
	v, err := s.signTicket(edgeTicket{Kind: "code", User: "ann", Domain: "a.example.com", Exp: now.Add(time.Minute).Unix(), Gen: 2})
	if err != nil {
		t.Fatal(err)
	}
	if tk, err := s.readTicket(v, "code", "a.example.com", now); err != nil || tk.User != "ann" || tk.Gen != 2 {
		t.Fatalf("read: %v %v", tk, err)
	}
	for _, c := range []struct{ kind, domain string }{{"cookie", "a.example.com"}, {"code", "b.example.com"}} {
		if _, err := s.readTicket(v, c.kind, c.domain, now); err == nil {
			t.Fatalf("accepted as %s for %s", c.kind, c.domain)
		}
	}
	if _, err := s.readTicket(v, "code", "a.example.com", now.Add(2*time.Minute)); err == nil {
		t.Fatal("expired ticket accepted")
	}
	if _, err := s.readTicket(v[:len(v)-2]+"xx", "code", "a.example.com", now); err == nil {
		t.Fatal("forged signature accepted")
	}
}

func TestSafeReturnPath(t *testing.T) {
	for p, want := range map[string]bool{"/": true, "/a?b=c": true, "": false, "//evil.example": false,
		"/\\evil.example": false, "https://evil.example": false, "/a\r\nSet-Cookie: x": false} {
		if safeReturnPath(p) != want {
			t.Errorf("%q: want %v", p, want)
		}
	}
}

func TestAdminBase(t *testing.T) {
	t.Setenv("FLOTILA_PUBLIC_URL", "")
	r := httptest.NewRequest("GET", "/_flotila/auth/check", nil)
	if adminBase(r) != "" {
		t.Fatal("no address known")
	}
	r.Header.Set("X-Flotila-Admin", "admin.example.com")
	if b := adminBase(r); b != "https://admin.example.com" {
		t.Fatal(b)
	}
	r.Header.Set("X-Flotila-Admin", "evil.example/x")
	if adminBase(r) != "" {
		t.Fatal("a path in the domain accepted")
	}
	t.Setenv("FLOTILA_PUBLIC_URL", "https://flotila.example.com/")
	if b := adminBase(r); b != "https://flotila.example.com" {
		t.Fatal(b)
	}
}
