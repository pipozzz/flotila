package server

// SCIM 2.0 provisioning (RFC 7643/7644), per SSO provider, at
// /api/scim/<provider>/v2. The identity provider authenticates with the
// provider's SCIM token (shown once when enabled) and manages:
//
//   - Users: the accounts linked to the provider (sso[provider] = userName)
//     or created by it. Created users get the provider's auto_create role
//     (viewer when empty); active=false disables the account (sessions and
//     tokens stop working), DELETE removes it. SCIM never changes roles.
//   - Groups: teams marked as the provider's; SCIM sets their name and
//     members, admins give them roles in projects (bindings).
//
// Resource ids are flotila's user and team names.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	scimUserSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimGroupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"
	scimListSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimErrSchema   = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatchSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
)

// scimError is a SCIM error response.
type scimError struct {
	status   int
	scimType string
	detail   string
}

func (e *scimError) Error() string { return e.detail }

func scimErr(status int, scimType, format string, a ...any) *scimError {
	return &scimError{status, scimType, fmt.Sprintf(format, a...)}
}

func writeSCIM(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	if v != nil {
		json.NewEncoder(w).Encode(v)
	}
}

func scimFail(w http.ResponseWriter, err error) {
	var se *scimError
	if !errors.As(err, &se) {
		se = &scimError{status: 500, detail: err.Error()}
	}
	body := map[string]any{"schemas": []string{scimErrSchema}, "status": strconv.Itoa(se.status), "detail": se.detail}
	if se.scimType != "" {
		body["scimType"] = se.scimType
	}
	writeSCIM(w, se.status, body)
}

// putSCIMToken: POST /api/sso/providers/{name}/scim (admin) turns SCIM on
// with a new token (shown once; an older one stops working).
func (s *Server) putSCIMToken(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetSSO(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	tok := "scim_" + randToken()
	sum := sha256.Sum256([]byte(tok))
	p.SCIMHash = hex.EncodeToString(sum[:])
	if err := s.store.PutSSO(p); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]string{"token": tok, "url": publicBase(r) + "/api/scim/" + p.Name + "/v2"})
}

// deleteSCIMToken: DELETE /api/sso/providers/{name}/scim (admin) turns
// SCIM off; the accounts and teams it made stay.
func (s *Server) deleteSCIMToken(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetSSO(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	p.SCIMHash = ""
	if err := s.store.PutSSO(p); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scimHandler authenticates the provider's SCIM client, guards writes in
// read-only mode and records them in the audit log.
func (s *Server) scimHandler(h func(http.ResponseWriter, *http.Request, *store.SSOProvider) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.store.GetSSO(r.PathValue("name"))
		tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(tok))
		if err != nil || p.SCIMHash == "" || tok == "" ||
			subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(p.SCIMHash)) != 1 {
			scimFail(w, scimErr(401, "", "unauthorized"))
			return
		}
		who := "scim:" + p.Name
		if r.Method != http.MethodGet {
			if err := s.writable(); err != nil {
				w.Header().Set("Retry-After", "30")
				scimFail(w, scimErr(503, "", "%v", err))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			slog.Info("audit", "user", who, "via", "scim", "method", r.Method, "path", r.URL.Path)
		}
		sw := &statusWriter{ResponseWriter: w}
		if err := h(sw, r, p); err != nil {
			scimFail(sw, err)
		}
		if r.Method != http.MethodGet {
			s.audit(who, r.Method, r, sw.code, "via scim")
		}
	}
}

// ---- filters and paging ----

var scimFilterRe = regexp.MustCompile(`(?i)^\s*([a-z][a-z0-9.]*)\s+eq\s+"((?:[^"\\]|\\.)*)"\s*$`)

// scimFilter parses `attr eq "value"` (the one form identity providers
// use); "" = no filter.
func scimFilter(r *http.Request) (attr, value string, err error) {
	f := r.URL.Query().Get("filter")
	if f == "" {
		return "", "", nil
	}
	m := scimFilterRe.FindStringSubmatch(f)
	if m == nil {
		return "", "", scimErr(400, "invalidFilter", "only `attribute eq \"value\"` filters are supported")
	}
	v, err := strconv.Unquote(`"` + m[2] + `"`)
	if err != nil {
		return "", "", scimErr(400, "invalidFilter", "bad filter value")
	}
	return strings.ToLower(m[1]), v, nil
}

