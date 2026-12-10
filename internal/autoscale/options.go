package autoscale

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Options are what a Hetzner project offers for new servers: the form of
// an autoscaling group picks from them, and a group is checked against them.
type Options struct {
	Locations   []Location   `json:"locations"`
	ServerTypes []ServerType `json:"server_types"`
	Images      []Image      `json:"images"`
	Networks    []Network    `json:"networks"`
	Firewalls   []Named      `json:"firewalls"`
	SSHKeys     []Named      `json:"ssh_keys"`
}

type Location struct {
	Name        string `json:"name"`
	City        string `json:"city"`
	Country     string `json:"country"`
	NetworkZone string `json:"network_zone"`
}

type ServerType struct {
	Name         string  `json:"name"`
	Description  string  `json:"description"`
	Cores        int     `json:"cores"`
	Memory       float64 `json:"memory"` // GB
	Disk         int     `json:"disk"`   // GB
	CPUType      string  `json:"cpu_type"`
	Architecture string  `json:"architecture"`
	Deprecated   bool    `json:"deprecated,omitempty"`
	// Monthly gross price per location the type is sold in.
	Prices map[string]float64 `json:"monthly_prices"`
}

// Image is a system image; Hetzner has one per architecture under the
// same name.
type Image struct {
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Architectures []string `json:"architectures"`
}

type Network struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	IPRange string   `json:"ip_range"`
	Zones   []string `json:"network_zones"` // of its subnets
}

type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// all reads every page of a list endpoint; key is the list's field.
func (h *Hetzner) all(ctx context.Context, path string, q url.Values, key string) ([]json.RawMessage, error) {
	var out []json.RawMessage
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", "50")
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		var r map[string]json.RawMessage
		if err := h.do(ctx, "GET", path+"?"+q.Encode(), nil, &r); err != nil {
			return nil, err
		}
		var items []json.RawMessage
		if err := json.Unmarshal(r[key], &items); err != nil && len(r[key]) > 0 {
			return nil, err
		}
		out = append(out, items...)
		var meta struct {
			Pagination struct {
				NextPage *int `json:"next_page"`
			} `json:"pagination"`
		}
		json.Unmarshal(r["meta"], &meta)
		if meta.Pagination.NextPage == nil || len(items) == 0 {
			return out, nil
		}
	}
}

// Check makes one cheap read: is the token accepted?
func (h *Hetzner) Check(ctx context.Context) error {
	return h.do(ctx, "GET", "/locations?per_page=1", nil, nil)
}

