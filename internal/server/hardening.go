package server

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Hardening settings (admin, GET/PUT /api/hardening):
//
//   - the root token's mode (flotila/hardening, item root_token): "full"
//     (the default: FLOTILA_TOKEN is an admin like any other) or
//     "break_glass": while an enabled admin user exists, a request with the
//     root token must say why in X-Flotila-Break-Glass (a websocket: the
//     subprotocol breakglass.<base64url>), else 401 break_glass_required;
//     each use is a root_token_used event and notification (at most one a
//     minute per address and reason on a replica) and every write names the
//     reason in the audit log. Without an enabled admin user the token works
//     as before, so the cluster can always be recovered.
//   - the admin allowlist (the edge variable's item ADMIN_ALLOW, which
//     bootstrap.sh --admin-allow writes too): CIDRs, or "private_ranges",
//     that the edge requires on flotila's own route except the paths that
//     carry their own secret (hooks, pings, badges, status pages, calendar
//     feeds, acknowledgement links, SCIM). Saving a list that leaves out the
//     caller's own address needs confirm (409 admin_lockout otherwise).
//     The edge enforces it once its job file reads the item (edge_enforces).

const (
	hardeningPath     = "flotila/hardening"
	hardeningTTL      = 30 * time.Second
	rootFull          = "full"
	rootBreakGlass    = "break_glass"
	breakGlassHeader  = "X-Flotila-Break-Glass"
	breakGlassProto   = "breakglass."
	breakGlassMaxLen  = 200
	adminAllowItem    = "ADMIN_ALLOW"
	adminAllowPrivate = "private_ranges"
	rootUseEvery      = time.Minute
)

// adminOpenPaths: flotila's routes that stay reachable from anywhere under
// an admin allowlist (each checks a secret of its own). The edge template
// lists the same prefixes (deploy/jobs/edge.nomad.hcl, TestEdgeAdminAllow).
var adminOpenPaths = []string{"/hooks/*", "/ping/*", "/badge/*", "/status/*", "/oncall/ical/*", "/ack/*", "/api/scim/*", "/api/sentry/*", "/healthz"}

type hardeningCache struct {
	mu     sync.Mutex
	at     time.Time
	known  bool
	mode   string
	admins int
	// rootUse: when this replica last reported a root token use, by
	// address and reason.
	rootUse sync.Map
}

// rootPolicy is the root token's mode and the number of enabled admin
// users, cached hardeningTTL per replica. Unread (Nomad down before the
// first read): break glass, so a stale replica never loosens it.
func (s *Server) rootPolicy() (mode string, admins int) {
	if s.store == nil {
		return rootFull, 0 // a server without state (unit tests)
	}
	c := &s.hard
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known && time.Since(c.at) < hardeningTTL {
		return c.mode, c.admins
	}
	m, n, err := s.readRootPolicy()
	c.at = time.Now()
	if err != nil {
		slog.Warn("hardening: settings not read", "err", err)
		if !c.known {
			return rootBreakGlass, 1
		}
		return c.mode, c.admins
	}
	c.mode, c.admins, c.known = m, n, true
	return m, n
}

func (s *Server) readRootPolicy() (string, int, error) {
	v, err := s.store.GetVar("default", hardeningPath)
	if err != nil {
		return "", 0, err
	}
	mode := rootFull
	if v["root_token"] == rootBreakGlass {
		mode = rootBreakGlass
	}
	n, err := s.enabledAdmins()
	return mode, n, err
}

// enabledAdmins counts the admin users who can sign in.
func (s *Server) enabledAdmins() (int, error) {
	us, err := s.store.ListUsers()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, u := range us {
		if u.Role == auth.Admin && !u.Disabled {
			n++
		}
	}
	return n, nil
}

// breakGlassRequired: the root token without a reason while it is
// restricted (401 with code break_glass_required).
type breakGlassRequired struct{ msg string }

func (e breakGlassRequired) Error() string { return e.msg }

