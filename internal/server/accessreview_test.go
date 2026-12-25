package server

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestBuildAccessReview(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	old := now.Add(-200 * 24 * time.Hour)
	recent := now.Add(-2 * 24 * time.Hour)
	in := accessInputs{
		Users: []*auth.User{
			{Name: "root-admin", Role: auth.Admin, Hash: "h", TOTP: "x", Created: old},                                                                                       // global admin, 2FA, used recently
			{Name: "dev", Role: auth.Viewer, Hash: "h", Created: old, Bindings: []auth.Binding{{Project: "shop", Role: auth.Deployer}, {Project: "blog", Role: auth.Admin}}}, // binding, no 2FA, never signed in
			{Name: "other", Role: auth.Viewer, Hash: "h", Projects: []string{"blog"}, Created: recent},                                                                       // limited to another project: no access
			{Name: "ops1", Role: auth.Viewer, Projects: []string{"blog"}, Created: recent, SCIM: "okta"},                                                                     // via team only
			{Name: "sso", Role: auth.Viewer, Projects: []string{"blog"}, Created: recent, SSO: map[string]string{"okta": "s@x"}, // via SSO group mapping
				SSOGroups: map[string]*auth.SSOGroupSync{"okta": {Groups: []string{"shop-admins"}, Bindings: []auth.Binding{{Project: "shop", Role: auth.Admin}}}}},
			{Name: "gone", Role: auth.Deployer, Hash: "h", Disabled: true, Created: recent},
		},
		Teams: []auth.Team{
			{Name: "ops", Members: []string{"ops1"}, Bindings: []auth.Binding{{Project: "shop", Role: auth.Deployer}, {Project: "blog", Role: auth.Viewer}}, SCIM: "okta"},
			{Name: "writers", Members: []string{"other"}, Bindings: []auth.Binding{{Project: "blog", Role: auth.Admin}}},
		},
		Tokens: []store.UserToken{
			{User: "root-admin", Token: auth.Token{ID: "t1", Name: "ci", Created: old}}, // broad, never expires, unused
			{User: "dev", Token: auth.Token{ID: "t2", Name: "scoped", Created: recent, Projects: []string{"shop"}, Scopes: []string{"deploy"}, ExpiresAt: now.Add(time.Hour), LastUsed: recent}},
			{User: "dev", Token: auth.Token{ID: "t3", Name: "blog-only", Created: recent, Projects: []string{"blog"}}}, // not for shop
			{User: "root-admin", Token: auth.Token{ID: "t4", Name: "capped", Created: recent, Role: auth.Viewer, LastUsed: recent, ExpiresAt: now.Add(-time.Hour)}},
			{User: "other", Token: auth.Token{ID: "t5", Name: "x", Created: recent}}, // its user has no access
		},
		CITrust: []*store.CITrust{
			{Name: "gha", Project: "shop", Issuer: "https://token.actions.githubusercontent.com", Role: "deployer", TTL: 15, Created: old, Claims: map[string]string{"repository": "acme/shop"}},
		},
		Hooks: []*store.DeployHook{
			{ID: "h1", App: "shop--prod--web", Name: "registry", Created: old, LastUsed: recent},
			{ID: "h2", App: "blog--prod--web", Name: "other", Created: recent},
			{ID: "h3", App: "legacy", Name: "old-app", Created: recent},
		},
		Invites: []*store.Invite{
			{ID: "i1", Role: auth.Viewer, Projects: []string{"shop"}, Email: "new@x", By: "root-admin", Created: recent, Expires: now.Add(time.Hour)},
			{ID: "i2", Role: auth.Viewer, Projects: []string{"blog"}, Created: recent, Expires: now.Add(time.Hour)},                         // another project
			{ID: "i3", Role: auth.Viewer, Projects: []string{"blog"}, Teams: []string{"ops"}, Created: recent, Expires: now.Add(time.Hour)}, // shop through the team
			{ID: "i4", Role: auth.Admin, Created: recent, Expires: now.Add(-time.Hour)},                                                     // expired
		},
		Access: []*store.AccessRequest{
			{ID: "ac-1", User: "other", Project: "shop", Role: auth.Deployer, Status: store.AccessApproved, Until: now.Add(time.Hour), Reason: "incident"},
			{ID: "ac-2", User: "other", Project: "shop", Role: auth.Admin, Status: store.AccessApproved, Until: now.Add(-time.Hour)},
		},
		LastSignIn: map[string]time.Time{"root-admin": recent},
	}
	rows := buildAccessReview("shop", in, map[string]string{"legacy": "shop"}, accessCaller{Name: "root-admin", ClusterAdmin: true, ProjectAdmin: true}, now)
	byID := map[string]accessRow{}
	var ids []string
	for _, r := range rows {
		byID[r.Kind+":"+r.ID] = r
		ids = append(ids, r.Kind+":"+r.ID)
	}
	want := []string{"user:dev", "user:gone", "user:ops1", "user:root-admin", "user:sso", "team:ops", "token:dev/t2", "token:root-admin/t1", "token:root-admin/t4",
		"ci_trust:gha", "deploy_hook:legacy/h3", "deploy_hook:shop--prod--web/h1", "invite:i1", "invite:i3", "elevation:ac-1"}
	if !slices.Equal(ids, want) {
		t.Fatalf("rows:\n%v\nwant\n%v", ids, want)
	}
	flags := func(id string, want ...string) {
		t.Helper()
		got := slices.Sorted(slices.Values(byID[id].Flags))
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s flags %v, want %v", id, got, want)
		}
	}
	flags("user:root-admin", flagAdmin)
	flags("user:dev", flagNo2FA) // its token was used: active
	flags("user:gone", flagDisabled, flagNo2FA)
	flags("user:ops1", flagSSO)
	flags("user:sso", flagAdmin, flagSSO)
	flags("team:ops", flagSSO)
	flags("token:root-admin/t1", flagAdmin, flagUnused, flagNeverExpires, flagBroad)
	flags("token:dev/t2")
	flags("token:root-admin/t4", flagExpired, flagBroad)
	flags("ci_trust:gha", flagUnused)
	flags("deploy_hook:shop--prod--web/h1", flagNeverExpires)
	flags("invite:i1")
	flags("elevation:ac-1")

	if r := byID["user:dev"]; r.Role != auth.Deployer || r.Revoke == nil || r.Revoke.Path != "/api/users/dev" {
		t.Errorf("dev: %+v", r)
	} else if b := r.Revoke.Body.(map[string]any)["bindings"].([]auth.Binding); len(b) != 1 || b[0].Project != "blog" {
		t.Errorf("dev keeps %v", b)
	}
	if r := byID["user:ops1"]; r.Role != auth.Deployer || r.Revoke != nil || !slices.Equal(r.Teams, []string{"ops"}) {
		t.Errorf("ops1: %+v", r)
	}
	if r := byID["user:sso"]; !strings.Contains(strings.Join(r.Via, ";"), "sso okta admin (groups shop-admins)") {
		t.Errorf("sso via %v", r.Via)
	}
	if r := byID["team:ops"]; r.Revoke == nil || len(r.Revoke.Body.(auth.Team).Bindings) != 1 {
		t.Errorf("team: %+v", r.Revoke)
	}
	if r := byID["token:root-admin/t4"]; r.Role != auth.Viewer || r.Revoke.Path != "/api/me/tokens/t4" {
		t.Errorf("capped token: %+v", r)
	}
	if r := byID["token:dev/t2"]; r.Revoke.Path != "/api/users/dev/tokens/t2" {
		t.Errorf("dev's token: %+v", r.Revoke)
	}
	if r := byID["invite:i3"]; r.Role != auth.Deployer {
		t.Errorf("invite through team: %+v", r)
	}

	// A project admin (not a cluster admin) may only delete rules, hooks
	// and end elevations; their own tokens stay revocable.
	rows = buildAccessReview("shop", in, map[string]string{"legacy": "shop"}, accessCaller{Name: "dev", ProjectAdmin: true}, now)
	for _, r := range rows {
		has := r.Revoke != nil
		mine := r.Kind == "token" && r.Owner == "dev"
		want := r.Kind == "ci_trust" || r.Kind == "deploy_hook" || r.Kind == "elevation" || mine
		if has != want {
			t.Errorf("project admin: %s %s revoke %v", r.Kind, r.ID, r.Revoke)
		}
	}
}

