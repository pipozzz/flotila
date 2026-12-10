package autoscale_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/hcloudtest"
)

func TestOptions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hcloudtest.Serve(w, r, r.URL.Path) {
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	old := autoscale.HetznerEndpoint
	autoscale.HetznerEndpoint = srv.URL
	defer func() { autoscale.HetznerEndpoint = old }()

	if err := (&autoscale.Hetzner{Token: "bad"}).Check(context.Background()); err == nil {
		t.Fatal("a bad token passes Check")
	}
	o, err := (&autoscale.Hetzner{Token: "t"}).Options(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Locations) != 4 || len(o.ServerTypes) != 5 || len(o.Images) != 2 || o.Networks[0].Zones[0] != "eu-central" || o.SSHKeys[0].Name != "ops" {
		t.Fatalf("options %+v", o)
	}
	if im := o.Images[1]; im.Name != "ubuntu-24.04" || !slices.Equal(im.Architectures, []string{"arm", "x86"}) {
		t.Fatalf("images merged by name: %+v", o.Images)
	}
	if st := o.ServerTypes[0]; st.Cores != 2 || st.Prices["nbg1"] == 0 {
		t.Fatalf("server type %+v", st)
	}
	if i := slices.IndexFunc(o.ServerTypes, func(s autoscale.ServerType) bool { return s.Name == "cx22" }); !o.ServerTypes[i].Deprecated {
		t.Fatal("cx22 not deprecated")
	}

	good := autoscale.Template{ServerTypes: []string{"cpx32", "cpx42"}, Location: "nbg1", Image: "ubuntu-24.04", Network: "1", Firewalls: []string{"10"}, SSHKeys: []string{"ops"}}
	if p := o.Problems(good); len(p) != 0 {
		t.Fatalf("good template: %v", p)
	}
	for _, c := range []struct {
		t    autoscale.Template
		want string
	}{
		{autoscale.Template{ServerTypes: []string{"cpx42"}, Location: "ash", Image: "ubuntu-24.04", Network: "1"}, "not sold in ash"},
		{autoscale.Template{ServerTypes: []string{"cpx32"}, Location: "ash", Image: "ubuntu-24.04", Network: "1"}, "no subnet in us-east"},
		{autoscale.Template{ServerTypes: []string{"nope"}, Location: "nbg1", Image: "ubuntu-24.04", Network: "1"}, "no server type"},
		{autoscale.Template{ServerTypes: []string{"cpx32"}, Location: "nbg1", Image: "arch", Network: "1"}, "no system image"},
		{autoscale.Template{ServerTypes: []string{"cpx32"}, Location: "nbg1", Image: "ubuntu-24.04", Network: "2"}, "no network"},
		{autoscale.Template{ServerTypes: []string{"cpx32"}, Location: "nbg1", Image: "ubuntu-24.04", Network: "1", Firewalls: []string{"9"}, SSHKeys: []string{"dev"}}, "no firewall"},
		{autoscale.Template{ServerTypes: []string{"cpx32"}, Location: "nbg1", Image: "12345", Network: "1"}, ""},
	} {
		got := strings.Join(o.Problems(c.t), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.t, got, c.want)
		}
	}
}
