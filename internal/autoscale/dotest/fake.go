// Package dotest is an in-memory fake of the parts of the DigitalOcean API
// that cluster autoscaling uses (account, regions, sizes, images, VPCs, SSH
// keys, tags, droplets), for unit, integration and bootstrap tests.
//
// The catalog: regions fra1, ams3 and nyc3 (sfo1 takes no new droplets);
// sizes s-2vcpu-4gb and s-4vcpu-8gb everywhere, c-4 only in fra1 and ams3,
// s-1vcpu-512mb-10gb unavailable; images ubuntu-24-04-x64 and
// debian-12-x64; VPC VPCFra1 ("cluster", fra1) and VPCNyc3; SSH key 101
// "ops"; tag "web-fw". Token "bad" is refused.
package dotest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	VPCFra1        = "5a4e1b2c-0000-4000-8000-000000000001"
	VPCNyc3        = "5a4e1b2c-0000-4000-8000-000000000003"
	FingerprintOps = "3b:16:bf:e4:8b:00:8b:b8:59:8c:a9:d3:f0:19:45:fa"
)

var all = []string{"fra1", "ams3", "nyc3"}

var catalog = map[string][]any{
	"regions": {
		map[string]any{"slug": "ams3", "name": "Amsterdam 3", "available": true},
		map[string]any{"slug": "fra1", "name": "Frankfurt 1", "available": true},
		map[string]any{"slug": "nyc3", "name": "New York 3", "available": true},
		map[string]any{"slug": "sfo1", "name": "San Francisco 1", "available": false},
	},
	"sizes": {
		map[string]any{"slug": "s-1vcpu-512mb-10gb", "description": "Basic", "vcpus": 1, "memory": 512, "disk": 10, "price_monthly": 4.0, "regions": all, "available": false},
		map[string]any{"slug": "s-2vcpu-4gb", "description": "Basic", "vcpus": 2, "memory": 4096, "disk": 80, "price_monthly": 24.0, "regions": all, "available": true},
		map[string]any{"slug": "s-4vcpu-8gb", "description": "Basic", "vcpus": 4, "memory": 8192, "disk": 160, "price_monthly": 48.0, "regions": all, "available": true},
		map[string]any{"slug": "c-4", "description": "CPU-Optimized", "vcpus": 4, "memory": 8192, "disk": 50, "price_monthly": 84.0, "regions": []string{"fra1", "ams3"}, "available": true},
	},
	"images": {
		map[string]any{"id": 1001, "slug": "ubuntu-24-04-x64", "name": "24.04 (LTS) x64", "distribution": "Ubuntu", "regions": all, "status": "available", "type": "base"},
		map[string]any{"id": 1002, "slug": "debian-12-x64", "name": "12 x64", "distribution": "Debian", "regions": all, "status": "available", "type": "base"},
	},
	"vpcs": {
		map[string]any{"id": VPCFra1, "name": "cluster", "region": "fra1", "ip_range": "10.114.0.0/20", "default": false},
		map[string]any{"id": VPCNyc3, "name": "default-nyc3", "region": "nyc3", "ip_range": "10.116.0.0/20", "default": true},
	},
	"ssh_keys": {map[string]any{"id": 101, "name": "ops", "fingerprint": FingerprintOps}},
	"tags":     {map[string]any{"name": "web-fw"}, map[string]any{"name": "flotila-autoscaling"}},
}

var lists = map[string]string{
	"/regions": "regions", "/sizes": "sizes", "/images": "images", "/vpcs": "vpcs", "/account/keys": "ssh_keys", "/tags": "tags",
}

// Droplet is a droplet of the fake.
type Droplet struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Status   string    `json:"status"`
	Created  time.Time `json:"created_at"`
	SizeSlug string    `json:"size_slug"`
	Tags     []string  `json:"tags"`
	VPC      string    `json:"vpc_uuid"`
	Region   struct {
		Slug string `json:"slug"`
	} `json:"region"`
	Image    any    `json:"-"`
	SSHKeys  []any  `json:"-"`
	UserData string `json:"-"`
}

// Fake is the fake API; it is an http.Handler for paths with or without
// the /v2 prefix.
type Fake struct {
	mu       sync.Mutex
	droplets map[int64]*Droplet
	next     int64
	// Unavailable sizes answer 422 on create, as when out of capacity.
	Unavailable map[string]bool
	// OnCreate and OnDelete run (without the lock) after a droplet is made
	// or deleted: the bootstrap test boots and removes containers.
	OnCreate func(d Droplet)
	OnDelete func(d Droplet)
	// NoAddress: droplets never get an address in the VPC.
	NoAddress bool
	// Deleted lists the IDs DELETE was called for.
	Deleted []int64
}

