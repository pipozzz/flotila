// Package hcloudtest is a fake of the read-only parts of the Hetzner Cloud
// API (locations, server types, images, networks, firewalls, SSH keys) for
// tests. Network 1 (eu-central), firewall 10 and SSH key "ops" exist.
package hcloudtest

import (
	"encoding/json"
	"net/http"
	"strings"
)

func price(gross string, locs ...string) []any {
	var out []any
	for _, l := range locs {
		out = append(out, map[string]any{"location": l, "price_monthly": map[string]string{"net": gross, "gross": gross}})
	}
	return out
}

var eu = []string{"fsn1", "nbg1", "hel1"}

var catalog = map[string][]any{
	"locations": {
		map[string]any{"id": 1, "name": "fsn1", "city": "Falkenstein", "country": "DE", "network_zone": "eu-central"},
		map[string]any{"id": 2, "name": "nbg1", "city": "Nuremberg", "country": "DE", "network_zone": "eu-central"},
		map[string]any{"id": 3, "name": "hel1", "city": "Helsinki", "country": "FI", "network_zone": "eu-central"},
		map[string]any{"id": 4, "name": "ash", "city": "Ashburn, VA", "country": "US", "network_zone": "us-east"},
	},
	"server_types": {
		map[string]any{"id": 1, "name": "cpx22", "description": "CPX 22", "cores": 2, "memory": 4.0, "disk": 80, "cpu_type": "shared", "architecture": "x86", "prices": price("8.4900", append(eu, "ash")...)},
		map[string]any{"id": 2, "name": "cpx32", "description": "CPX 32", "cores": 4, "memory": 8.0, "disk": 160, "cpu_type": "shared", "architecture": "x86", "prices": price("15.4900", append(eu, "ash")...)},
		map[string]any{"id": 3, "name": "cpx42", "description": "CPX 42", "cores": 8, "memory": 16.0, "disk": 320, "cpu_type": "shared", "architecture": "x86", "prices": price("28.4900", eu...)},
		map[string]any{"id": 4, "name": "cax21", "description": "CAX 21", "cores": 4, "memory": 8.0, "disk": 80, "cpu_type": "shared", "architecture": "arm", "prices": price("7.7900", "fsn1", "nbg1", "hel1")},
		map[string]any{"id": 5, "name": "cx22", "description": "CX 22", "cores": 2, "memory": 4.0, "disk": 40, "cpu_type": "shared", "architecture": "x86", "deprecation": map[string]any{"announced": "2025-10-01T00:00:00Z"}, "prices": price("4.5900", eu...)},
	},
	"images": {
		map[string]any{"id": 101, "name": "ubuntu-24.04", "description": "Ubuntu 24.04", "architecture": "x86", "type": "system"},
		map[string]any{"id": 102, "name": "ubuntu-24.04", "description": "Ubuntu 24.04", "architecture": "arm", "type": "system"},
		map[string]any{"id": 103, "name": "debian-12", "description": "Debian 12", "architecture": "x86", "type": "system"},
		map[string]any{"id": 104, "name": "debian-12", "description": "Debian 12", "architecture": "arm", "type": "system"},
	},
	"networks": {
		map[string]any{"id": 1, "name": "cluster", "ip_range": "10.0.0.0/16", "subnets": []any{map[string]any{"network_zone": "eu-central", "ip_range": "10.0.0.0/24"}}},
	},
	"firewalls": {map[string]any{"id": 10, "name": "flotila"}},
	"ssh_keys":  {map[string]any{"id": 20, "name": "ops"}},
}

// Serve answers GET <prefix>/<list> (path without the API prefix, e.g.
// "/locations"); false if path is not one of the lists.
func Serve(w http.ResponseWriter, r *http.Request, path string) bool {
	key := strings.Trim(path, "/")
	items, ok := catalog[key]
	if r.Method != "GET" || !ok {
		return false
	}
	if r.Header.Get("Authorization") == "Bearer bad" {
		w.WriteHeader(401)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "unauthorized", "message": "unable to authenticate"}})
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{key: items, "meta": map[string]any{"pagination": map[string]any{"next_page": nil}}})
	return true
}
