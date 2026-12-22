package server

import (
	"fmt"
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestValidGroupMappings(t *testing.T) {
	ok, err := validGroupMappings([]store.GroupMapping{
		{Group: " ops ", Team: "ops"},
		{Group: "devs", Project: "shop", Role: "deployer"},
		{Group: "ops", Team: "ops"}, // duplicate: dropped
	})
	if err != nil || len(ok) != 2 || ok[0].Group != "ops" {
		t.Fatalf("valid: %v %v", ok, err)
	}
	for _, bad := range [][]store.GroupMapping{
		{{Group: "", Team: "ops"}},
		{{Group: "x"}},
		{{Group: "x", Team: "Bad Team"}},
		{{Group: "x", Project: "shop"}},
		{{Group: "x", Role: "admin"}},
		{{Group: "x", Project: "shop", Role: "owner"}},
		{{Group: "x", Project: "Shop!", Role: "admin"}},
	} {
		if _, err := validGroupMappings(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	many := make([]store.GroupMapping, maxGroupMappings+1)
	for i := range many {
		many[i] = store.GroupMapping{Group: fmt.Sprint(i), Team: "ops"}
	}
	if _, err := validGroupMappings(many); err == nil {
		t.Error("accepted too many mappings")
	}
}

func TestCheckMappingTeams(t *testing.T) {
	teams := []auth.Team{{Name: "ops"}, {Name: "idp", SCIM: "okta"}}
	if err := checkMappingTeams([]store.GroupMapping{{Group: "a", Team: "ops"}, {Group: "b", Project: "p", Role: "viewer"}}, teams); err != nil {
		t.Fatal(err)
	}
	if err := checkMappingTeams([]store.GroupMapping{{Group: "a", Team: "nope"}}, teams); err == nil {
		t.Error("a missing team passed")
	}
	if err := checkMappingTeams([]store.GroupMapping{{Group: "a", Team: "idp"}}, teams); err == nil {
		t.Error("a SCIM team passed")
	}
}

func TestMappedGrants(t *testing.T) {
	p := &store.SSOProvider{Kind: "oidc", GroupMappings: []store.GroupMapping{
		{Group: "ops", Team: "ops", Project: "shop", Role: "viewer"},
		{Group: "admins", Project: "shop", Role: "admin"},
		{Group: "devs", Project: "blog", Role: "deployer"},
		{Group: "Ops", Team: "other"}, // case matters for oidc/saml
	}}
	matched, teams, binds := mappedGrants(p, []string{"ops", "admins", "unrelated"})
	if !slices.Equal(matched, []string{"admins", "ops"}) || !slices.Equal(teams, []string{"ops"}) {
		t.Fatalf("matched %v teams %v", matched, teams)
	}
	if fmt.Sprint(binds) != "[{shop admin}]" { // the highest role per project
		t.Fatalf("bindings %v", binds)
	}
	gh := &store.SSOProvider{Kind: "github", GroupMappings: []store.GroupMapping{{Group: "Acme", Team: "ops"}}}
	if _, teams, _ := mappedGrants(gh, []string{"acme"}); !slices.Equal(teams, []string{"ops"}) {
		t.Fatalf("github orgs are case-insensitive: %v", teams)
	}
	if m, tm, b := mappedGrants(p, nil); m != nil || tm != nil || b != nil {
		t.Fatalf("no groups: %v %v %v", m, tm, b)
	}
}

func TestApplyTeams(t *testing.T) {
	none := func(string) bool { return false }
	teams := map[string]auth.Team{
		"ops":    {Name: "ops", Members: []string{"bob"}},
		"manual": {Name: "manual", Members: []string{"ann"}}, // an admin added ann
		"old":    {Name: "old", Members: []string{"ann"}},
		"idp":    {Name: "idp", SCIM: "okta"},
	}
	owned, changes, changed := applyTeams(teams, "ann", []string{"ops", "manual", "idp", "gone"}, []string{"old"}, none)
	if !changed || !slices.Equal(owned, []string{"ops"}) || fmt.Sprint(changes) != "[+team ops -team old]" {
		t.Fatalf("owned %v changes %v", owned, changes)
	}
	if !slices.Contains(teams["ops"].Members, "ann") || slices.Contains(teams["old"].Members, "ann") {
		t.Fatalf("teams: %v", teams)
	}
	if !slices.Contains(teams["manual"].Members, "ann") || len(teams["idp"].Members) != 0 {
		t.Fatalf("manual or SCIM team touched: %v", teams)
	}
	// Groups gone: only what the provider added goes; a manual
	// membership stays even when a mapping used to match it.
	owned, changes, _ = applyTeams(teams, "ann", nil, []string{"ops"}, none)
	if len(owned) != 0 || fmt.Sprint(changes) != "[-team ops]" || !slices.Contains(teams["manual"].Members, "ann") {
		t.Fatalf("owned %v changes %v teams %v", owned, changes, teams)
	}
	// Another provider of the same user also gave it: it stays.
	teams["ops"] = auth.Team{Name: "ops", Members: []string{"ann"}}
	_, changes, changed = applyTeams(teams, "ann", nil, []string{"ops"}, func(n string) bool { return n == "ops" })
	if changed || len(changes) != 0 || !slices.Contains(teams["ops"].Members, "ann") {
		t.Fatalf("shared membership removed: %v %v", changes, teams)
	}
	// Already a member and owned before: stays owned, no change.
	owned, _, changed = applyTeams(teams, "ann", []string{"ops"}, []string{"ops"}, none)
	if changed || !slices.Equal(owned, []string{"ops"}) {
		t.Fatalf("owned %v changed %v", owned, changed)
	}
}

func TestBindingChanges(t *testing.T) {
	prev := []auth.Binding{{Project: "a", Role: "viewer"}, {Project: "b", Role: "admin"}}
	next := []auth.Binding{{Project: "a", Role: "deployer"}, {Project: "c", Role: "viewer"}}
	if got := fmt.Sprint(bindingChanges(prev, next)); got != "[viewer→deployer in a +viewer in c -admin in b]" {
		t.Fatal(got)
	}
	if bindingChanges(next, next) != nil {
		t.Fatal("no change expected")
	}
}

func TestSSOBindingsCount(t *testing.T) {
	u := &auth.User{Name: "ann", Role: auth.Viewer, Bindings: []auth.Binding{{Project: "shop", Role: auth.Viewer}},
		SSOGroups: map[string]*auth.SSOGroupSync{"okta": {Bindings: []auth.Binding{{Project: "shop", Role: auth.Deployer}}}}}
	if got := topRole(u, nil); got != auth.Deployer {
		t.Fatalf("top role %s", got)
	}
	if bs := ssoBindings(u); len(bs) != 1 || bs[0].Provider != "okta" {
		t.Fatalf("%v", bs)
	}
	// The user's own binding is untouched by the provider's.
	if u.Bindings[0].Role != auth.Viewer {
		t.Fatal("own binding changed")
	}
}

func TestKeepGroups(t *testing.T) {
	long := string(make([]byte, maxGroupLen+1))
	if got := keepGroups([]string{"b", "a", "b", "", long}); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
	if got := keepGroups(nil); got == nil || len(got) != 0 {
		t.Fatal("want an empty list")
	}
}
