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
	if n := p.ProtectionOf("production").RequiredApprovals(); n != 1 {
		t.Fatalf("an old record requires %d approvals, want 1", n)
	}
	p.Protected[0].Required = 2
	if err := p.Validate(); err != nil || p.ProtectionOf("production").RequiredApprovals() != 2 {
		t.Fatalf("required 2: %v", err)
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
		{[]ProtectedEnv{{Environment: "production", Required: 4}}, "required approvals must be 1-3"},
		{[]ProtectedEnv{{Environment: "production", Required: -1}}, "required approvals must be 1-3"},
	} {
		p.Protected = c.prot
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.prot, err, c.want)
		}
	}
}
