package hcloudtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"
)

// Edge is a stateful fake of the servers, load balancer and floating IP
// parts of the Hetzner Cloud API the edge entry uses.
type Edge struct {
	mu      sync.Mutex
	servers map[int64]string // ID -> public IPv4
	names   map[int64]string
	lbs     map[int64]*LB
	fips    map[int64]*FIP
	next    int64

	// PrivateIP, if set, is the private address of the load balancers it
	// creates in a network (default 10.0.0.2xx).
	PrivateIP string
}

// LB is a fake load balancer.
type LB struct {
	ID        int64
	Name      string
	PublicIP  string
	PrivateIP string
	Targets   []Target
	Services  []Service
}

// Target is a server target.
type Target struct {
	Server  int64
	Private bool
}

// Service is a forwarded port.
type Service struct {
	Protocol      string `json:"protocol"`
	ListenPort    int    `json:"listen_port"`
	DestPort      int    `json:"destination_port"`
	ProxyProtocol bool   `json:"proxyprotocol"`
}

// FIP is a fake floating IP.
type FIP struct {
	ID     int64
	IP     string
	Server int64 // 0: unassigned
}

func NewEdge() *Edge {
	return &Edge{servers: map[int64]string{}, names: map[int64]string{}, lbs: map[int64]*LB{}, fips: map[int64]*FIP{}, next: 1000}
}

// AddServer adds a server with a public IPv4.
func (e *Edge) AddServer(id int64, name, ip string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.servers[id], e.names[id] = ip, name
}

// AddLoadBalancer adds an existing load balancer.
func (e *Edge) AddLoadBalancer(id int64, name, publicIP, privateIP string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lbs[id] = &LB{ID: id, Name: name, PublicIP: publicIP, PrivateIP: privateIP}
}

// AddFloatingIP adds an unassigned floating IPv4.
func (e *Edge) AddFloatingIP(id int64, ip string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.fips[id] = &FIP{ID: id, IP: ip}
}

// LoadBalancer is a copy of a load balancer's state (nil if none).
func (e *Edge) LoadBalancer(id int64) *LB {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.lbs[id]
	if !ok {
		return nil
	}
	c := *l
	c.Targets, c.Services = slices.Clone(l.Targets), slices.Clone(l.Services)
	return &c
}

// LoadBalancers lists the IDs of all load balancers.
func (e *Edge) LoadBalancers() []int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []int64
	for id := range e.lbs {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// State is every load balancer and floating IP (for test scripts).
func (e *Edge) State() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	lbs, fips := []any{}, []any{}
	for _, l := range e.lbs {
		lbs = append(lbs, l.json())
	}
	for _, f := range e.fips {
		fips = append(fips, map[string]any{"id": f.ID, "ip": f.IP, "server": f.Server})
	}
	return map[string]any{"load_balancers": lbs, "floating_ips": fips}
}

// FloatingIPServer is the server a floating IP points at (0: none).
func (e *Edge) FloatingIPServer(id int64) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if f, ok := e.fips[id]; ok {
		return f.Server
	}
	return 0
}

func (l *LB) json() map[string]any {
	targets := []any{}
	for _, t := range l.Targets {
		var hs []any
		for _, s := range l.Services {
			hs = append(hs, map[string]any{"listen_port": s.ListenPort, "status": "healthy"})
		}
		targets = append(targets, map[string]any{"type": "server", "server": map[string]any{"id": t.Server}, "use_private_ip": t.Private, "health_status": hs})
	}
	out := map[string]any{"id": l.ID, "name": l.Name, "public_net": map[string]any{"ipv4": map[string]any{"ip": l.PublicIP}},
		"private_net": []any{}, "targets": targets, "services": l.Services}
	if l.PrivateIP != "" {
		out["private_net"] = []any{map[string]any{"network": 1, "ip": l.PrivateIP}}
	}
	if l.Services == nil {
		out["services"] = []any{}
	}
	return out
}

