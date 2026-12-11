package autoscale_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/hcloudtest"
)

func TestHetznerEdge(t *testing.T) {
	fake := hcloudtest.NewEdge()
	fake.AddServer(1, "e1", "203.0.113.1")
	fake.AddServer(2, "e2", "203.0.113.2")
	fake.AddFloatingIP(5, "198.51.100.50")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fake.Serve(w, r, r.URL.Path) {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := autoscale.HetznerEndpoint
	autoscale.HetznerEndpoint = srv.URL
	defer func() { autoscale.HetznerEndpoint = old }()
	ctx := context.Background()
	h := &autoscale.Hetzner{Token: "t"}

	servers, err := h.ServersByIP(ctx)
	if err != nil || servers["203.0.113.2"].ID != "2" || len(servers) != 2 {
		t.Fatalf("servers %v %v", servers, err)
	}
	lb, err := h.CreateLoadBalancer(ctx, "flotila-edge", "lb11", "fsn1", "1")
	if err != nil || lb.PrivateIP == "" || lb.PublicIP == "" {
		t.Fatalf("create %+v %v", lb, err)
	}
	if err := h.AddTarget(ctx, lb.ID, "1", true); err != nil {
		t.Fatal(err)
	}
	if err := h.AddService(ctx, lb.ID, autoscale.LBService{Protocol: "tcp", ListenPort: 443, DestPort: 443}); err != nil {
		t.Fatal(err)
	}
	if err := h.UpdateService(ctx, lb.ID, autoscale.LBService{Protocol: "tcp", ListenPort: 443, DestPort: 8443, ProxyProtocol: true}); err != nil {
		t.Fatal(err)
	}
	got, err := h.GetLoadBalancer(ctx, lb.ID)
	if err != nil || len(got.Targets) != 1 || got.Targets[0].ServerID != "1" || !got.Targets[0].Private ||
		got.Targets[0].Health["443"] != "healthy" || len(got.Services) != 1 || got.Services[0].DestPort != 8443 || !got.Services[0].ProxyProtocol {
		t.Fatalf("lb %+v %v", got, err)
	}
	if err := h.RemoveTarget(ctx, lb.ID, "1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.GetLoadBalancer(ctx, lb.ID); len(got.Targets) != 0 {
		t.Fatalf("targets after remove: %+v", got.Targets)
	}
	if _, err := h.GetLoadBalancer(ctx, "424242"); err == nil {
		t.Fatal("missing load balancer: no error")
	}

	if err := h.AssignFloatingIP(ctx, "5", "2"); err != nil {
		t.Fatal(err)
	}
	f, err := h.GetFloatingIP(ctx, "5")
	if err != nil || f.ServerID != "2" || f.IP != "198.51.100.50" {
		t.Fatalf("fip %+v %v", f, err)
	}
}
