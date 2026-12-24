package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry/regtest"
	"github.com/pipozzz/flotila/internal/store"
)

func TestNonRootViolations(t *testing.T) {
	users := map[string]string{"root:1": "", "named:1": "node", "zero:1": "0:0"}
	calls := 0
	lookup := func(image string) (string, error) {
		calls++
		u, ok := users[image]
		if !ok {
			return "", errors.New("registry unreachable")
		}
		return u, nil
	}
	deny := app.Policy{Name: "hard", Container: &app.ContainerPolicy{NonRoot: true}}
	warn := app.Policy{Name: "soft", Mode: app.PolicyWarn, Container: &app.ContainerPolicy{NonRoot: true}}
	a := &app.App{Name: "web", Environment: "prod", Image: "root:1", Services: []app.Service{
		{Name: "web", Port: 80, Sidecars: []app.Sidecar{{Name: "log", Image: "named:1"}, {Name: "init", Image: "zero:1", Container: &app.Container{User: "1000"}}}},
		{Name: "worker"},
		{Name: "safe", Container: &app.Container{User: "app"}},
	}}
	v := nonRootViolations([]app.Policy{deny, warn}, a, lookup)
	if len(v.Deny) != 2 || len(v.Warn) != 2 || !strings.Contains(v.Deny[0], "hard: service web: image root:1 runs as root") ||
		!strings.Contains(v.Deny[1], "service worker:") || calls != 2 {
		t.Fatalf("%d lookups, %+v", calls, v)
	}
	// An image that cannot be read only warns, even under a deny rule.
	a.Image = "gone:1"
	v = nonRootViolations([]app.Policy{deny}, a, lookup)
	if len(v.Deny) != 0 || len(v.Warn) != 2 || !strings.Contains(v.Warn[0], "unknown (registry unreachable)") {
		t.Fatalf("unknown: %+v", v)
	}
	// Other environments, and a git app before its first build.
	deny.Environments = []string{"staging"}
	a.Image = "root:1"
	if v := nonRootViolations([]app.Policy{deny}, a, lookup); !v.Empty() {
		t.Fatalf("other env: %+v", v)
	}
	a.Image, a.Services = "", a.Services[1:2]
	if v := nonRootViolations([]app.Policy{warn}, a, lookup); !v.Empty() {
		t.Fatalf("no image: %+v", v)
	}
}

func TestNonRootRegistry(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	reg := regtest.New()
	defer reg.Close()
	push := func(repo, user string) string {
		cfg := fmt.Appendf(nil, `{"os":"linux","architecture":"amd64","config":{"User":%q}}`, user)
		d := reg.PutBlob(cfg)
		reg.PutImage(repo, "1", fmt.Appendf(nil, `{"schemaVersion":2,"config":{"digest":%q,"size":%d},"layers":[]}`, d, len(cfg)))
		return reg.Host() + "/" + repo + ":1"
	}
	rootImg, userImg := push("acme/root", ""), push("acme/user", "1000:1000")
	if err := s.store.PutGlobalPolicies([]app.Policy{{Name: "nonroot", Projects: []string{"shop"}, Container: &app.ContainerPolicy{NonRoot: true, NoNewPrivileges: true}}}); err != nil {
		t.Fatal(err)
	}
	ps, err := s.policiesFor("shop")
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	a := &app.App{Name: "web", Project: "shop", Environment: "prod", Image: rootImg,
		Services: []app.Service{{Name: "web", Port: 80, Container: &app.Container{NoNewPrivileges: &yes}}}}
	if v := s.checkNonRoot(context.Background(), ps, a); len(v.Deny) != 1 || !strings.Contains(v.Deny[0], "runs as root") {
		t.Fatalf("root image: %+v", v)
	}
	a.Image = userImg
	if v := s.checkNonRoot(context.Background(), ps, a); !v.Empty() {
		t.Fatalf("user image: %+v", v)
	}
	if v := appViolations(ps, a); !v.Empty() {
		t.Fatalf("static rules: %+v", v)
	}
	a.Services[0].Container = nil
	if v := appViolations(ps, a); len(v.Deny) != 1 || !strings.Contains(v.Deny[0], "no_new_privileges") {
		t.Fatalf("no_new_privileges: %+v", v)
	}
	// Another project is not covered (global policy's projects filter).
	other, _ := s.policiesFor("blog")
	a.Project, a.Image = "blog", rootImg
	if v := s.checkNonRoot(context.Background(), other, a); !v.Empty() {
		t.Fatalf("blog: %+v", v)
	}
}
