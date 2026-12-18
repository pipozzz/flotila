package app

import (
	"strings"
	"testing"
)

func TestProtectedEnvironments(t *testing.T) {
	p := Project{Name: "shop", Environments: []string{"staging", "production"},
		Protected: []ProtectedEnv{{Environment: "production", Approvers: "release-team"}}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if pe := p.ProtectionOf("production"); pe == nil || pe.Approvers != "release-team" {
		t.Fatalf("production: %+v", pe)
	}
	if p.ProtectionOf("staging") != nil {
		t.Fatal("staging is not protected")
	}
	for _, c := range []struct {
		prot []ProtectedEnv
		want string
	}{
		{[]ProtectedEnv{{Environment: "qa"}}, `no environment "qa"`},
		{[]ProtectedEnv{{Environment: "production"}, {Environment: "production"}}, `"production" twice`},
		{[]ProtectedEnv{{Environment: "production", Approvers: "Release Team"}}, "not a team name"},
	} {
		p.Protected = c.prot
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.prot, err, c.want)
		}
	}
}
