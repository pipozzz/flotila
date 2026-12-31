package autoscale

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// PrivateIP is the server's address in the private network, "" while the
// provider has not attached it yet.
func (h *Hetzner) PrivateIP(ctx context.Context, id, network string) (string, error) {
	var r struct {
		Server struct {
			PrivateNet []struct {
				Network json.Number `json:"network"`
				IP      string      `json:"ip"`
			} `json:"private_net"`
		} `json:"server"`
	}
	if err := h.do(ctx, "GET", "/servers/"+url.PathEscape(id), nil, &r); err != nil {
		return "", err
	}
	for _, n := range r.Server.PrivateNet {
		if n.Network.String() == network {
			return n.IP, nil
		}
	}
	return "", nil
}

// Places counts, per location, the project's servers that have one of the
// private addresses.
func (h *Hetzner) Places(ctx context.Context, addresses []string) (map[string]int, error) {
	items, err := h.all(ctx, "/servers", nil, "servers")
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, a := range addresses {
		want[a] = true
	}
	out := map[string]int{}
	for _, it := range items {
		var s struct {
			PrivateNet []struct {
				IP string `json:"ip"`
			} `json:"private_net"`
			Location   struct{ Name string } `json:"location"`
			Datacenter struct {
				Location struct{ Name string } `json:"location"`
			} `json:"datacenter"`
		}
		if json.Unmarshal(it, &s) != nil {
			continue
		}
		l := s.Location.Name
		if l == "" {
			l = s.Datacenter.Location.Name
		}
		for _, n := range s.PrivateNet {
			if want[n.IP] && l != "" {
				out[l]++
			}
		}
	}
	return out, nil
}

// SpreadGroup finds or makes the placement group of the name, whose servers
// Hetzner keeps on different physical machines.
func (h *Hetzner) SpreadGroup(ctx context.Context, name string) (int64, error) {
	type group struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	}
	items, err := h.all(ctx, "/placement_groups", url.Values{"name": {name}}, "placement_groups")
	if err != nil {
		return 0, err
	}
	for _, it := range items {
		var g group
		if json.Unmarshal(it, &g) == nil && g.Name == name && g.Type == "spread" {
			return g.ID, nil
		}
	}
	var r struct {
		Group group `json:"placement_group"`
	}
	err = h.do(ctx, "POST", "/placement_groups", map[string]any{"name": name, "type": "spread", "labels": map[string]string{GroupLabel: name}}, &r)
	return r.Group.ID, err
}

// PrivateIP is the droplet's address in its VPC, "" while it has none yet.
func (c *DigitalOcean) PrivateIP(ctx context.Context, id string) (string, error) {
	if !doIDRe.MatchString(id) {
		return "", fmt.Errorf("droplet ID %q", id)
	}
	var r struct {
		Droplet struct {
			Networks struct {
				V4 []struct {
					IP   string `json:"ip_address"`
					Type string `json:"type"`
				} `json:"v4"`
			} `json:"networks"`
		} `json:"droplet"`
	}
	if err := c.do(ctx, "GET", "/droplets/"+id, nil, &r); err != nil {
		return "", err
	}
	for _, n := range r.Droplet.Networks.V4 {
		if n.Type == "private" {
			return n.IP, nil
		}
	}
	return "", nil
}
