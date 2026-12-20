package app

import "testing"

func TestPricing(t *testing.T) {
	p := Pricing{Currency: " eur ", CPU: 4, Memory: 2, Volume: 0.05}
	p.Normalize()
	if err := p.Validate(); err != nil || p.Currency != "EUR" || p.VolumeSizeGB != 10 {
		t.Fatalf("%v %+v", err, p)
	}
	c := p.Monthly(1500, 2048, p.VolumeGB(Usage{Volumes: 2})) // 1.5 GHz, 2 GB, 2 volumes of 10 GB
	if c != (Cost{CPU: 6, Memory: 4, Volumes: 1, Total: 11}) {
		t.Fatalf("cost %+v", c)
	}
	// One of the two measured at 30 GiB: 30 + 10 GB.
	if gb := p.VolumeGB(Usage{Volumes: 2, VolumesSized: 1, VolumeBytes: 30 * GiB}); gb != 40 {
		t.Fatalf("volume GB %v", gb)
	}
	if s := c.Add(c); s.Total != 22 || s.CPU != 12 {
		t.Fatalf("add %+v", s)
	}

	n := Pricing{Node: &NodePrice{Monthly: 24, CPUGHz: 8, MemoryGB: 16}}
	n.Normalize()
	if err := n.Validate(); err != nil || n.CPU != 1.5 || n.Memory != 0.75 {
		t.Fatalf("node: %v %+v", err, n)
	}
	// The whole node's capacity costs the node's price.
	if c := n.Monthly(8000, 16*1024, 0); c.Total != 24 {
		t.Fatalf("node cost %+v", c)
	}

	for name, bad := range map[string]Pricing{
		"currency": {Currency: "euro", CPU: 1},
		"negative": {Currency: "EUR", CPU: -1},
		"nothing":  {Currency: "EUR"},
		"node":     {Currency: "EUR", Node: &NodePrice{Monthly: 10}},
	} {
		bad.Normalize()
		if bad.Validate() == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
