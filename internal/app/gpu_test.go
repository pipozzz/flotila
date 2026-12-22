package app

import (
	"strings"
	"testing"
)

func TestGPUValidate(t *testing.T) {
	for _, c := range []struct {
		name string
		gpu  *GPU
		disk int
		want string
	}{
		{"none", nil, 0, ""},
		{"ok", &GPU{Count: 2, Vendor: " NVIDIA ", Model: " A100 "}, 20480, ""},
		{"count 0", &GPU{}, 0, "count 1-8"},
		{"count 9", &GPU{Count: 9}, 0, "count 1-8"},
		{"vendor", &GPU{Count: 1, Vendor: "nv/idia"}, 0, "vendor"},
		{"model", &GPU{Count: 1, Model: `A"100`}, 0, "model"},
		{"disk small", nil, 5, "disk_mb"},
		{"disk big", nil, DiskMaxMB + 1, "disk_mb"},
	} {
		a := App{ID: MakeID("shop", "prod", "ml"), Name: "ml", Project: "shop", Environment: "prod", Image: "x",
			Services: []Service{{Name: "web", Count: 1, GPU: c.gpu, DiskMB: c.disk}}}
		a.Defaults()
		err := a.Validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if c.name == "ok" && (a.Services[0].GPU.Vendor != "nvidia" || a.Services[0].GPU.Model != "A100") {
			t.Errorf("normalized %+v", a.Services[0].GPU)
		}
	}
}

func TestGPUMatches(t *testing.T) {
	g := &GPU{Count: 1}
	if g.DeviceName() != "gpu" || !g.Matches("amd", "gpu", "MI300") || g.Matches("nvidia", "fpga", "x") {
		t.Fatal("any vendor")
	}
	g = &GPU{Count: 2, Vendor: "nvidia", Model: "a100"}
	if g.DeviceName() != "nvidia/gpu" || !g.Matches("nvidia", "gpu", "NVIDIA A100-SXM4-40GB") || g.Matches("nvidia", "gpu", "Tesla T4") || g.Matches("amd", "gpu", "A100") {
		t.Fatal("vendor and model")
	}
	if g.String() != "2 nvidia/gpu (model a100)" {
		t.Fatal(g.String())
	}
}

func TestGPUQuotaAndCost(t *testing.T) {
	a := &App{Services: []Service{{Name: "web", Count: 2, CPU: 100, MemoryMB: 128, GPU: &GPU{Count: 2}}, {Name: "worker", Count: 1, CPU: 100, MemoryMB: 128}}}
	u := AppUsage(a)
	if u.GPUs != 4 {
		t.Fatalf("gpus %d", u.GPUs)
	}
	q := Quota{GPUs: 3}
	if err := q.Check(u, Usage{}, u); err == nil || !strings.Contains(err.Error(), "gpus 4 of 3") {
		t.Fatalf("quota: %v", err)
	}
	if err := q.Check(u, u, u); err != nil {
		t.Fatalf("unchanged: %v", err)
	}
	p := &Pricing{Currency: "EUR", GPU: 0.5}
	if err := p.Validate(); err != nil {
		t.Fatalf("gpu price alone: %v", err)
	}
	c := p.Cost(Usage{GPUs: 2})
	if c.GPUs != 730 || c.Total != 730 {
		t.Fatalf("cost %+v", c)
	}
	if s := c.Scale(0.5); s.GPUs != 365 || s.Total != 365 {
		t.Fatalf("scaled %+v", s)
	}
	if s := c.Add(c); s.GPUs != 1460 || s.Total != 1460 {
		t.Fatalf("added %+v", s)
	}
}