// breakGlassReason reads the reason a root token request gives.
func breakGlassReason(r *http.Request) (string, error) {
	v := r.Header.Get(breakGlassHeader)
	if v == "" && isWebsocket(r) {
		for _, p := range strings.Split(r.Header.Get("Sec-Websocket-Protocol"), ",") {
			if enc, ok := strings.CutPrefix(strings.TrimSpace(p), breakGlassProto); ok {
				b, err := base64.RawURLEncoding.DecodeString(enc)
				if err != nil {
					return "", breakGlassRequired{"break-glass reason: not base64url"}
				}
				v = string(b)
			}
		}
	}
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return "", breakGlassRequired{"the root token is for break-glass use only: sign in as a user, or give a reason in " + breakGlassHeader + " (the CLI: FLOTILA_BREAK_GLASS=<reason>)"}
	case !utf8.ValidString(v):
		return "", breakGlassRequired{"break-glass reason: not UTF-8 (a browser sends plain ASCII only)"}
	case strings.ContainsFunc(v, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }):
		// Control and format characters (bidi overrides, zero-width
		// characters) would disguise the reason in logs and notifications.
		return "", breakGlassRequired{"break-glass reason: control or invisible formatting characters are not allowed"}
	case utf8.RuneCountInString(v) < 3 || utf8.RuneCountInString(v) > breakGlassMaxLen:
		return "", breakGlassRequired{fmt.Sprintf("break-glass reason: 3-%d characters", breakGlassMaxLen)}
	}
	return v, nil
}

// rootIdentity is the identity of a request with the root token, or the
// refusal while it is restricted to break-glass use.
func (s *Server) rootIdentity(r *http.Request) (identity, error) {
	id := identity{Name: "root", Role: auth.Admin, Via: "root", base: auth.Admin, baseAll: true}
	mode, admins := s.rootPolicy()
	if mode != rootBreakGlass || admins == 0 {
		return id, nil
	}
	reason, err := breakGlassReason(r)
	if err != nil {
		return identity{}, err
	}
	id.breakGlass = reason
	s.rootUsed(r, reason, time.Now())
	return id, nil
}

// rootUsed reports a break-glass use of the root token: an event and a
// notification, at most one a minute per address and reason on a replica
// (a browser session makes many requests); writes are in the audit log
// one by one anyway.
func (s *Server) rootUsed(r *http.Request, reason string, now time.Time) {
	addr := s.requestAddr(r)
	from := addr.String()
	if !addr.IsValid() {
		from = "an unknown address"
	}
	key := from + "\x00" + reason
	if last, ok := s.hard.rootUse.Load(key); ok && now.Sub(last.(time.Time)) < rootUseEvery {
		return
	}
	s.hard.rootUse.Store(key, now)
	// Forget what no longer limits anything (the map would otherwise grow
	// with every address and reason).
	s.hard.rootUse.Range(func(k, v any) bool {
		if now.Sub(v.(time.Time)) >= rootUseEvery {
			s.hard.rootUse.Delete(k)
		}
		return true
	})
	slog.Warn("audit", "user", "root", "method", "BREAK-GLASS", "ip", from, "path", r.URL.Path, "reason", reason)
	s.authEvent(event{Key: "root/" + now.Format(time.RFC3339Nano), Event: "root_token_used", Name: "root", Time: now,
		Detail: fmt.Sprintf("the root token was used from %s (%s %s): %s", from, r.Method, r.URL.Path, reason)}, false)
}

// ---------- admin allowlist ----------

// normalizeAdminAllow checks the admin allowlist: "private" (or
// private_ranges) alone, or up to maxAllowIPs addresses and CIDRs.
// It returns the edge item's value ("" = no restriction).
func normalizeAdminAllow(in []string) ([]string, string, error) {
	var all []string
	for _, v := range in {
		all = append(all, fields(v)...)
	}
	if len(all) == 0 {
		return []string{}, "", nil
	}
	if slices.ContainsFunc(all, isPrivateWord) {
		if len(all) != 1 {
			return nil, "", errors.New(`admin_allow: "private" stands alone (it already covers every private range)`)
		}
		return []string{"private"}, adminAllowPrivate, nil
	}
	list, err := normalizeAllowIPs(all)
	if err != nil {
		return nil, "", errors.New("admin_allow" + strings.TrimPrefix(err.Error(), "allow_ips"))
	}
	for _, p := range list {
		if strings.HasSuffix(p, "/0") {
			return nil, "", fmt.Errorf("admin_allow: %s is every address; an empty list means no restriction", p)
		}
	}
	return list, strings.Join(list, " "), nil
}

func isPrivateWord(v string) bool { return v == "private" || v == adminAllowPrivate }

// adminAllowView is the edge item as the API shows it.
func adminAllowView(item string) []string {
	f := fields(item)
	if len(f) == 1 && isPrivateWord(f[0]) {
		return []string{"private"}
	}
	if f == nil {
		return []string{}
	}
	return f
}