func TestAccessReviewDue(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	if reviewDue(&store.AccessReviews{}) != nil {
		t.Error("off: no due date")
	}
	rec := &store.AccessReviews{EveryDays: 30, Since: now.Add(-40 * day)}
	if d := reviewDue(rec); d == nil || !d.Equal(now.Add(-10*day)) {
		t.Errorf("due %v", d)
	}
	rec.Reviews = []store.AccessAttestation{{By: "eva", At: now.Add(-5 * day)}}
	if d := reviewDue(rec); !d.Equal(now.Add(25 * day)) {
		t.Errorf("after a review: %v", d)
	}
	if digestAccessReviewOf(rec, now) != nil {
		t.Error("not overdue")
	}
	// Overdue 10 days, then 40 days (a second reminder at 30 days).
	recs := map[string]*store.AccessReviews{"shop": {EveryDays: 30, Since: now.Add(-40 * day)}, "blog": rec}
	evs := accessReviewDueEvents(recs, now.Add(-11*day), now)
	if len(evs) != 1 || evs[0].Project != "shop" || evs[0].Event != "access_review_due" || !evs[0].Time.Equal(now.Add(-10*day)) || !strings.Contains(evs[0].Detail, "never reviewed") {
		t.Fatalf("events %+v", evs)
	}
	if evs := accessReviewDueEvents(recs, now.Add(-9*day), now); len(evs) != 0 {
		t.Errorf("fired again within the interval: %+v", evs)
	}
	later := now.Add(30 * day)
	delete(recs, "blog")
	evs = accessReviewDueEvents(recs, now.Add(19*day), later)
	if len(evs) != 1 || !evs[0].Time.Equal(now.Add(20*day)) {
		t.Errorf("second reminder %+v", evs)
	}
	if d := digestAccessReviewOf(recs["shop"], now); d == nil || d.LastAt != nil || d.EveryDays != 30 {
		t.Errorf("digest %+v", d)
	}
	r := &digestReport{AccessReview: digestAccessReviewOf(recs["shop"], now)}
	if !strings.Contains(r.text(), "Access review: overdue (every 30 days), never reviewed") {
		t.Errorf("digest text %q", r.text())
	}
}

func TestAccessReviewCSV(t *testing.T) {
	w := httptest.NewRecorder()
	writeAccessCSV(w, []accessRow{{Kind: "token", ID: "u/t1", Name: "=HYPERLINK(\"x\")", Role: auth.Admin, Via: []string{"API token of u"}, Flags: []string{flagBroad}}})
	out := w.Body.String()
	if !strings.HasPrefix(out, "kind,id,name,role,") || !strings.Contains(out, `"'=HYPERLINK(""x"")"`) || !strings.Contains(out, ",broad,") {
		t.Errorf("csv:\n%s", out)
	}
}