func scimList[T any](w http.ResponseWriter, r *http.Request, all []T) error {
	start, _ := strconv.Atoi(r.URL.Query().Get("startIndex"))
	start = max(start, 1)
	count := len(all)
	if c := r.URL.Query().Get("count"); c != "" {
		count, _ = strconv.Atoi(c)
		count = max(count, 0)
	}
	page := []T{}
	if start-1 < len(all) {
		page = all[start-1 : min(len(all), start-1+count)]
	}
	writeSCIM(w, 200, map[string]any{"schemas": []string{scimListSchema}, "totalResults": len(all),
		"startIndex": start, "itemsPerPage": len(page), "Resources": page})
	return nil
}

// scimBool reads true/false, also as "True"/"False" strings (Entra ID).
func scimBool(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		x, err := strconv.ParseBool(strings.ToLower(b))
		return x, err == nil
	}
	return false, false
}

func scimString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// ---- users ----

type scimRef struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
}

type scimUser struct {
	Schemas    []string          `json:"schemas"`
	ID         string            `json:"id"`
	ExternalID string            `json:"externalId,omitempty"`
	UserName   string            `json:"userName"`
	Active     bool              `json:"active"`
	Emails     []map[string]any  `json:"emails,omitempty"`
	Groups     []scimRef         `json:"groups"`
	Meta       map[string]string `json:"meta"`
}

// scimUserOf says whether the provider's SCIM client manages u.
func scimUserOf(p *store.SSOProvider, u *auth.User) bool {
	return u.SCIM == p.Name || u.SSO[p.Name] != ""
}

func (s *Server) scimUserView(r *http.Request, p *store.SSOProvider, u *auth.User, teams []auth.Team) scimUser {
	v := scimUser{Schemas: []string{scimUserSchema}, ID: u.Name, ExternalID: u.SCIMExternal, UserName: u.SSO[p.Name],
		Active: !u.Disabled, Groups: []scimRef{},
		Meta: map[string]string{"resourceType": "User", "created": u.Created.Format(time.RFC3339),
			"location": publicBase(r) + "/api/scim/" + p.Name + "/v2/Users/" + u.Name}}
	if strings.Contains(v.UserName, "@") {
		v.Emails = []map[string]any{{"value": v.UserName, "primary": true}}
	}
	for _, t := range teams {
		if t.SCIM == p.Name && slices.Contains(t.Members, u.Name) {
			v.Groups = append(v.Groups, scimRef{Value: t.Name, Display: cmp0(t.Description, t.Name)})
		}
	}
	return v
}

func cmp0(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Server) scimListUsers(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	attr, val, err := scimFilter(r)
	if err != nil {
		return err
	}
	us, err := s.store.ListUsers()
	if err != nil {
		return err
	}
	teams, _ := s.store.ListTeams()
	out := []scimUser{}
	for _, u := range us {
		if !scimUserOf(p, u) {
			continue
		}
		switch attr {
		case "":
		case "username":
			if !strings.EqualFold(u.SSO[p.Name], val) {
				continue
			}
		case "externalid":
			if u.SCIMExternal != val {
				continue
			}
		case "id":
			if u.Name != val {
				continue
			}
		default:
			return scimErr(400, "invalidFilter", "filter on userName, externalId or id")
		}
		out = append(out, s.scimUserView(r, p, u, teams))
	}
	return scimList(w, r, out)
}

func (s *Server) scimFindUser(p *store.SSOProvider, id string) (*auth.User, error) {
	u, err := s.store.GetUser(id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !scimUserOf(p, u)) {
		return nil, scimErr(404, "", "user %q not found", id)
	}
	return u, err
}

func (s *Server) scimGetUser(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	u, err := s.scimFindUser(p, r.PathValue("id"))
	if err != nil {
		return err
	}
	teams, _ := s.store.ListTeams()
	writeSCIM(w, 200, s.scimUserView(r, p, u, teams))
	return nil
}