// adminAllowed: the address may reach the admin UI under the list.
func adminAllowed(list []string, a netip.Addr) bool {
	if len(list) == 0 {
		return true
	}
	if len(list) == 1 && list[0] == "private" {
		a = a.Unmap()
		return a.IsValid() && (a.IsPrivate() || a.IsLoopback())
	}
	return allowedFrom(list, a)
}

// ---------- API ----------

type hardeningView struct {
	RootToken string `json:"root_token"`
	// RootTokenRestricted: break glass is in force (it needs an enabled
	// admin user).
	RootTokenRestricted bool     `json:"root_token_restricted"`
	Admins              int      `json:"admins"`
	AdminAllow          []string `json:"admin_allow"`
	// AdminDomain: the domain flotila's job routes through the edge ("":
	// not exposed there).
	AdminDomain string `json:"admin_domain"`
	// EdgeEnforces: the edge job's template reads ADMIN_ALLOW (nil: no
	// edge job).
	EdgeEnforces *bool  `json:"edge_enforces"`
	YourAddress  string `json:"your_address"`
	Dev          bool   `json:"dev"`
	// OpenPaths: what stays reachable from anywhere under the allowlist.
	OpenPaths []string `json:"open_paths"`
	// OutboundPrivate: the kinds of outbound requests allowed to reach
	// private networks (outbound.go); OutboundClasses: every such kind.
	OutboundPrivate []string `json:"outbound_private"`
	OutboundClasses []string `json:"outbound_classes"`
	// PublicShares: share links may be opened without a sign-in
	// (shares.go; off by default).
	PublicShares bool `json:"public_shares"`
}

func (s *Server) hardeningState(r *http.Request) (hardeningView, error) {
	mode, admins, err := s.readRootPolicy()
	if err != nil {
		return hardeningView{}, err
	}
	item, err := s.store.EdgeVarItem(adminAllowItem)
	if err != nil {
		return hardeningView{}, err
	}
	outPriv, err := s.readOutbound()
	if err != nil {
		return hardeningView{}, err
	}
	hv, err := s.store.GetVar("default", hardeningPath)
	if err != nil {
		return hardeningView{}, err
	}
	v := hardeningView{PublicShares: hv[publicSharesItem] == "true", RootToken: mode, RootTokenRestricted: mode == rootBreakGlass && admins > 0, Admins: admins,
		AdminAllow: adminAllowView(item), Dev: s.dev, OpenPaths: adminOpenPaths,
		OutboundPrivate: outPriv, OutboundClasses: outboundClasses}
	if a := s.requestAddr(r); a.IsValid() {
		v.YourAddress = a.String()
	}
	q := (&api.QueryOptions{AllowStale: true}).WithContext(r.Context())
	if job, _, err := s.nomad.Jobs().Info(edgeJob, q); err == nil && job != nil {
		on := false
		for _, tg := range job.TaskGroups {
			for _, t := range tg.Tasks {
				for _, tp := range t.Templates {
					if tp.EmbeddedTmpl != nil && strings.Contains(*tp.EmbeddedTmpl, adminAllowItem) {
						on = true
					}
				}
			}
		}
		v.EdgeEnforces = &on
	}
	if job, _, err := s.nomad.Jobs().Info("flotila", q); err == nil && job != nil {
		for _, tg := range job.TaskGroups {
			for _, sv := range tg.Services {
				for _, tag := range sv.Tags {
					if d, ok := strings.CutPrefix(tag, "flotila.domain="); ok {
						v.AdminDomain = d
					}
				}
			}
		}
	}
	return v, nil
}