// Options reads the project's locations, server types, images, networks,
// firewalls and SSH keys (in parallel).
func (h *Hetzner) Options(ctx context.Context) (*Options, error) {
	o := &Options{Locations: []Location{}, ServerTypes: []ServerType{}, Images: []Image{}, Networks: []Network{}, Firewalls: []Named{}, SSHKeys: []Named{}}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	get := func(path string, q url.Values, key string, each func(json.RawMessage)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := h.all(ctx, path, q, key)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			for _, it := range items {
				each(it)
			}
		}()
	}
	get("/locations", nil, "locations", func(b json.RawMessage) {
		var l Location
		if json.Unmarshal(b, &l) == nil {
			o.Locations = append(o.Locations, l)
		}
	})
	get("/server_types", nil, "server_types", func(b json.RawMessage) {
		var t struct {
			ServerType
			Deprecation *struct{} `json:"deprecation"`
			Prices      []struct {
				Location     string `json:"location"`
				PriceMonthly struct {
					Gross string `json:"gross"`
				} `json:"price_monthly"`
			} `json:"prices"`
		}
		if json.Unmarshal(b, &t) != nil {
			return
		}
		st := t.ServerType
		st.Deprecated = t.Deprecated || t.Deprecation != nil
		st.Prices = map[string]float64{}
		for _, p := range t.Prices {
			v, _ := strconv.ParseFloat(p.PriceMonthly.Gross, 64)
			st.Prices[p.Location] = v
		}
		o.ServerTypes = append(o.ServerTypes, st)
	})
	get("/images", url.Values{"type": {"system"}, "status": {"available"}}, "images", func(b json.RawMessage) {
		var i struct {
			Name, Description, Architecture string
		}
		if json.Unmarshal(b, &i) != nil || i.Name == "" {
			return
		}
		if k := slices.IndexFunc(o.Images, func(im Image) bool { return im.Name == i.Name }); k >= 0 {
			o.Images[k].Architectures = append(o.Images[k].Architectures, i.Architecture)
			slices.Sort(o.Images[k].Architectures)
			return
		}
		o.Images = append(o.Images, Image{Name: i.Name, Description: i.Description, Architectures: []string{i.Architecture}})
	})
	get("/networks", nil, "networks", func(b json.RawMessage) {
		var n struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			IPRange string `json:"ip_range"`
			Subnets []struct {
				NetworkZone string `json:"network_zone"`
			} `json:"subnets"`
		}
		if json.Unmarshal(b, &n) != nil {
			return
		}
		nw := Network{ID: strconv.FormatInt(n.ID, 10), Name: n.Name, IPRange: n.IPRange, Zones: []string{}}
		for _, s := range n.Subnets {
			if !slices.Contains(nw.Zones, s.NetworkZone) {
				nw.Zones = append(nw.Zones, s.NetworkZone)
			}
		}
		o.Networks = append(o.Networks, nw)
	})
	named := func(dst *[]Named) func(json.RawMessage) {
		return func(b json.RawMessage) {
			var n struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			}
			if json.Unmarshal(b, &n) == nil {
				*dst = append(*dst, Named{ID: strconv.FormatInt(n.ID, 10), Name: n.Name})
			}
		}
	}
	get("/firewalls", nil, "firewalls", named(&o.Firewalls))
	get("/ssh_keys", nil, "ssh_keys", named(&o.SSHKeys))
	wg.Wait()
	if len(errs) > 0 {
		return nil, errs[0]
	}
	slices.SortFunc(o.Locations, func(a, b Location) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(o.ServerTypes, func(a, b ServerType) int {
		if a.Cores != b.Cores {
			return a.Cores - b.Cores
		}
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(o.Images, func(a, b Image) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(o.Networks, func(a, b Network) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(o.Firewalls, func(a, b Named) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(o.SSHKeys, func(a, b Named) int { return strings.Compare(a.Name, b.Name) })
	return o, nil
}

// Problems lists what in t the project does not have (empty: fine).
func (o *Options) Problems(t Template) []string {
	var out []string
	var loc *Location
	for i := range o.Locations {
		if o.Locations[i].Name == t.Location {
			loc = &o.Locations[i]
		}
	}
	if loc == nil {
		out = append(out, "hetzner.location: no location "+strconv.Quote(t.Location))
	}
	archs := map[string]bool{}
	for _, name := range t.ServerTypes {
		i := slices.IndexFunc(o.ServerTypes, func(s ServerType) bool { return s.Name == name })
		switch {
		case i < 0:
			out = append(out, "hetzner.server_types: no server type "+strconv.Quote(name))
		case loc != nil && o.ServerTypes[i].Prices[loc.Name] == 0 && len(o.ServerTypes[i].Prices) > 0:
			out = append(out, "hetzner.server_types: "+name+" is not sold in "+loc.Name)
		default:
			archs[o.ServerTypes[i].Architecture] = true
		}
	}
	if !isID(t.Image) { // a snapshot ID is not in the list of system images
		i := slices.IndexFunc(o.Images, func(im Image) bool { return im.Name == t.Image })
		if i < 0 {
			out = append(out, "hetzner.image: no system image "+strconv.Quote(t.Image))
		} else {
			for a := range archs {
				if !slices.Contains(o.Images[i].Architectures, a) {
					out = append(out, "hetzner.image: "+t.Image+" has no "+a+" build")
				}
			}
		}
	}
	if i := slices.IndexFunc(o.Networks, func(n Network) bool { return n.ID == t.Network }); i < 0 {
		out = append(out, "hetzner.network: no network with ID "+t.Network)
	} else if loc != nil && !slices.Contains(o.Networks[i].Zones, loc.NetworkZone) {
		out = append(out, "hetzner.network: "+o.Networks[i].Name+" has no subnet in "+loc.NetworkZone+" (where "+loc.Name+" is)")
	}
	for _, f := range t.Firewalls {
		if !slices.ContainsFunc(o.Firewalls, func(n Named) bool { return n.ID == f }) {
			out = append(out, "hetzner.firewalls: no firewall with ID "+f)
		}
	}
	for _, k := range t.SSHKeys {
		if !slices.ContainsFunc(o.SSHKeys, func(n Named) bool { return n.ID == k || n.Name == k }) {
			out = append(out, "hetzner.ssh_keys: no SSH key "+strconv.Quote(k))
		}
	}
	return out
}

func isID(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}