// scimApplyUser sets the attributes SCIM may change on u.
func (s *Server) scimApplyUser(p *store.SSOProvider, u *auth.User, attrs map[string]any) error {
	for k, v := range attrs {
		switch strings.ToLower(k) {
		case "username":
			key := strings.ToLower(scimString(v))
			if key == "" || len(key) > 200 {
				return scimErr(400, "invalidValue", "userName is required")
			}
			if key != u.SSO[p.Name] {
				if err := s.ssoKeyFree(u.Name, p.Name, key); err != nil {
					return scimErr(409, "uniqueness", "%v", err)
				}
				if u.SSO == nil {
					u.SSO = map[string]string{}
				}
				u.SSO[p.Name] = key
				delete(u.SSOSubject, p.Name) // pinned again at the next sign-in
			}
		case "externalid":
			u.SCIMExternal = scimString(v)
		case "active":
			b, ok := scimBool(v)
			if !ok {
				return scimErr(400, "invalidValue", "active: true or false")
			}
			if u.Disabled == b {
				u.Disabled = !b
				u.Gen++ // ends the sessions
			}
		}
	}
	return nil
}

func (s *Server) scimCreateUser(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return scimErr(400, "invalidSyntax", "%v", err)
	}
	key := strings.ToLower(scimString(in["userName"]))
	if key == "" {
		return scimErr(400, "invalidValue", "userName is required")
	}
	ssoUserMu.Lock()
	defer ssoUserMu.Unlock()
	us, err := s.store.ListUsers()
	if err != nil {
		return err
	}
	for _, u := range us {
		if strings.EqualFold(u.SSO[p.Name], key) {
			return scimErr(409, "uniqueness", "user %s exists (id %s)", key, u.Name)
		}
	}
	role := auth.Role(cmp0(p.AutoCreate, string(auth.Viewer)))
	u := &auth.User{Name: freeUsername(us, usernameFrom(key)), Role: role, Created: time.Now().UTC(), SCIM: p.Name}
	if err := s.scimApplyUser(p, u, in); err != nil {
		return err
	}
	if err := s.store.PutUser(u); err != nil {
		return err
	}
	slog.Info("audit", "user", u.Name, "via", "scim:"+p.Name, "method", "CREATE-USER", "role", u.Role, "who", key)
	teams, _ := s.store.ListTeams()
	v := s.scimUserView(r, p, u, teams)
	w.Header().Set("Location", v.Meta["location"])
	writeSCIM(w, 201, v)
	return nil
}

func (s *Server) scimReplaceUser(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return scimErr(400, "invalidSyntax", "%v", err)
	}
	if _, ok := in["active"]; !ok {
		in["active"] = true // PUT replaces: absent = the default
	}
	return s.scimUpdateUser(w, r, p, func(u *auth.User) error { return s.scimApplyUser(p, u, in) })
}

// scimPatchOp is one operation of a PATCH.
type scimPatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

