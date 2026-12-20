package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestVolumeHighRules(t *testing.T) {
	obs := []observation{
		{kind: "volume_high", target: "p--prod--pg-data", name: "p--prod--pg", project: "p", value: 60, detail: func(th float64) string { return "size" }},
		{kind: "volume_high", target: "p--prod--pg-data/growth", growth: true, name: "p--prod--pg", project: "p", value: 3, detail: func(th float64) string { return "growth" }},
	}
	// The built-in rule (50 GB) looks at the size only.
	cs := conditions(builtinRules(), obs)
	if len(cs) != 1 || cs[0].Key != "volume_high/p--prod--pg-data" || cs[0].Detail != "size" {
		t.Fatalf("built-in: %+v", cs)
	}
	growth := &store.AlertRule{Name: "volume-growth", Kind: "volume_high", Threshold: 2, Growth: true}
	cs = conditions([]*store.AlertRule{growth}, obs)
	if len(cs) != 1 || cs[0].Key != "volume_high/p--prod--pg-data/growth#volume-growth" || cs[0].Detail != "growth" {
		t.Fatalf("growth: %+v", cs)
	}
	growth.Threshold = 5
	if cs = conditions([]*store.AlertRule{growth}, obs); len(cs) != 0 {
		t.Fatalf("under the threshold: %+v", cs)
	}
}

func TestOwnerSizes(t *testing.T) {
	now := time.Now()
	sz := ownerSizes{"p--prod--files": {Owner: "p--prod--files", Volumes: []*store.VolumeSize{
		{Name: "a", Bytes: 4 * app.GiB, Measured: now}, {Name: "b", Bytes: 2 * app.GiB, Measured: now}, {Name: "c"},
	}}}
	u := app.Usage{Volumes: 3}
	sz.apply("p--prod--files", &u)
	if u.VolumeBytes != 6*app.GiB || u.VolumesSized != 2 {
		t.Fatalf("%+v", u)
	}
	p := app.Pricing{Volume: 1, VolumeSizeGB: 10}
	if gb := p.VolumeGB(u); gb != 16 {
		t.Fatalf("priced at %v GB", gb)
	}
	// The spec has one volume now: priced as one of the measured.
	one := app.Usage{Volumes: 1}
	sz.apply("p--prod--files", &one)
	if one.VolumesSized != 1 || one.VolumeBytes != 3*app.GiB {
		t.Fatalf("%+v", one)
	}
	none := app.Usage{Volumes: 1}
	sz.apply("other", &none)
	if none.VolumesSized != 0 {
		t.Fatalf("%+v", none)
	}
}

func TestNodeDisksAndFmt(t *testing.T) {
	st := &store.VolumeUsageState{Nodes: map[string]*store.NodeDisk{
		"b": {Name: "n2", TotalBytes: 100 * app.GiB, FreeBytes: 10 * app.GiB, GrowthPerDay: app.GiB},
		"a": {Name: "n1", TotalBytes: 100 * app.GiB, FreeBytes: 50 * app.GiB},
	}}
	ds := nodeDisks(st)
	if len(ds) != 2 || ds[0].Name != "n1" || ds[0].DaysToFull != nil || ds[1].DaysToFull == nil || *ds[1].DaysToFull != 10 {
		t.Fatalf("%+v", ds)
	}
	for b, want := range map[int64]string{0: "0 B", 1536: "1.5 KB", 300 << 20: "300 MB", -2 * app.GiB: "-2.0 GB"} {
		if got := fmtBytes(b); got != want {
			t.Errorf("fmtBytes(%d) = %q, want %q", b, got, want)
		}
	}
}
