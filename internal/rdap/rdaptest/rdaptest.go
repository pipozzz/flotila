// Package rdaptest is a fake RDAP server for tests: its own bootstrap file
// (every TLD given to New points at it) and domain objects set by Set.
package rdaptest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Domain is what the fake answers for a name.
type Domain struct {
	Registrar   string
	Expires     time.Time
	Status      []string // RDAP form: "client hold", "active", ...
	Nameservers []string
}

// Server is the fake (plain http: clients need AllowHTTP).
type Server struct {
	*httptest.Server
	mu      sync.Mutex
	domains map[string]Domain
	// Lookups counts domain queries by name.
	Lookups map[string]int
}

// New starts a fake answering for the TLDs given.
func New(tlds ...string) *Server {
	f := &Server{domains: map[string]Domain{}, Lookups: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dns.json" {
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "1.0",
				"services": [][][]string{{tlds, {f.URL + "/rdap/"}}}})
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, "/rdap/domain/")
		if !ok {
			http.NotFound(w, r)
			return
		}
		name = strings.ToLower(name)
		f.mu.Lock()
		f.Lookups[name]++
		d, found := f.domains[name]
		f.mu.Unlock()
		if !found {
			http.Error(w, `{"errorCode":404}`, http.StatusNotFound)
			return
		}
		var ns []map[string]string
		for _, n := range d.Nameservers {
			ns = append(ns, map[string]string{"objectClassName": "nameserver", "ldhName": strings.ToUpper(n)})
		}
		w.Header().Set("Content-Type", "application/rdap+json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"objectClassName": "domain", "ldhName": strings.ToUpper(name), "status": d.Status,
			"events": []map[string]string{{"eventAction": "registration", "eventDate": "2015-01-02T03:04:05Z"},
				{"eventAction": "expiration", "eventDate": d.Expires.UTC().Format(time.RFC3339)}},
			"entities": []map[string]any{{"objectClassName": "entity", "roles": []string{"registrar"},
				"vcardArray": []any{"vcard", []any{[]any{"version", map[string]any{}, "text", "4.0"}, []any{"fn", map[string]any{}, "text", d.Registrar}}}}},
			"nameservers": ns,
		})
	}))
	return f
}

// Set makes the fake answer for name.
func (f *Server) Set(name string, d Domain) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.domains[strings.ToLower(name)] = d
}

// Count is how often name was looked up.
func (f *Server) Count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Lookups[strings.ToLower(name)]
}

// BootstrapURL is the fake's bootstrap file.
func (f *Server) BootstrapURL() string { return f.URL + "/dns.json" }
