package server

// Access review per project (#711): one list of every principal that can
// touch a project (users with how they got there, teams, API tokens, CI
// trust rules, deploy hooks, pending invites, just-in-time elevations),
// flags for what a reviewer looks for (unused for 90 days, never expires,
// no second factor, admin, broad tokens, disabled, managed by SSO), a CSV
// export and a "reviewed" mark kept in flotila/access-reviews/<project>.
//
// Nothing is changed here: each row names the existing route that takes
// its access away (revoke a token, drop a binding, delete a hook, revoke
// an invite, end an elevation), which the UI calls as the reviewer, so
// the usual roles, audit and read-only guard apply.

import (
	"cmp"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// accessUnused: a principal not used for this long is flagged unused_90d.
const accessUnused = 90 * 24 * time.Hour

// Access review flags.
const (
	flagUnused       = "unused_90d"
	flagNeverExpires = "never_expires"
	flagNo2FA        = "no_2fa"
	flagAdmin        = "admin"
	flagBroad        = "broad"
	flagDisabled     = "disabled"
	flagSSO          = "sso_managed"
	flagExpired      = "expired"
)

var accessFlags = []string{flagAdmin, flagUnused, flagNeverExpires, flagNo2FA, flagBroad, flagDisabled, flagSSO, flagExpired}

// accessRow is one principal with access to the project.
type accessRow struct {
	// Kind: user, team, token, ci_trust, deploy_hook, invite, elevation.
	Kind string `json:"kind"`
	// ID is unique within the kind (a token's "<user>/<id>").
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Role auth.Role `json:"role"` // in the project
	// Via: how the access comes about ("account role", "binding",
	// "team ops", "sso okta: group devs", "elevation until …").
	Via      []string  `json:"via"`
	Owner    string    `json:"owner,omitempty"` // a token's user; who made a hook, rule or invite
	App      string    `json:"app,omitempty"`   // deploy hooks
	Members  []string  `json:"members,omitempty"`
	Teams    []string  `json:"teams,omitempty"`
	Projects []string  `json:"projects,omitempty"` // a token's or invite's project limit
	Scopes   []string  `json:"scopes,omitempty"`
	AllowIPs []string  `json:"allow_ips,omitempty"`
	Created  time.Time `json:"created,omitzero"`
	Expires  time.Time `json:"expires,omitzero"`
	LastUsed time.Time `json:"last_used,omitzero"`
	Detail   string    `json:"detail,omitempty"`
	Flags    []string  `json:"flags"`
	// Revoke: the request that takes this access away, when the caller
	// may send it.
	Revoke *accessAction `json:"revoke,omitempty"`
}

// accessAction is a request the UI sends as is.
type accessAction struct {
	Label  string `json:"label"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Body   any    `json:"body,omitempty"`
}

// accessReview is GET /api/projects/{project}/access-review.
type accessReview struct {
	Project string         `json:"project"`
	Rows    []accessRow    `json:"rows"`
	Counts  map[string]int `json:"counts"` // per flag
	Kinds   map[string]int `json:"kinds"`  // per kind
	// The last attestation (nil: never reviewed), the reminder interval
	// (0: off) and whether a review is due.
	LastReview *store.AccessAttestation  `json:"last_review"`
	Reviews    []store.AccessAttestation `json:"reviews"`
	EveryDays  int                       `json:"every_days"`
	DueAt      *time.Time                `json:"due_at,omitempty"`
	Overdue    bool                      `json:"overdue"`
	Generated  time.Time                 `json:"generated"`
}

// accessInputs is everything the review is built from (read by the
// handler, given directly by tests).
type accessInputs struct {
	Users      []*auth.User
	Teams      []auth.Team
	Tokens     []store.UserToken
	CITrust    []*store.CITrust
	Hooks      []*store.DeployHook
	Invites    []*store.Invite
	Access     []*store.AccessRequest
	LastSignIn map[string]time.Time // successful sign-ins in the history
}

// accessCaller is who looks at the review: what they may revoke.
type accessCaller struct {
	Name         string
	ClusterAdmin bool // users, teams, invites, other users' tokens
	ProjectAdmin bool // CI trust rules, deploy hooks, elevations
}

// userRoleIn is a user's role in a project without just-in-time
// elevations (as identityFor computes it), and how it comes about.
func userRoleIn(u *auth.User, teams []auth.Team, project string) (auth.Role, []string, []string) {
	var role auth.Role
	var via, viaTeams []string
	if len(u.Projects) == 0 || slices.Contains(u.Projects, project) || u.Role == auth.Admin {
		role = u.Role
		if len(u.Projects) == 0 || u.Role == auth.Admin {
			via = append(via, "account role "+string(u.Role))
		} else {
			via = append(via, "account role "+string(u.Role)+" (project limit)")
		}
	}
	for _, b := range u.Bindings {
		if b.Project == project {
			role = auth.Max(role, b.Role)
			via = append(via, "binding "+string(b.Role))
		}
	}
	for _, prov := range slices.Sorted(maps.Keys(u.SSOGroups)) {
		g := u.SSOGroups[prov]
		if g == nil {
			continue
		}
		for _, b := range g.Bindings {
			if b.Project == project {
				role = auth.Max(role, b.Role)
				v := "sso " + prov + " " + string(b.Role)
				if len(g.Groups) > 0 {
					v += " (groups " + strings.Join(g.Groups, ", ") + ")"
				}
				via = append(via, v)
			}
		}
	}
	for _, t := range teams {
		if !slices.Contains(t.Members, u.Name) {
			continue
		}
		for _, b := range t.Bindings {
			if b.Project == project {
				role = auth.Max(role, b.Role)
				via = append(via, "team "+t.Name+" "+string(b.Role))
				viaTeams = append(viaTeams, t.Name)
			}
		}
	}
	return role, via, viaTeams
}

// tokenRoleIn: what a token of a user with role userRole may do in the
// project ("" = nothing).
func tokenRoleIn(t auth.Token, userRole auth.Role, project string) auth.Role {
	if userRole == "" || (len(t.Projects) > 0 && !slices.Contains(t.Projects, project)) {
		return ""
	}
	if t.Role != "" {
		return auth.Min(userRole, t.Role)
	}
	return userRole
}

func unusedSince(last time.Time, now time.Time) bool {
	return !last.IsZero() && now.Sub(last) >= accessUnused
}

// hookInProject: a deploy hook's app belongs to the project (IDs are
// <project>--<env>--<name>; older apps are named alone, appProject
// answers for those).
func hookInProject(h *store.DeployHook, project string, appProject map[string]string) bool {
	if p, _, ok := strings.Cut(h.App, app.Sep); ok {
		return p == project
	}
	return appProject[h.App] == project
}

// buildAccessReview lists who has access to the project, flagged.
func buildAccessReview(project string, in accessInputs, appProject map[string]string, c accessCaller, now time.Time) []accessRow {
	rows := []accessRow{}
	users := map[string]*auth.User{}
	userRoles := map[string]auth.Role{}
	tokenUse := map[string]time.Time{} // a user's newest token use counts as activity
	for _, t := range in.Tokens {
		if t.LastUsed.After(tokenUse[t.User]) {
			tokenUse[t.User] = t.LastUsed
		}
	}

	for _, u := range in.Users {
		users[u.Name] = u
		role, via, viaTeams := userRoleIn(u, in.Teams, project)
		if role == "" {
			continue
		}
		userRoles[u.Name] = role
		row := accessRow{Kind: "user", ID: u.Name, Name: u.Name, Role: role, Via: via, Teams: viaTeams,
			Projects: u.Projects, Created: u.Created, LastUsed: in.LastSignIn[u.Name]}
		if role == auth.Admin {
			row.Flags = append(row.Flags, flagAdmin)
		}
		last := row.LastUsed
		if tokenUse[u.Name].After(last) {
			last = tokenUse[u.Name]
		}
		if last.IsZero() {
			last = u.Created // nothing in the history (90 days): idle since creation
		}
		if unusedSince(last, now) {
			row.Flags = append(row.Flags, flagUnused)
		}
		if u.Hash != "" && u.TOTP == "" && len(u.Passkeys) == 0 {
			row.Flags = append(row.Flags, flagNo2FA)
		}
		if u.Disabled {
			row.Flags = append(row.Flags, flagDisabled)
		}
		if u.SCIM != "" || len(u.SSO) > 0 {
			row.Flags = append(row.Flags, flagSSO)
			if u.SCIM != "" {
				row.Detail = "provisioned by SCIM (" + u.SCIM + ")"
			}
		}
		// Only a direct binding is taken away here (teams on their row,
		// the account role on the Users page, SSO by the provider).
		if c.ClusterAdmin && slices.ContainsFunc(u.Bindings, func(b auth.Binding) bool { return b.Project == project }) {
			keep := slices.DeleteFunc(slices.Clone(u.Bindings), func(b auth.Binding) bool { return b.Project == project })
			if keep == nil {
				keep = []auth.Binding{}
			}
			row.Revoke = &accessAction{Label: "Remove binding", Method: "PUT", Path: "/api/users/" + u.Name, Body: map[string]any{"bindings": keep}}
		}
		rows = append(rows, row)
	}

	for _, t := range in.Teams {
		var role auth.Role
		for _, b := range t.Bindings {
			if b.Project == project {
				role = auth.Max(role, b.Role)
			}
		}
		if role == "" {
			continue
		}
		row := accessRow{Kind: "team", ID: t.Name, Name: t.Name, Role: role, Via: []string{"binding " + string(role)}, Members: t.Members, Detail: t.Description}
		if row.Members == nil {
			row.Members = []string{}
		}
		if role == auth.Admin {
			row.Flags = append(row.Flags, flagAdmin)
		}
		if t.SCIM != "" {
			row.Flags = append(row.Flags, flagSSO)
		}
		if c.ClusterAdmin {
			team := teamView(t)
			team.Bindings = slices.DeleteFunc(slices.Clone(team.Bindings), func(b auth.Binding) bool { return b.Project == project })
			if team.Bindings == nil {
				team.Bindings = []auth.Binding{}
			}
			row.Revoke = &accessAction{Label: "Remove team binding", Method: "PUT", Path: "/api/teams/" + t.Name, Body: team}
		}
		rows = append(rows, row)
	}

	for _, t := range in.Tokens {
		role := tokenRoleIn(t.Token, userRoles[t.User], project)
		if role == "" {
			continue
		}
		row := accessRow{Kind: "token", ID: t.User + "/" + t.ID, Name: t.Name, Role: role, Owner: t.User,
			Via: []string{"API token of " + t.User}, Projects: t.Projects, Scopes: t.Scopes, AllowIPs: t.AllowIPs,
			Created: t.Created, Expires: t.ExpiresAt, LastUsed: t.LastUsed}
		if t.Role != "" {
			row.Detail = "capped at " + string(t.Role)
		}
		if role == auth.Admin {
			row.Flags = append(row.Flags, flagAdmin)
		}
		if unusedSince(t.IdleSince(), now) {
			row.Flags = append(row.Flags, flagUnused)
		}
		if t.ExpiresAt.IsZero() {
			row.Flags = append(row.Flags, flagNeverExpires)
		} else if t.Expired(now) {
			row.Flags = append(row.Flags, flagExpired)
		}
		if len(t.Projects) == 0 && len(t.Scopes) == 0 {
			row.Flags = append(row.Flags, flagBroad)
		}
		if u := users[t.User]; u != nil && u.Disabled {
			row.Flags = append(row.Flags, flagDisabled)
		}
		switch {
		case t.User == c.Name:
			row.Revoke = &accessAction{Label: "Revoke token", Method: "DELETE", Path: "/api/me/tokens/" + t.ID}
		case c.ClusterAdmin:
			row.Revoke = &accessAction{Label: "Revoke token", Method: "DELETE", Path: "/api/users/" + t.User + "/tokens/" + t.ID}
		}
		rows = append(rows, row)
	}

	for _, t := range in.CITrust {
		if t.Project != project {
			continue
		}
		row := accessRow{Kind: "ci_trust", ID: t.Name, Name: t.Name, Role: auth.Role(t.Role), Owner: t.By,
			Via: []string{"CI trust: " + t.Issuer}, Scopes: t.Scopes, AllowIPs: t.AllowIPs, Created: t.Created, LastUsed: t.LastUsed,
			Detail: fmt.Sprintf("tokens for %d minutes", t.TTL)}
		if len(t.Claims) > 0 {
			var cl []string
			for _, k := range slices.Sorted(maps.Keys(t.Claims)) {
				cl = append(cl, k+"="+t.Claims[k])
			}
			row.Detail += "; " + strings.Join(cl, ", ")
		}
		if unusedSince(cmp.Or(t.LastUsed, t.Created), now) {
			row.Flags = append(row.Flags, flagUnused)
		}
		if c.ProjectAdmin {
			row.Revoke = &accessAction{Label: "Delete rule", Method: "DELETE", Path: "/api/projects/" + project + "/ci-trust/" + t.Name}
		}
		rows = append(rows, row)
	}

	for _, h := range in.Hooks {
		if !hookInProject(h, project, appProject) {
			continue
		}
		row := accessRow{Kind: "deploy_hook", ID: h.App + "/" + h.ID, Name: h.Name, Role: auth.Deployer, Owner: h.By, App: h.App,
			Via: []string{"deploy hook of " + h.App}, Created: h.Created, LastUsed: h.LastUsed, Flags: []string{flagNeverExpires}}
		if len(h.Tags) > 0 {
			row.Detail = "tags " + strings.Join(h.Tags, ", ")
		}
		if unusedSince(cmp.Or(h.LastUsed, h.Created), now) {
			row.Flags = append(row.Flags, flagUnused)
		}
		if c.ProjectAdmin {
			row.Revoke = &accessAction{Label: "Delete hook", Method: "DELETE", Path: "/api/apps/" + h.App + "/hooks/" + h.ID}
		}
		rows = append(rows, row)
	}

	for _, inv := range in.Invites {
		if inv.Expired(now) {
			continue
		}
		var role auth.Role
		var via []string
		if inv.Role == auth.Admin || len(inv.Projects) == 0 || slices.Contains(inv.Projects, project) {
			role = inv.Role
			via = append(via, "role "+string(inv.Role))
		}
		for _, b := range inv.Bindings {
			if b.Project == project {
				role = auth.Max(role, b.Role)
				via = append(via, "binding "+string(b.Role))
			}
		}
		for _, t := range in.Teams {
			if !slices.Contains(inv.Teams, t.Name) {
				continue
			}
			for _, b := range t.Bindings {
				if b.Project == project {
					role = auth.Max(role, b.Role)
					via = append(via, "team "+t.Name+" "+string(b.Role))
				}
			}
		}
		if role == "" {
			continue
		}
		row := accessRow{Kind: "invite", ID: inv.ID, Name: cmp.Or(inv.Email, "invite "+inv.ID), Role: role, Owner: inv.By, Via: via,
			Projects: inv.Projects, Teams: inv.Teams, Created: inv.Created, Expires: inv.Expires}
		if role == auth.Admin {
			row.Flags = append(row.Flags, flagAdmin)
		}
		if c.ClusterAdmin {
			row.Revoke = &accessAction{Label: "Revoke invite", Method: "DELETE", Path: "/api/invites/" + inv.ID}
		}
		rows = append(rows, row)
	}

	for _, a := range in.Access {
		if a.Project != project || !a.Active(now) {
			continue
		}
		row := accessRow{Kind: "elevation", ID: a.ID, Name: a.User, Role: a.Role, Owner: a.DecidedBy,
			Via: []string{"just-in-time access"}, Created: a.Created, Expires: a.Until, Detail: a.Reason}
		if a.BreakGlass {
			row.Via = []string{"break glass"}
		}
		if a.Role == auth.Admin {
			row.Flags = append(row.Flags, flagAdmin)
		}
		if c.ProjectAdmin || a.User == c.Name {
			row.Revoke = &accessAction{Label: "End elevation", Method: "POST", Path: "/api/access/" + a.ID + "/revoke"}
		}
		rows = append(rows, row)
	}

	kindOrder := map[string]int{"user": 0, "team": 1, "token": 2, "ci_trust": 3, "deploy_hook": 4, "invite": 5, "elevation": 6}
	for i := range rows {
		if rows[i].Flags == nil {
			rows[i].Flags = []string{}
		}
		if rows[i].Via == nil {
			rows[i].Via = []string{}
		}
	}
	slices.SortStableFunc(rows, func(a, b accessRow) int {
		return cmp.Or(cmp.Compare(kindOrder[a.Kind], kindOrder[b.Kind]), strings.Compare(a.ID, b.ID))
	})
	return rows
}

// reviewDue: when the next review is due (nil: no reminders).
func reviewDue(r *store.AccessReviews) *time.Time {
	if r == nil || r.EveryDays <= 0 {
		return nil
	}
	from := r.Since
	if l := r.Last(); l != nil && l.At.After(from) {
		from = l.At
	}
	if from.IsZero() {
		return nil
	}
	t := from.Add(time.Duration(r.EveryDays) * 24 * time.Hour)
	return &t
}

// accessReviewInputs reads what the review needs.
func (s *Server) accessReviewInputs(project string) (accessInputs, map[string]string, error) {
	var in accessInputs
	var err error
	if in.Users, err = s.store.ListUsers(); err != nil {
		return in, nil, err
	}
	if in.Teams, err = s.store.ListTeams(); err != nil {
		return in, nil, err
	}
	if in.Tokens, err = s.store.AllTokens(); err != nil {
		return in, nil, err
	}
	if in.CITrust, err = s.store.ListCITrust(project); err != nil {
		return in, nil, err
	}
	if in.Hooks, err = s.store.DeployHooks(""); err != nil {
		return in, nil, err
	}
	if in.Invites, err = s.store.Invites(); err != nil {
		return in, nil, err
	}
	if in.Access, err = s.store.ListAccess(); err != nil {
		return in, nil, err
	}
	appProject := map[string]string{}
	for _, h := range in.Hooks {
		if _, _, ok := strings.Cut(h.App, app.Sep); !ok {
			if _, seen := appProject[h.App]; !seen {
				appProject[h.App] = ""
				if a, err := s.store.Get(h.App); err == nil {
					appProject[h.App] = a.Project
				}
			}
		}
	}
	in.LastSignIn = map[string]time.Time{}
	for _, u := range in.Users {
		if r, _, _ := userRoleIn(u, in.Teams, project); r == "" {
			continue
		}
		h, err := s.store.SignIns(u.Name)
		if err != nil || h == nil {
			continue
		}
		for _, e := range h.Entries {
			if e.Result == "ok" && e.Time.After(in.LastSignIn[u.Name]) {
				in.LastSignIn[u.Name] = e.Time
			}
		}
	}
	return in, appProject, nil
}

// review builds the whole answer for a caller.
func (s *Server) accessReviewFor(project string, id identity, now time.Time) (*accessReview, error) {
	in, appProject, err := s.accessReviewInputs(project)
	if err != nil {
		return nil, err
	}
	c := accessCaller{Name: id.Name, ClusterAdmin: id.global() == auth.Admin, ProjectAdmin: id.roleIn(project).Allows(auth.Admin)}
	rows := buildAccessReview(project, in, appProject, c, now)
	rec, err := s.store.GetAccessReviews(project)
	if err != nil {
		return nil, err
	}
	out := &accessReview{Project: project, Rows: rows, Counts: map[string]int{}, Kinds: map[string]int{},
		LastReview: rec.Last(), Reviews: rec.Reviews, EveryDays: rec.EveryDays, Generated: now.UTC()}
	for _, f := range accessFlags {
		out.Counts[f] = 0
	}
	for _, r := range rows {
		out.Kinds[r.Kind]++
		for _, f := range r.Flags {
			out.Counts[f]++
		}
	}
	if due := reviewDue(rec); due != nil {
		out.DueAt = due
		out.Overdue = !now.Before(*due)
	}
	return out, nil
}

// reviewProject reads the project of a review request (404 for one the
// caller does not see).
func (s *Server) reviewProject(w http.ResponseWriter, r *http.Request) (string, bool) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(project)) {
		httpErr(w, 404, fmt.Errorf("project %q not found", project))
		return "", false
	} else if err != nil {
		httpErr(w, 500, err)
		return "", false
	}
	return project, true
}

// GET /api/projects/{project}/access-review[?format=csv] (project admin)
func (s *Server) getAccessReview(w http.ResponseWriter, r *http.Request) {
	project, ok := s.reviewProject(w, r)
	if !ok {
		return
	}
	rev, err := s.accessReviewFor(project, who(r), time.Now())
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if r.URL.Query().Get("format") != "csv" {
		writeJSON(w, rev)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+project+`-access-review.csv"`)
	writeAccessCSV(w, rev.Rows)
}

func writeAccessCSV(w http.ResponseWriter, rows []accessRow) {
	cw := csv.NewWriter(w)
	cw.Write([]string{"kind", "id", "name", "role", "via", "owner", "app", "teams", "members", "projects", "scopes", "allow_ips", "created", "expires", "last_used", "flags", "detail"})
	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	for _, r := range rows {
		cw.Write(csvCells(r.Kind, r.ID, r.Name, string(r.Role), strings.Join(r.Via, "; "), r.Owner, r.App,
			strings.Join(r.Teams, " "), strings.Join(r.Members, " "), strings.Join(r.Projects, " "), strings.Join(r.Scopes, " "),
			strings.Join(r.AllowIPs, " "), ts(r.Created), ts(r.Expires), ts(r.LastUsed), strings.Join(r.Flags, " "), r.Detail))
	}
	cw.Flush()
}

// POST /api/projects/{project}/access-review/attest {"note"} (project
// admin): marks the project's access as reviewed now.
func (s *Server) attestAccessReview(w http.ResponseWriter, r *http.Request) {
	project, ok := s.reviewProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			httpErr(w, 400, err)
			return
		}
	}
	body.Note = strings.TrimSpace(body.Note)
	if len(body.Note) > 1000 {
		httpErr(w, 422, errors.New("note: up to 1000 characters"))
		return
	}
	now := time.Now().UTC()
	rev, err := s.accessReviewFor(project, who(r), now)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	flagged := 0
	for _, row := range rev.Rows {
		if len(row.Flags) > 0 {
			flagged++
		}
	}
	att := store.AccessAttestation{By: who(r).Name, At: now.Truncate(time.Second), Note: body.Note, Rows: len(rev.Rows), Flagged: flagged}
	rec, err := s.store.UpdateAccessReviews(project, func(a *store.AccessReviews) error {
		a.Reviews = append([]store.AccessAttestation{att}, a.Reviews...)
		return nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, fmt.Sprintf("access review: %d principals, %d flagged", att.Rows, att.Flagged))
	writeJSON(w, map[string]any{"last_review": rec.Last(), "reviews": rec.Reviews, "every_days": rec.EveryDays, "due_at": reviewDue(rec)})
}