func readPatch(r *http.Request) ([]scimPatchOp, error) {
	var in struct {
		Operations []scimPatchOp `json:"Operations"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, scimErr(400, "invalidSyntax", "%v", err)
	}
	for i := range in.Operations {
		in.Operations[i].Op = strings.ToLower(in.Operations[i].Op)
	}
	return in.Operations, nil
}

func (s *Server) scimPatchUser(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	ops, err := readPatch(r)
	if err != nil {
		return err
	}
	return s.scimUpdateUser(w, r, p, func(u *auth.User) error {
		for _, op := range ops {
			if op.Op != "add" && op.Op != "replace" {
				continue // remove: nothing SCIM sets can be removed
			}
			attrs := map[string]any{}
			if op.Path == "" {
				if err := json.Unmarshal(op.Value, &attrs); err != nil {
					return scimErr(400, "invalidValue", "%v", err)
				}
			} else {
				var v any
				if err := json.Unmarshal(op.Value, &v); err != nil {
					return scimErr(400, "invalidValue", "%v", err)
				}
				attrs[op.Path] = v
			}
			if err := s.scimApplyUser(p, u, attrs); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Server) scimUpdateUser(w http.ResponseWriter, r *http.Request, p *store.SSOProvider, fn func(*auth.User) error) error {
	ssoUserMu.Lock()
	defer ssoUserMu.Unlock()
	u, err := s.scimFindUser(p, r.PathValue("id"))
	if err != nil {
		return err
	}
	wasAdmin := u.Role == auth.Admin && !u.Disabled
	if err := fn(u); err != nil {
		return err
	}
	if wasAdmin && u.Disabled {
		if err := s.scimKeepAnAdmin(u.Name); err != nil {
			return err
		}
	}
	u.SCIM = p.Name
	if err := s.store.PutUser(u); err != nil {
		return err
	}
	teams, _ := s.store.ListTeams()
	writeSCIM(w, 200, s.scimUserView(r, p, u, teams))
	return nil
}

func (s *Server) scimDeleteUser(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	ssoUserMu.Lock()
	defer ssoUserMu.Unlock()
	u, err := s.scimFindUser(p, r.PathValue("id"))
	if err != nil {
		return err
	}
	if u.Role == auth.Admin && !u.Disabled {
		if err := s.scimKeepAnAdmin(u.Name); err != nil {
			return err
		}
	}
	if err := s.store.DeleteUser(u.Name); err != nil {
		return err
	}
	if err := s.dropMember(u.Name); err != nil {
		slog.Warn("scim: user not removed from teams", "user", u.Name, "err", err)
	}
	writeSCIM(w, 204, nil)
	return nil
}

// scimKeepAnAdmin refuses to disable or delete name, an enabled admin,
// when no other enabled admin would be left: an identity provider must not
// lock everyone out of flotila (the root token stays break glass).
func (s *Server) scimKeepAnAdmin(name string) error {
	us, err := s.store.ListUsers()
	if err != nil {
		return err
	}
	for _, o := range us {
		if o.Name != name && o.Role == auth.Admin && !o.Disabled {
			return nil
		}
	}
	slog.Warn("scim: refused to disable or delete the last enabled admin", "user", name)
	return scimErr(409, "mutability", "%s is the last enabled admin: make another admin first", name)
}

// freeUsername returns base, or base-2, base-3… when taken or reserved.
func freeUsername(us []*auth.User, base string) string {
	name := base
	for i := 2; ; i++ {
		if !slices.ContainsFunc(us, func(u *auth.User) bool { return u.Name == name }) && name != "root" && name != "dev" {
			return name
		}
		suffix := fmt.Sprintf("-%d", i)
		name = base[:min(len(base), 31-len(suffix))] + suffix
	}
}

// ---- groups ----

type scimGroup struct {
	Schemas     []string          `json:"schemas"`
	ID          string            `json:"id"`
	ExternalID  string            `json:"externalId,omitempty"`
	DisplayName string            `json:"displayName"`
	Members     []scimRef         `json:"members"`
	Meta        map[string]string `json:"meta"`
}

func scimGroupView(r *http.Request, p *store.SSOProvider, t auth.Team) scimGroup {
	g := scimGroup{Schemas: []string{scimGroupSchema}, ID: t.Name, ExternalID: t.SCIMExternal, DisplayName: cmp0(t.Description, t.Name),
		Members: []scimRef{}, Meta: map[string]string{"resourceType": "Group", "location": publicBase(r) + "/api/scim/" + p.Name + "/v2/Groups/" + t.Name}}
	for _, m := range t.Members {
		g.Members = append(g.Members, scimRef{Value: m})
	}
	return g
}

func (s *Server) scimListGroups(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	attr, val, err := scimFilter(r)
	if err != nil {
		return err
	}
	teams, err := s.store.ListTeams()
	if err != nil {
		return err
	}
	out := []scimGroup{}
	for _, t := range teams {
		if t.SCIM != p.Name {
			continue
		}
		switch attr {
		case "":
		case "displayname":
			if !strings.EqualFold(cmp0(t.Description, t.Name), val) {
				continue
			}
		case "externalid":
			if t.SCIMExternal != val {
				continue
			}
		case "id":
			if t.Name != val {
				continue
			}
		default:
			return scimErr(400, "invalidFilter", "filter on displayName, externalId or id")
		}
		out = append(out, scimGroupView(r, p, t))
	}
	return scimList(w, r, out)
}

func (s *Server) scimGetGroup(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	teams, err := s.store.ListTeams()
	if err != nil {
		return err
	}
	for _, t := range teams {
		if t.Name == r.PathValue("id") && t.SCIM == p.Name {
			writeSCIM(w, 200, scimGroupView(r, p, t))
			return nil
		}
	}
	return scimErr(404, "", "group %q not found", r.PathValue("id"))
}

// scimMembers turns [{value: id}] into the names of existing users.
// scimMembers reads a members list: users of this provider only (made by
// its SCIM or linked to it), so a provider's client cannot put accounts it
// does not manage into its teams.
func (s *Server) scimMembers(p *store.SSOProvider, raw any) ([]string, error) {
	list, _ := raw.([]any)
	var out []string
	for _, m := range list {
		obj, _ := m.(map[string]any)
		id := scimString(obj["value"])
		if u, err := s.store.GetUser(id); err != nil || !scimUserOf(p, u) {
			return nil, scimErr(400, "invalidValue", "member %q is not a user of this provider", id)
		}
		out = append(out, id)
	}
	return out, nil
}

func (s *Server) scimCreateGroup(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return scimErr(400, "invalidSyntax", "%v", err)
	}
	display := scimString(in["displayName"])
	if display == "" || len(display) > 200 {
		return scimErr(400, "invalidValue", "displayName is required")
	}
	members, err := s.scimMembers(p, in["members"])
	if err != nil {
		return err
	}
	var made auth.Team
	err = s.store.UpdateTeams(func(m map[string]auth.Team) error {
		for _, t := range m {
			if t.SCIM == p.Name && strings.EqualFold(cmp0(t.Description, t.Name), display) {
				return scimErr(409, "uniqueness", "group %q exists (id %s)", display, t.Name)
			}
		}
		if len(m) >= 200 {
			return scimErr(400, "", "%v", errTooManyTeams)
		}
		base, name := usernameFrom(display), ""
		for i := 1; ; i++ {
			name = base
			if i > 1 {
				suffix := fmt.Sprintf("-%d", i)
				name = base[:min(len(base), 31-len(suffix))] + suffix
			}
			if _, taken := m[name]; !taken {
				break
			}
		}
		made = auth.Team{Name: name, Description: display, Members: slices.Compact(slices.Sorted(slices.Values(members))),
			Bindings: []auth.Binding{}, SCIM: p.Name, SCIMExternal: scimString(in["externalId"])}
		if made.Members == nil {
			made.Members = []string{}
		}
		m[name] = made
		return nil
	})
	if err != nil {
		return err
	}
	v := scimGroupView(r, p, made)
	w.Header().Set("Location", v.Meta["location"])
	writeSCIM(w, 201, v)
	return nil
}

// scimUpdateGroup changes the provider's team id with fn.
func (s *Server) scimUpdateGroup(w http.ResponseWriter, r *http.Request, p *store.SSOProvider, fn func(*auth.Team) error) error {
	var out auth.Team
	err := s.store.UpdateTeams(func(m map[string]auth.Team) error {
		t, ok := m[r.PathValue("id")]
		if !ok || t.SCIM != p.Name {
			return scimErr(404, "", "group %q not found", r.PathValue("id"))
		}
		if err := fn(&t); err != nil {
			return err
		}
		t.Members = slices.Compact(slices.Sorted(slices.Values(t.Members)))
		if t.Members == nil {
			t.Members = []string{}
		}
		m[t.Name], out = t, t
		return nil
	})
	if err != nil {
		return err
	}
	writeSCIM(w, 200, scimGroupView(r, p, out))
	return nil
}

func (s *Server) scimApplyGroup(p *store.SSOProvider, t *auth.Team, attrs map[string]any) error {
	for k, v := range attrs {
		switch strings.ToLower(k) {
		case "displayname":
			if d := scimString(v); d != "" {
				t.Description = d
			}
		case "externalid":
			t.SCIMExternal = scimString(v)
		case "members":
			ms, err := s.scimMembers(p, v)
			if err != nil {
				return err
			}
			t.Members = ms
		}
	}
	return nil
}

func (s *Server) scimReplaceGroup(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return scimErr(400, "invalidSyntax", "%v", err)
	}
	if _, ok := in["members"]; !ok {
		in["members"] = []any{}
	}
	return s.scimUpdateGroup(w, r, p, func(t *auth.Team) error { return s.scimApplyGroup(p, t, in) })
}

// memberPathRe: members[value eq "id"] (a remove of one member).
var memberPathRe = regexp.MustCompile(`(?i)^members\[\s*value\s+eq\s+"([^"]+)"\s*\]$`)

func (s *Server) scimPatchGroup(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	ops, err := readPatch(r)
	if err != nil {
		return err
	}
	return s.scimUpdateGroup(w, r, p, func(t *auth.Team) error {
		for _, op := range ops {
			var v any
			if len(op.Value) > 0 {
				if err := json.Unmarshal(op.Value, &v); err != nil {
					return scimErr(400, "invalidValue", "%v", err)
				}
			}
			path := strings.ToLower(op.Path)
			switch {
			case op.Op == "remove" && memberPathRe.MatchString(op.Path):
				id := memberPathRe.FindStringSubmatch(op.Path)[1]
				t.Members = slices.DeleteFunc(t.Members, func(m string) bool { return m == id })
			case op.Op == "remove" && path == "members":
				if v == nil {
					t.Members = nil
					continue
				}
				list, _ := v.([]any)
				for _, x := range list {
					obj, _ := x.(map[string]any)
					id := scimString(obj["value"])
					t.Members = slices.DeleteFunc(t.Members, func(m string) bool { return m == id })
				}
			case op.Op == "add" && path == "members":
				ms, err := s.scimMembers(p, v)
				if err != nil {
					return err
				}
				t.Members = append(t.Members, ms...)
			case op.Op == "add" || op.Op == "replace":
				attrs, _ := v.(map[string]any)
				if path != "" {
					attrs = map[string]any{op.Path: v}
				}
				if err := s.scimApplyGroup(p, t, attrs); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Server) scimDeleteGroup(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	err := s.store.UpdateTeams(func(m map[string]auth.Team) error {
		t, ok := m[r.PathValue("id")]
		if !ok || t.SCIM != p.Name {
			return scimErr(404, "", "group %q not found", r.PathValue("id"))
		}
		delete(m, t.Name)
		return nil
	})
	if err != nil {
		return err
	}
	writeSCIM(w, 204, nil)
	return nil
}

// ---- discovery ----

func (s *Server) scimConfig(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	no := map[string]bool{"supported": false}
	writeSCIM(w, 200, map[string]any{
		"schemas":          []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"documentationUri": "https://flotila.dev/guide/sso#scim",
		"patch":            map[string]bool{"supported": true},
		"bulk":             map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":           map[string]any{"supported": true, "maxResults": 1000},
		"changePassword":   no, "sort": no, "etag": no,
		"authenticationSchemes": []map[string]any{{"type": "oauthbearertoken", "name": "Bearer token",
			"description": "The SCIM token from flotila's SSO settings", "primary": true}},
	})
	return nil
}

func (s *Server) scimResourceTypes(w http.ResponseWriter, r *http.Request, p *store.SSOProvider) error {
	base := "/api/scim/" + p.Name + "/v2"
	rt := func(name, schema string) map[string]any {
		return map[string]any{"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
			"id": name, "name": name, "endpoint": "/" + name + "s", "schema": schema,
			"meta": map[string]string{"resourceType": "ResourceType", "location": base + "/ResourceTypes/" + name}}
	}
	return scimList(w, r, []map[string]any{rt("User", scimUserSchema), rt("Group", scimGroupSchema)})
}

// scimRoutes registers the SCIM API.
func (s *Server) scimRoutes(mux *http.ServeMux) {
	b := "/api/scim/{name}/v2"
	for pattern, h := range map[string]func(http.ResponseWriter, *http.Request, *store.SSOProvider) error{
		"GET " + b + "/ServiceProviderConfig": s.scimConfig,
		"GET " + b + "/ResourceTypes":         s.scimResourceTypes,
		"GET " + b + "/Users":                 s.scimListUsers,
		"POST " + b + "/Users":                s.scimCreateUser,
		"GET " + b + "/Users/{id}":            s.scimGetUser,
		"PUT " + b + "/Users/{id}":            s.scimReplaceUser,
		"PATCH " + b + "/Users/{id}":          s.scimPatchUser,
		"DELETE " + b + "/Users/{id}":         s.scimDeleteUser,
		"GET " + b + "/Groups":                s.scimListGroups,
		"POST " + b + "/Groups":               s.scimCreateGroup,
		"GET " + b + "/Groups/{id}":           s.scimGetGroup,
		"PUT " + b + "/Groups/{id}":           s.scimReplaceGroup,
		"PATCH " + b + "/Groups/{id}":         s.scimPatchGroup,
		"DELETE " + b + "/Groups/{id}":        s.scimDeleteGroup,
	} {
		mux.HandleFunc(pattern, s.scimHandler(h))
	}
}