var (
	lbRe     = regexp.MustCompile(`^/load_balancers/(\d+)$`)
	lbActRe  = regexp.MustCompile(`^/load_balancers/(\d+)/actions/([a-z_]+)$`)
	fipRe    = regexp.MustCompile(`^/floating_ips/(\d+)$`)
	fipActRe = regexp.MustCompile(`^/floating_ips/(\d+)/actions/assign$`)
)

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	reply(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

var action = map[string]any{"action": map[string]any{"id": 1, "status": "success"}}

// Serve answers the request if path (without the API prefix) is one of
// the parts it fakes; false otherwise.
func (e *Edge) Serve(w http.ResponseWriter, r *http.Request, path string) bool {
	if r.Header.Get("Authorization") == "Bearer bad" {
		apiErr(w, 401, "unauthorized", "unable to authenticate")
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var body map[string]any
	if r.Method == "POST" {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			apiErr(w, 400, "invalid_input", err.Error())
			return true
		}
	}
	num := func(k string) int64 {
		switch v := body[k].(type) {
		case float64:
			return int64(v)
		case map[string]any:
			if f, ok := v["id"].(float64); ok {
				return int64(f)
			}
		}
		return 0
	}
	id := func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }
	switch {
	case r.Method == "GET" && path == "/servers":
		var out []any
		for sid, ip := range e.servers {
			out = append(out, map[string]any{"id": sid, "name": e.names[sid], "public_net": map[string]any{"ipv4": map[string]any{"ip": ip}}})
		}
		reply(w, 200, map[string]any{"servers": out, "meta": map[string]any{"pagination": map[string]any{"next_page": nil}}})
	case r.Method == "POST" && path == "/load_balancers":
		e.next++
		l := &LB{ID: e.next, Name: fmt.Sprint(body["name"]), PublicIP: fmt.Sprintf("198.51.100.%d", e.next%250)}
		if num("network") != 0 {
			l.PrivateIP = fmt.Sprintf("10.0.0.%d", 200+e.next%50)
			if e.PrivateIP != "" {
				l.PrivateIP = e.PrivateIP
			}
		}
		e.lbs[l.ID] = l
		reply(w, 201, map[string]any{"load_balancer": l.json(), "action": action["action"]})
	case lbRe.MatchString(path) && r.Method == "GET":
		l, ok := e.lbs[id(lbRe.FindStringSubmatch(path)[1])]
		if !ok {
			apiErr(w, 404, "not_found", "load balancer not found")
			return true
		}
		reply(w, 200, map[string]any{"load_balancer": l.json()})
	case lbActRe.MatchString(path) && r.Method == "POST":
		m := lbActRe.FindStringSubmatch(path)
		l, ok := e.lbs[id(m[1])]
		if !ok {
			apiErr(w, 404, "not_found", "load balancer not found")
			return true
		}
		switch m[2] {
		case "add_target":
			sid := num("server")
			if _, ok := e.servers[sid]; !ok {
				apiErr(w, 422, "invalid_input", "server not found")
				return true
			}
			if slices.ContainsFunc(l.Targets, func(t Target) bool { return t.Server == sid }) {
				apiErr(w, 422, "target_already_defined", "target already defined")
				return true
			}
			priv, _ := body["use_private_ip"].(bool)
			l.Targets = append(l.Targets, Target{Server: sid, Private: priv})
		case "remove_target":
			sid := num("server")
			l.Targets = slices.DeleteFunc(l.Targets, func(t Target) bool { return t.Server == sid })
		case "add_service", "update_service":
			b, _ := json.Marshal(body)
			var s Service
			json.Unmarshal(b, &s)
			i := slices.IndexFunc(l.Services, func(x Service) bool { return x.ListenPort == s.ListenPort })
			switch {
			case m[2] == "add_service" && i >= 0:
				apiErr(w, 422, "source_port_already_used", "listen port already used")
				return true
			case m[2] == "add_service":
				l.Services = append(l.Services, s)
			case i < 0:
				apiErr(w, 404, "not_found", "service not found")
				return true
			default:
				l.Services[i] = s
			}
		default:
			return false
		}
		reply(w, 201, action)
	case fipRe.MatchString(path) && r.Method == "GET":
		f, ok := e.fips[id(fipRe.FindStringSubmatch(path)[1])]
		if !ok {
			apiErr(w, 404, "not_found", "floating IP not found")
			return true
		}
		var srv any
		if f.Server != 0 {
			srv = f.Server
		}
		reply(w, 200, map[string]any{"floating_ip": map[string]any{"id": f.ID, "ip": f.IP, "type": "ipv4", "server": srv, "home_location": map[string]any{"name": "fsn1"}}})
	case fipActRe.MatchString(path) && r.Method == "POST":
		f, ok := e.fips[id(fipActRe.FindStringSubmatch(path)[1])]
		if !ok {
			apiErr(w, 404, "not_found", "floating IP not found")
			return true
		}
		sid := num("server")
		if _, ok := e.servers[sid]; !ok {
			apiErr(w, 422, "invalid_input", "server not found")
			return true
		}
		f.Server = sid
		reply(w, 201, action)
	default:
		return false
	}
	return true
}
