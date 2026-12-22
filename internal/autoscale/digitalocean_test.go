package autoscale_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/dotest"
)

func doFake(t *testing.T) *dotest.Fake {
	f := dotest.New()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	old := autoscale.DigitalOceanEndpoint
	autoscale.DigitalOceanEndpoint = srv.URL + "/v2"
	t.Cleanup(func() { autoscale.DigitalOceanEndpoint = old })
	return f
}

func doTemplate() autoscale.DOTemplate {
	return autoscale.DOTemplate{Sizes: []string{"s-4vcpu-8gb"}, Region: "fra1", Image: "ubuntu-24-04-x64", VPC: dotest.VPCFra1,
		Tags: []string{"web-fw"}, SSHKeys: []string{"101", dotest.FingerprintOps}}
}

func TestDigitalOceanDroplets(t *testing.T) {
	f := doFake(t)
	ctx := context.Background()
	c := &autoscale.DigitalOcean{Token: "tok"}
	if err := (&autoscale.DigitalOcean{Token: "bad"}).Check(ctx); err == nil || !strings.Contains(err.Error(), "digitalocean:") {
		t.Fatalf("bad token: %v", err)
	}
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}

	// The first size is unavailable: the next one is made.
	tpl := doTemplate()
	tpl.Sizes = []string{"s-2vcpu-4gb", "s-4vcpu-8gb"}
	f.Unavailable["s-2vcpu-4gb"] = true
	s, err := c.Create(ctx, "web", "web-abc123", "#!/bin/sh\necho secret", tpl)
	if err != nil || s.Type != "s-4vcpu-8gb" || s.Name != "web-abc123" {
		t.Fatalf("create: %+v %v", s, err)
	}
	d := f.Droplets()[0]
	if !slices.Contains(d.Tags, autoscale.DOTag) || !slices.Contains(d.Tags, "flotila-group:web") || !slices.Contains(d.Tags, "web-fw") ||
		d.VPC != dotest.VPCFra1 || d.UserData != "#!/bin/sh\necho secret" || d.Image != "ubuntu-24-04-x64" || len(d.SSHKeys) != 2 {
		t.Fatalf("droplet %+v", d)
	}
	// A size not offered in the region; then a non-422 error stops the list.
	tpl.Sizes = []string{"c-4"}
	tpl.Region, tpl.VPC = "nyc3", dotest.VPCNyc3
	if _, err := c.Create(ctx, "web", "web-x", "", tpl); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("c-4 in nyc3: %v", err)
	}
	if _, err := c.Create(ctx, "web", "other-x", "", doTemplate()); err == nil {
		t.Fatal("a name without the group's prefix")
	}
	bad := doTemplate()
	bad.Tags = []string{"flotila-group:db"}
	if _, err := c.Create(ctx, "web", "web-y", "", bad); err == nil {
		t.Fatal("a flotila tag of the user's")
	}

	// Droplets of others: no tags, another group's tag, our tags under a
	// foreign name. None is listed or deleted.
	foreign := f.Add(dotest.Droplet{Name: "web-db1", Tags: []string{"flotila-group:web"}})
	other := f.Add(dotest.Droplet{Name: "api-1", Tags: []string{autoscale.DOTag, "flotila-group:api"}})
	renamed := f.Add(dotest.Droplet{Name: "prod-db", Tags: []string{autoscale.DOTag, "flotila-group:web"}})
	list, err := c.List(ctx, "web")
	if err != nil || len(list) != 1 || list[0].Name != "web-abc123" {
		t.Fatalf("list %+v %v", list, err)
	}
	for _, id := range []int64{foreign, other, renamed} {
		if err := c.Delete(ctx, "web", itoa(id)); err == nil || !strings.Contains(err.Error(), "not deleted") {
			t.Fatalf("delete of %d: %v", id, err)
		}
	}
	if len(f.Deleted) != 0 {
		t.Fatalf("deleted %v", f.Deleted)
	}
	if err := c.Delete(ctx, "web", "1/../2"); err == nil {
		t.Fatal("an ID that is not a number")
	}
	if err := c.Delete(ctx, "web", list[0].ID); err != nil || len(f.Deleted) != 1 {
		t.Fatalf("delete: %v %v", err, f.Deleted)
	}
	if err := c.Delete(ctx, "web", list[0].ID); err != nil {
		t.Fatal("delete of a gone droplet:", err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestDigitalOceanOptions(t *testing.T) {
	doFake(t)
	o, err := (&autoscale.DigitalOcean{Token: "tok"}).Options(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if o.Provider != "digitalocean" || len(o.Regions) != 4 || o.Sizes[1].Slug != "s-2vcpu-4gb" || o.Sizes[1].Memory != 4 ||
		len(o.VPCs) != 2 || o.SSHKeys[0].ID != "101" || !slices.Equal(o.Tags, []string{"web-fw"}) {
		t.Fatalf("options %+v", o)
	}
	if p := o.Problems(doTemplate()); len(p) != 0 {
		t.Fatalf("problems of a good template: %v", p)
	}
	p := strings.Join(o.Problems(autoscale.DOTemplate{Sizes: []string{"c-4", "s-1vcpu-512mb-10gb", "x"}, Region: "nyc3", Image: "arch", VPC: dotest.VPCFra1, SSHKeys: []string{"9"}}), "; ")
	for _, want := range []string{"c-4 is not offered in nyc3", "s-1vcpu-512mb-10gb is not available", `no size "x"`, `no distribution image "arch"`, "cluster is in fra1, not in nyc3", `no SSH key "9"`} {
		if !strings.Contains(p, want) {
			t.Errorf("problems lack %q: %s", want, p)
		}
	}
	if p := o.Problems(autoscale.DOTemplate{Sizes: []string{"s-2vcpu-4gb"}, Region: "sfo1", Image: "123456", VPC: dotest.VPCFra1}); !strings.Contains(strings.Join(p, ";"), "takes no new droplets") {
		t.Fatalf("sfo1: %v", p)
	}
}

func TestDOTemplateValidate(t *testing.T) {
	good := doTemplate()
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*autoscale.DOTemplate){
		"no sizes":    func(t *autoscale.DOTemplate) { t.Sizes = nil },
		"many sizes":  func(t *autoscale.DOTemplate) { t.Sizes = []string{"a", "b", "c", "d", "e", "f"} },
		"size quote":  func(t *autoscale.DOTemplate) { t.Sizes = []string{"s-1'; rm"} },
		"region":      func(t *autoscale.DOTemplate) { t.Region = "FRA 1" },
		"image":       func(t *autoscale.DOTemplate) { t.Image = "../ubuntu" },
		"vpc":         func(t *autoscale.DOTemplate) { t.VPC = "default" },
		"tag":         func(t *autoscale.DOTemplate) { t.Tags = []string{"has space"} },
		"flotila tag": func(t *autoscale.DOTemplate) { t.Tags = []string{"Flotila-autoscaling"} },
		"long tag":    func(t *autoscale.DOTemplate) { t.Tags = []string{strings.Repeat("a", 65)} },
		"many tags":   func(t *autoscale.DOTemplate) { t.Tags = slices.Repeat([]string{"a"}, 11) },
		"ssh key":     func(t *autoscale.DOTemplate) { t.SSHKeys = []string{"ops"} },
		"many keys":   func(t *autoscale.DOTemplate) { t.SSHKeys = slices.Repeat([]string{"1"}, 11) },
	} {
		tpl := doTemplate()
		mut(&tpl)
		if tpl.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDigitalOceanNoRedirect(t *testing.T) {
	var leaked bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked = true
		}
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/account", http.StatusFound)
	}))
	defer srv.Close()
	old := autoscale.DigitalOceanEndpoint
	autoscale.DigitalOceanEndpoint = srv.URL
	defer func() { autoscale.DigitalOceanEndpoint = old }()
	if err := (&autoscale.DigitalOcean{Token: "tok"}).Check(context.Background()); err == nil || leaked {
		t.Fatalf("redirect followed: %v leaked=%v", err, leaked)
	}
}

// List reads every page by number and never follows the answer's URL.
func TestDigitalOceanPages(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("page")
		pages = append(pages, p)
		next := `"https://evil.example/v2/droplets?page=2"`
		name := "web-a"
		if p == "2" {
			next, name = `null`, "web-b"
		}
		w.Write([]byte(`{"droplets":[{"id":` + p + `,"name":"` + name + `","tags":["flotila-autoscaling","flotila-group:web"]}],"links":{"pages":{"next":` + next + `}}}`))
	}))
	defer srv.Close()
	old := autoscale.DigitalOceanEndpoint
	autoscale.DigitalOceanEndpoint = srv.URL
	defer func() { autoscale.DigitalOceanEndpoint = old }()
	list, err := (&autoscale.DigitalOcean{Token: "tok"}).List(context.Background(), "web")
	if err != nil || len(list) != 2 || list[1].Name != "web-b" || !slices.Equal(pages, []string{"1", "2"}) {
		t.Fatalf("list %+v %v pages %v", list, err, pages)
	}
}
