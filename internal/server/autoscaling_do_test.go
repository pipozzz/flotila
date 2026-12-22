package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/dotest"
	"github.com/pipozzz/flotila/internal/store"
)

func TestGroupDefaultsDigitalOcean(t *testing.T) {
	g := store.ScalingGroup{Name: "web", Cloud: "do", Min: 1, Max: 3,
		Hetzner:      autoscale.Template{ServerTypes: []string{"cpx32"}},
		DigitalOcean: &autoscale.DOTemplate{Sizes: []string{"s-4vcpu-8gb"}, Region: "fra1", VPC: dotest.VPCFra1}}
	if err := groupDefaults(&g); err != nil {
		t.Fatal(err)
	}
	if g.DigitalOcean.Image != "ubuntu-24-04-x64" || len(g.Hetzner.ServerTypes) != 0 || g.Provider() != "digitalocean" {
		t.Fatalf("defaults %+v", g)
	}
	// The Hetzner fields are not asked for; the DigitalOcean ones are checked.
	g.DigitalOcean.Tags = []string{"flotila-group:db"}
	g.DigitalOcean.Region = "fra 1"
	err := groupDefaults(&g)
	if err == nil || !strings.Contains(err.Error(), "digitalocean.tags") || !strings.Contains(err.Error(), "digitalocean.region") || strings.Contains(err.Error(), "hetzner") {
		t.Fatalf("validation: %v", err)
	}
	// A group without a DigitalOcean template is a Hetzner one, as before.
	h := store.ScalingGroup{Name: "web", Cloud: "hz", Min: 1, Max: 3}
	if err := groupDefaults(&h); err == nil || !strings.Contains(err.Error(), "hetzner.server_types") || h.Provider() != "hetzner" {
		t.Fatalf("hetzner group: %v", err)
	}
}

func TestRedactSecrets(t *testing.T) {
	ud := "#!/bin/sh\ncurl ... --join-token 'tok-123456789' --intro-token 'eyJhbGciOi.abc'"
	err := redactSecrets(errors.New("digitalocean: user_data "+ud+" rejected; token tok-123456789"), ud, "tok-123456789", "eyJhbGciOi.abc")
	if strings.Contains(err.Error(), "tok-123456789") || strings.Contains(err.Error(), "eyJhbGciOi") || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("not redacted: %v", err)
	}
	plain := errors.New("size not available")
	if redactSecrets(plain, ud, "", "x") != plain {
		t.Fatal("an error without secrets is changed")
	}
}

func TestGroupHasServers(t *testing.T) {
	g := &store.ScalingGroup{Status: store.GroupStatus{Nodes: []store.GroupNode{{Name: "mine", NodeID: "n1"}}}}
	if groupHasServers(g) {
		t.Fatal("a node added by hand is not the group's server")
	}
	g.Status.Nodes = append(g.Status.Nodes, store.GroupNode{Name: "web-1", ServerID: "42"})
	if !groupHasServers(g) {
		t.Fatal("a server the group made")
	}
	if !groupHasServers(&store.ScalingGroup{Removing: []store.Removal{{Name: "web-2", ServerID: "7"}}}) {
		t.Fatal("a server being removed")
	}
}
