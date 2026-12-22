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

// DOOptions are what a DigitalOcean team offers for new droplets: the
// group form picks from them, and a group is checked against them.
type DOOptions struct {
	Provider string     `json:"provider"` // digitalocean
	Regions  []DORegion `json:"regions"`
	Sizes    []DOSize   `json:"sizes"`
	Images   []DOImage  `json:"images"`
	VPCs     []DOVPC    `json:"vpcs"`
	SSHKeys  []DOSSHKey `json:"ssh_keys"`
	Tags     []string   `json:"tags"`
}

type DORegion struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

type DOSize struct {
	Slug         string   `json:"slug"`
	Description  string   `json:"description"`
	VCPUs        int      `json:"vcpus"`
	Memory       float64  `json:"memory"` // GB
	Disk         int      `json:"disk"`   // GB
	PriceMonthly float64  `json:"price_monthly"`
	Regions      []string `json:"regions"`
	Available    bool     `json:"available"`
}

type DOImage struct {
	Slug         string   `json:"slug"`
	Name         string   `json:"name"`
	Distribution string   `json:"distribution"`
	Regions      []string `json:"regions"`
}

type DOVPC struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Region  string `json:"region"`
	IPRange string `json:"ip_range"`
	Default bool   `json:"default,omitempty"`
}

type DOSSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// Options reads the team's regions, sizes, distribution images, VPCs, SSH
// keys and tags (in parallel).
func (c *DigitalOcean) Options(ctx context.Context) (*DOOptions, error) {
	o := &DOOptions{Provider: "digitalocean", Regions: []DORegion{}, Sizes: []DOSize{}, Images: []DOImage{}, VPCs: []DOVPC{}, SSHKeys: []DOSSHKey{}, Tags: []string{}}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	get := func(path string, q url.Values, key string, each func(json.RawMessage)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := c.all(ctx, path, q, key)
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
	get("/regions", nil, "regions", func(b json.RawMessage) {
		var r DORegion
		if json.Unmarshal(b, &r) == nil && r.Slug != "" {
			o.Regions = append(o.Regions, r)
		}
	})
	get("/sizes", nil, "sizes", func(b json.RawMessage) {
		var s struct {
			DOSize
			Memory int `json:"memory"` // MB in the API
		}
		if json.Unmarshal(b, &s) != nil || s.Slug == "" {
			return
		}
		sz := s.DOSize
		sz.Memory = float64(s.Memory) / 1024
		if sz.Regions == nil {
			sz.Regions = []string{}
		}
		o.Sizes = append(o.Sizes, sz)
	})
	get("/images", url.Values{"type": {"distribution"}}, "images", func(b json.RawMessage) {
		var i struct {
			DOImage
			Status string `json:"status"`
		}
		if json.Unmarshal(b, &i) != nil || i.Slug == "" || (i.Status != "" && i.Status != "available") {
			return
		}
		if i.Regions == nil {
			i.Regions = []string{}
		}
		o.Images = append(o.Images, i.DOImage)
	})
	get("/vpcs", nil, "vpcs", func(b json.RawMessage) {
		var v DOVPC
		if json.Unmarshal(b, &v) == nil && v.ID != "" {
			o.VPCs = append(o.VPCs, v)
		}
	})
	get("/account/keys", nil, "ssh_keys", func(b json.RawMessage) {
		var k struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Fingerprint string `json:"fingerprint"`
		}
		if json.Unmarshal(b, &k) == nil {
			o.SSHKeys = append(o.SSHKeys, DOSSHKey{ID: strconv.FormatInt(k.ID, 10), Name: k.Name, Fingerprint: k.Fingerprint})
		}
	})
	get("/tags", nil, "tags", func(b json.RawMessage) {
		var t struct {
			Name string `json:"name"`
		}
		// flotila's own tags are not offered (a group cannot take them).
		if json.Unmarshal(b, &t) == nil && t.Name != "" && !strings.HasPrefix(strings.ToLower(t.Name), "flotila") {
			o.Tags = append(o.Tags, t.Name)
		}
	})
	wg.Wait()
	if len(errs) > 0 {
		return nil, errs[0]
	}
	slices.SortFunc(o.Regions, func(a, b DORegion) int { return strings.Compare(a.Slug, b.Slug) })
	slices.SortFunc(o.Sizes, func(a, b DOSize) int {
		if a.PriceMonthly != b.PriceMonthly {
			if a.PriceMonthly < b.PriceMonthly {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Slug, b.Slug)
	})
	slices.SortFunc(o.Images, func(a, b DOImage) int { return strings.Compare(a.Slug, b.Slug) })
	slices.SortFunc(o.VPCs, func(a, b DOVPC) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(o.SSHKeys, func(a, b DOSSHKey) int { return strings.Compare(a.Name, b.Name) })
	slices.Sort(o.Tags)
	return o, nil
}

// Problems lists what in t the team does not have (empty: fine).
func (o *DOOptions) Problems(t DOTemplate) []string {
	var out []string
	i := slices.IndexFunc(o.Regions, func(r DORegion) bool { return r.Slug == t.Region })
	switch {
	case i < 0:
		out = append(out, "digitalocean.region: no region "+strconv.Quote(t.Region))
	case !o.Regions[i].Available:
		out = append(out, "digitalocean.region: "+t.Region+" takes no new droplets")
	}
	for _, name := range t.Sizes {
		k := slices.IndexFunc(o.Sizes, func(s DOSize) bool { return s.Slug == name })
		switch {
		case k < 0:
			out = append(out, "digitalocean.sizes: no size "+strconv.Quote(name))
		case !o.Sizes[k].Available:
			out = append(out, "digitalocean.sizes: "+name+" is not available")
		case !slices.Contains(o.Sizes[k].Regions, t.Region):
			out = append(out, "digitalocean.sizes: "+name+" is not offered in "+t.Region)
		}
	}
	if !doIDRe.MatchString(t.Image) { // a snapshot ID is not in the list of distributions
		k := slices.IndexFunc(o.Images, func(im DOImage) bool { return im.Slug == t.Image })
		switch {
		case k < 0:
			out = append(out, "digitalocean.image: no distribution image "+strconv.Quote(t.Image))
		case len(o.Images[k].Regions) > 0 && !slices.Contains(o.Images[k].Regions, t.Region):
			out = append(out, "digitalocean.image: "+t.Image+" is not offered in "+t.Region)
		}
	}
	if k := slices.IndexFunc(o.VPCs, func(v DOVPC) bool { return v.ID == t.VPC }); k < 0 {
		out = append(out, "digitalocean.vpc: no VPC with ID "+t.VPC)
	} else if o.VPCs[k].Region != t.Region {
		out = append(out, "digitalocean.vpc: "+o.VPCs[k].Name+" is in "+o.VPCs[k].Region+", not in "+t.Region)
	}
	for _, key := range t.SSHKeys {
		if !slices.ContainsFunc(o.SSHKeys, func(k DOSSHKey) bool { return k.ID == key || k.Fingerprint == key }) {
			out = append(out, "digitalocean.ssh_keys: no SSH key "+strconv.Quote(key))
		}
	}
	return out
}