// GET /api/hardening (admin)
func (s *Server) getHardening(w http.ResponseWriter, r *http.Request) {
	v, err := s.hardeningState(r)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

type hardeningPut struct {
	RootToken  *string   `json:"root_token"`
	AdminAllow *[]string `json:"admin_allow"`
	// OutboundPrivate: the outbound request kinds that may reach private
	// networks (outboundClasses).
	OutboundPrivate *[]string `json:"outbound_private"`
	// PublicShares: allow share links without a sign-in.
	PublicShares *bool `json:"public_shares"`
	// Confirm: save an allowlist that leaves out the caller's address.
	Confirm bool `json:"confirm"`
}

// PUT /api/hardening {"root_token","admin_allow","outbound_private","public_shares","confirm"}
// (admin; an omitted field stays as it is)
func (s *Server) putHardening(w http.ResponseWriter, r *http.Request) {
	var b hardeningPut
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	var notes []string
	if b.RootToken != nil {
		switch *b.RootToken {
		case rootFull, rootBreakGlass:
		default:
			httpErr(w, 422, errors.New(`root_token: "full" or "break_glass"`))
			return
		}
	}
	var item string
	var list []string
	if b.AdminAllow != nil {
		var err error
		if list, item, err = normalizeAdminAllow(*b.AdminAllow); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	var outPriv []string
	if b.OutboundPrivate != nil {
		var err error
		if outPriv, err = normalizeOutbound(*b.OutboundPrivate); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if b.RootToken != nil && *b.RootToken == rootBreakGlass {
		n, err := s.enabledAdmins()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if n == 0 {
			httpErr(w, 422, errors.New("root_token: break_glass needs an enabled admin user first (add one under Users and sign in with it), or the root token stays the only way in"))
			return
		}
	}
	if b.AdminAllow != nil && !b.Confirm {
		if a := s.requestAddr(r); !adminAllowed(list, a) {
			shown := a.String()
			if !a.IsValid() {
				shown = "an unknown address"
			}
			writeJSONCode(w, http.StatusConflict, map[string]any{"code": "admin_lockout",
				"error": fmt.Sprintf("admin_allow leaves out your own address (%s): you would lose the admin UI from here; add it, or send confirm to save anyway (the way back: bootstrap.sh --admin-allow off on the first node)", shown)})
			return
		}
	}
	if b.RootToken != nil {
		// Patched: the variable holds other settings (public_shares).
		if err := s.store.SetVarItems("default", hardeningPath, map[string]string{"root_token": *b.RootToken}, false); err != nil {
			httpErr(w, 500, err)
			return
		}
		s.hard.mu.Lock()
		s.hard.known = false
		s.hard.mu.Unlock()
		notes = append(notes, "root token "+*b.RootToken)
	}
	if b.AdminAllow != nil {
		if err := s.store.SetEdgeVar(adminAllowItem, item); err != nil {
			httpErr(w, 500, err)
			return
		}
		notes = append(notes, "admin allowlist "+cmp.Or(item, "off"))
	}
	if b.OutboundPrivate != nil {
		if err := s.putOutbound(outPriv); err != nil {
			httpErr(w, 500, err)
			return
		}
		notes = append(notes, "private networks for outbound "+cmp.Or(strings.Join(outPriv, " "), "none"))
	}
	if b.PublicShares != nil {
		v := "false"
		if *b.PublicShares {
			v = "true"
		}
		if err := s.store.SetVarItems("default", hardeningPath, map[string]string{publicSharesItem: v}, false); err != nil {
			httpErr(w, 500, err)
			return
		}
		s.forgetPublicShares()
		notes = append(notes, "public share links "+map[string]string{"true": "allowed", "false": "off"}[v])
	}
	if len(notes) > 0 {
		note := strings.Join(notes, ", ")
		addAuditNote(r, note)
		s.emit(store.Event{Time: time.Now().UTC(), Type: "hardening_changed", Name: "hardening", User: who(r).Name, Detail: note})
	}
	s.getHardening(w, r)
}

// SetDev marks a development control plane (FLOTILA_DEV=true): without a
// root token and users, requests act as an admin.
func (s *Server) SetDev(on bool) { s.dev = on }

// minRootToken: a shorter FLOTILA_TOKEN is only warned about (tests and
// old clusters use short ones); bootstrap.sh makes 40 characters or more.
const minRootToken = 32

// CheckStartup decides whether a control plane may start with this root
// token: without one only in development (FLOTILA_DEV=true). The warning
// ("" = none) is logged by the caller.
func CheckStartup(token, dev string) (devMode bool, warning string, err error) {
	devMode = dev == "true"
	if dev != "" && dev != "true" && dev != "false" {
		return false, "", fmt.Errorf("FLOTILA_DEV=%q: true or false", dev)
	}
	switch {
	case token == "" && !devMode:
		return false, "", errors.New("FLOTILA_TOKEN is not set: a control plane without a root token would let anyone in while it has no users. Set FLOTILA_TOKEN (bootstrap.sh and install.sh do), or FLOTILA_DEV=true for local development")
	case token == "":
		return devMode, "FLOTILA_DEV=true and no FLOTILA_TOKEN: every request is an admin until the first user exists (development only)", nil
	case strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return false, "", errors.New("FLOTILA_TOKEN has whitespace or control characters (a trailing newline from a file?)")
	case len(token) < minRootToken && !devMode:
		return devMode, fmt.Sprintf("FLOTILA_TOKEN is short (%d characters): use %d or more random characters (bootstrap.sh --rotate-token)", len(token), minRootToken), nil
	}
	return devMode, "", nil
}