func New() *Fake {
	return &Fake{droplets: map[int64]*Droplet{}, next: 1, Unavailable: map[string]bool{}}
}

// Add puts a droplet into the fake (e.g. one flotila did not make).
func (f *Fake) Add(d Droplet) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	d.ID = f.next
	f.next++
	if d.Created.IsZero() {
		d.Created = time.Now().UTC()
	}
	f.droplets[d.ID] = &d
	return d.ID
}

// Droplets returns the droplets by ID.
func (f *Fake) Droplets() []Droplet {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []Droplet{}
	for _, d := range f.droplets {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SetStatus sets a droplet's status (new -> active).
func (f *Fake) SetStatus(id int64, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d := f.droplets[id]; d != nil {
		d.Status = status
	}
}

// Clear removes every droplet.
func (f *Fake) Clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	clear(f.droplets)
}

func apiErr(w http.ResponseWriter, code int, id, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"id": id, "message": msg})
}

func page(w http.ResponseWriter, key string, items []any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{key: items, "links": map[string]any{}, "meta": map[string]any{"total": len(items)}})
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer bad") || r.Header.Get("Authorization") == "Bearer " || r.Header.Get("Authorization") == "" {
		apiErr(w, 401, "unauthorized", "Unable to authenticate you")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v2")
	if key, ok := lists[path]; ok && r.Method == "GET" {
		page(w, key, catalog[key])
		return
	}
	switch {
	case path == "/account" && r.Method == "GET":
		json.NewEncoder(w).Encode(map[string]any{"account": map[string]any{"status": "active"}})
	case path == "/droplets" && r.Method == "GET":
		tag := r.URL.Query().Get("tag_name")
		var out []any
		for _, d := range f.Droplets() {
			if tag == "" || slices.Contains(d.Tags, tag) {
				out = append(out, d)
			}
		}
		page(w, "droplets", out)
	case path == "/droplets" && r.Method == "POST":
		f.create(w, r)
	case strings.HasPrefix(path, "/droplets/"):
		id, err := strconv.ParseInt(strings.TrimPrefix(path, "/droplets/"), 10, 64)
		f.mu.Lock()
		d := f.droplets[id]
		if err != nil || d == nil {
			f.mu.Unlock()
			apiErr(w, 404, "not_found", "The resource you were accessing could not be found.")
			return
		}
		cp := *d
		if r.Method == "DELETE" {
			delete(f.droplets, id)
			f.Deleted = append(f.Deleted, id)
		}
		f.mu.Unlock()
		switch r.Method {
		case "GET":
			v4 := []any{map[string]any{"ip_address": "203.0.113.9", "type": "public"}}
			if !f.NoAddress {
				v4 = append(v4, map[string]any{"ip_address": fmt.Sprintf("10.114.0.%d", 100+id), "type": "private"})
			}
			json.NewEncoder(w).Encode(map[string]any{"droplet": struct {
				Droplet
				Networks map[string]any `json:"networks"`
			}{cp, map[string]any{"v4": v4}}})
		case "DELETE":
			if f.OnDelete != nil {
				f.OnDelete(cp)
			}
			w.WriteHeader(204)
		default:
			apiErr(w, 405, "method_not_allowed", "method not allowed")
		}
	default:
		apiErr(w, 404, "not_found", "The resource you were accessing could not be found.")
	}
}

func (f *Fake) create(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name     string   `json:"name"`
		Region   string   `json:"region"`
		Size     string   `json:"size"`
		Image    any      `json:"image"`
		SSHKeys  []any    `json:"ssh_keys"`
		UserData string   `json:"user_data"`
		Tags     []string `json:"tags"`
		VPC      string   `json:"vpc_uuid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b); err != nil || b.Name == "" {
		apiErr(w, 422, "unprocessable_entity", "bad body")
		return
	}
	var size map[string]any
	for _, s := range catalog["sizes"] {
		if s.(map[string]any)["slug"] == b.Size {
			size = s.(map[string]any)
		}
	}
	if size == nil || f.Unavailable[b.Size] || size["available"] != true || !slices.Contains(size["regions"].([]string), b.Region) {
		apiErr(w, 422, "unprocessable_entity", fmt.Sprintf("Size %s is not available in this region.", b.Size))
		return
	}
	d := Droplet{Name: b.Name, Status: "new", SizeSlug: b.Size, Tags: b.Tags, VPC: b.VPC, Image: b.Image, SSHKeys: b.SSHKeys, UserData: b.UserData}
	d.Region.Slug = b.Region
	d.ID = f.Add(d)
	d.Created = time.Now().UTC()
	w.WriteHeader(202)
	json.NewEncoder(w).Encode(map[string]any{"droplet": d})
	if f.OnCreate != nil {
		f.OnCreate(d)
	}
}