// MaxAccessReviewDays bounds the reminder interval.
const maxAccessReviewDays = 730

// PUT /api/projects/{project}/access-review/settings {"every_days"}
// (project admin; 0 = no reminders).
func (s *Server) putAccessReviewSettings(w http.ResponseWriter, r *http.Request) {
	project, ok := s.reviewProject(w, r)
	if !ok {
		return
	}
	var body struct {
		EveryDays int `json:"every_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.EveryDays != 0 && (body.EveryDays < 7 || body.EveryDays > maxAccessReviewDays) {
		httpErr(w, 422, fmt.Errorf("every_days: 0 (off) or 7-%d", maxAccessReviewDays))
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	rec, err := s.store.UpdateAccessReviews(project, func(a *store.AccessReviews) error {
		if a.EveryDays != body.EveryDays {
			a.Since = now // the interval counts from now when no review is newer
		}
		a.EveryDays = body.EveryDays
		if a.EveryDays == 0 {
			a.Since = time.Time{}
		}
		return nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"every_days": rec.EveryDays, "due_at": reviewDue(rec)})
}

// accessReviewEvents: access_review_due when a project's review came due
// since from, and again every interval it stays overdue (keyed per due
// time, so each fires once).
func (s *Server) accessReviewEvents(from, now time.Time) []event {
	recs, err := s.store.ListAccessReviews()
	if err != nil {
		return nil
	}
	return accessReviewDueEvents(recs, from, now)
}

func accessReviewDueEvents(recs map[string]*store.AccessReviews, from, now time.Time) []event {
	var out []event
	for _, project := range slices.Sorted(maps.Keys(recs)) {
		rec := recs[project]
		due := reviewDue(rec)
		if due == nil {
			continue
		}
		every := time.Duration(rec.EveryDays) * 24 * time.Hour
		// The newest due point (the first, or one interval after another)
		// at or before now.
		t := *due
		if now.Before(t) {
			continue
		}
		t = t.Add(now.Sub(t) / every * every)
		if t.Before(from) {
			continue
		}
		detail := fmt.Sprintf("access review due (every %d days): never reviewed", rec.EveryDays)
		if l := rec.Last(); l != nil {
			detail = fmt.Sprintf("access review due (every %d days): last reviewed %s by %s", rec.EveryDays, l.At.UTC().Format("2006-01-02"), l.By)
		}
		out = append(out, event{Key: fmt.Sprintf("access-review/%s/%d", project, t.Unix()), Event: "access_review_due",
			Name: project, Project: project, Time: t, Detail: detail})
	}
	return out
}
