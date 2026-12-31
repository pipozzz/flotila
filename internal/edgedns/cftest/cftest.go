// Package cftest is a fake of the Cloudflare DNS API parts edgedns uses
// (zones by name, A records: list, create, change, delete), for tests.
package cftest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// Record is a stored DNS record.
type Record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
	Comment string `json:"comment,omitempty"`
	zone    string
}

// Server holds zones and records; Token is the only accepted API token.
type Server struct {
	Token string
	mu    sync.Mutex
	zones map[string]string // name -> ID
	recs  map[string]*Record
	next  int
	Calls int // write calls (create, delete)
}

// New makes a fake with the given zones.
func New(token string, zones ...string) *Server {
	s := &Server{Token: token, zones: map[string]string{}, recs: map[string]*Record{}}
	for i, z := range zones {
		s.zones[z] = fmt.Sprintf("zone%d", i+1)
	}
	return s
}

// Add puts a record in place (as if made by hand).
func (s *Server) Add(name, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(&Record{Type: "A", Name: name, Content: ip, TTL: 1}, s.zoneOf(name))
}

func (s *Server) add(r *Record, zone string) {
	s.next++
	r.ID = fmt.Sprintf("rec%d", s.next)
	r.zone = zone
	s.recs[r.ID] = r
}

func (s *Server) zoneOf(name string) string {
	best := ""
	for z := range s.zones {
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(best) {
			best = z
		}
	}
	return s.zones[best]
}

// Comments lists the comments of name's A records, sorted.
func (s *Server) Comments(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.recs {
		if r.Type == "A" && r.Name == name {
			out = append(out, r.Comment)
		}
	}
	sort.Strings(out)
	return out
}

// A lists the addresses of name's A records, sorted.
func (s *Server) A(name string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.recs {
		if r.Type == "A" && r.Name == name {
			out = append(out, r.Content)
		}
	}
	sort.Strings(out)
	return out
}

func reply(w http.ResponseWriter, status int, result any, errs ...string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	es := []map[string]any{}
	for _, e := range errs {
		es = append(es, map[string]any{"code": 1000, "message": e})
	}
	json.NewEncoder(w).Encode(map[string]any{"success": status < 300, "errors": es, "result": result})
}

// ServeHTTP answers under any prefix ending in /client/v4 or at the root.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if i := strings.Index(p, "/zones"); i >= 0 {
		p = p[i:]
	}
	if r.Header.Get("Authorization") != "Bearer "+s.Token {
		reply(w, 403, nil, "Authentication error")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	parts := strings.Split(strings.Trim(p, "/"), "/")
	switch {
	case len(parts) == 1 && parts[0] == "zones" && r.Method == "GET":
		out := []map[string]string{}
		name := r.URL.Query().Get("name")
		for z, id := range s.zones {
			if name == "" || name == z {
				out = append(out, map[string]string{"id": id, "name": z})
			}
		}
		reply(w, 200, out)
	case len(parts) == 3 && parts[2] == "dns_records" && r.Method == "GET":
		out := []*Record{}
		q := r.URL.Query()
		for _, rec := range s.recs {
			if rec.zone == parts[1] && (q.Get("type") == "" || q.Get("type") == rec.Type) && (q.Get("name") == "" || q.Get("name") == rec.Name) {
				out = append(out, rec)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		reply(w, 200, out)
	case len(parts) == 3 && parts[2] == "dns_records" && r.Method == "POST":
		var rec Record
		if err := json.NewDecoder(r.Body).Decode(&rec); err != nil || rec.Type == "" || rec.Name == "" || rec.Content == "" {
			reply(w, 400, nil, "bad record")
			return
		}
		if s.zoneOf(rec.Name) != parts[1] {
			reply(w, 400, nil, "record not in zone")
			return
		}
		s.Calls++
		s.add(&rec, parts[1])
		reply(w, 200, rec)
	case len(parts) == 4 && parts[2] == "dns_records" && r.Method == "PATCH":
		rec, ok := s.recs[parts[3]]
		if !ok || rec.zone != parts[1] {
			reply(w, 404, nil, "Record not found")
			return
		}
		if err := json.NewDecoder(r.Body).Decode(rec); err != nil {
			reply(w, 400, nil, "bad record")
			return
		}
		s.Calls++
		reply(w, 200, rec)
	case len(parts) == 4 && parts[2] == "dns_records" && r.Method == "DELETE":
		rec, ok := s.recs[parts[3]]
		if !ok || rec.zone != parts[1] {
			reply(w, 404, nil, "Record not found")
			return
		}
		s.Calls++
		delete(s.recs, parts[3])
		reply(w, 200, map[string]string{"id": parts[3]})
	default:
		reply(w, 404, nil, "not found: "+r.Method+" "+r.URL.Path)
	}
}
