package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/auth"
)

// MCP (Model Context Protocol) for AI agents: POST /api/mcp, the
// streamable HTTP transport answering with plain JSON (no server-sent
// stream, no session). Each tool is a request to the API's own routes with
// the caller's credentials, so need(...) applies the token's role, project
// scope, the read-only guard and the audit log exactly as for any client.

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

// mcpCtx marks requests made by tools (the audit says "via …+mcp").
type mcpCtx struct{}

const mcpMaxText = 64 << 10

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// mcpCall is one tools/call: the caller's request, to copy credentials from.
type mcpCall struct {
	s *Server
	r *http.Request
}

// api sends a request through the API's routes as the caller. The answer
// is decoded JSON, or text for non-JSON answers (logs).
func (c *mcpCall) api(method, path string, body any) (any, error) {
	var rd io.Reader = http.NoBody
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	ctx := context.WithValue(context.WithoutCancel(c.r.Context()), mcpCtx{}, true)
	req := httptest.NewRequestWithContext(ctx, method, path, rd)
	req.Host = c.r.Host
	req.RemoteAddr = c.r.RemoteAddr
	// The break-glass reason too: a root token restricted to break-glass
	// use needs it on every request (hardening.go).
	for _, h := range []string{"Authorization", "Cookie", "Origin", "X-Forwarded-For", "X-Forwarded-Proto", breakGlassHeader, sessionReasonHeader} {
		if v := c.r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c.s.mux.ServeHTTP(rec, req)
	raw := rec.Body.Bytes()
	if rec.Code >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return nil, fmt.Errorf("HTTP %d: %s", rec.Code, e.Error)
		}
		return nil, fmt.Errorf("HTTP %d: %s", rec.Code, strings.TrimSpace(string(raw)))
	}
	if rec.Code == http.StatusNoContent {
		return nil, nil
	}
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return string(raw), nil
}

type mcpTool struct {
	Name        string
	Title       string
	Description string
	Props       map[string]any // JSON schema properties
	Required    []string
	Role        auth.Role // who sees it in tools/list (the route checks again)
	ReadOnly    bool
	Destructive bool
	Run         func(c *mcpCall, a mcpArgs) (any, error)
}

func (t *mcpTool) view() map[string]any {
	props := t.Props
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(t.Required) > 0 {
		schema["required"] = t.Required
	}
	return map[string]any{"name": t.Name, "title": t.Title, "description": t.Description, "inputSchema": schema,
		"annotations": map[string]any{"title": t.Title, "readOnlyHint": t.ReadOnly, "destructiveHint": t.Destructive,
			"idempotentHint": t.ReadOnly, "openWorldHint": false}}
}

// mcpArgs are a call's arguments.
type mcpArgs map[string]any

func (a mcpArgs) str(k string) string {
	s, _ := a[k].(string)
	return strings.TrimSpace(s)
}

func (a mcpArgs) num(k string, def, lo, hi int) int {
	f, ok := a[k].(float64)
	if !ok {
		return def
	}
	return min(max(int(f), lo), hi)
}

func (a mcpArgs) need(keys ...string) error {
	for _, k := range keys {
		if a.str(k) == "" {
			return fmt.Errorf("%q is required", k)
		}
	}
	return nil
}

var (
	pStr  = func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	pInt  = func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	pApp  = pStr("app ID: <project>--<environment>--<name> (list_apps shows them)")
	appEP = func(id string, rest ...string) string {
		return "/api/apps/" + url.PathEscape(id) + strings.Join(rest, "")
	}
)

// filterList keeps the items of a JSON list whose fields match.
func filterList(v any, match map[string]string) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	out := []any{}
	for _, it := range list {
		m, _ := it.(map[string]any)
		keep := true
		for k, want := range match {
			if want != "" && fmt.Sprint(m[k]) != want {
				keep = false
			}
		}
		if keep {
			out = append(out, it)
		}
	}
	return out
}

var mcpTools = []*mcpTool{
	{Name: "whoami", Title: "Who am I", ReadOnly: true, Role: auth.Viewer,
		Description: "The user this token belongs to, its role (viewer, deployer, admin) and the projects it is limited to.",
		Run:         func(c *mcpCall, _ mcpArgs) (any, error) { return c.api("GET", "/api/me", nil) }},
	{Name: "search", Title: "Search", ReadOnly: true, Role: auth.Viewer,
		Description: "Find projects, environments, apps, services, domains, databases, status pages, uptime checks (and for admins users and teams) by name, and the text of app and database notes (type note); best matches first (exact, prefix, word start, anywhere). Each result has its type, ID, project and the UI page.",
		Props:       map[string]any{"query": pStr("text to look for, 1-100 characters, e.g. a name or a domain"), "limit": map[string]any{"type": "integer", "description": "at most this many results (default 20, at most 50)"}},
		Required:    []string{"query"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("query"); err != nil {
				return nil, err
			}
			q := url.Values{"q": {a.str("query")}, "limit": {strconv.Itoa(a.num("limit", searchDefaultLimit, 1, searchMaxLimit))}}
			return c.api("GET", "/api/search?"+q.Encode(), nil)
		}},
	{Name: "inspect_image", Title: "Inspect an image", ReadOnly: true, Role: auth.Deployer,
		Description: "Read an image's config from its registry with the cluster's credentials: exposed ports, volumes, user, working directory, entrypoint and command, env names (never values), HEALTHCHECK, OCI labels, platforms, and hints for an app (the port, volumes to add, the uid, a health check path). Use it before creating an app from an image.",
		Props:       map[string]any{"image": pStr("image reference, e.g. ghost:5 or ghcr.io/org/app:1.2"), "project": pStr("the project the app is for (optional; images of the build registry need it)")},
		Required:    []string{"image"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("image"); err != nil {
				return nil, err
			}
			q := url.Values{"image": {a.str("image")}}
			if p := a.str("project"); p != "" {
				q.Set("project", p)
			}
			return c.api("GET", "/api/images/inspect?"+q.Encode(), nil)
		}},
	{Name: "list_projects", Title: "List projects", ReadOnly: true, Role: auth.Viewer,
		Description: "Projects with their environments and the number of apps and databases in each.",
		Run:         func(c *mcpCall, _ mcpArgs) (any, error) { return c.api("GET", "/api/projects", nil) }},
	{Name: "list_apps", Title: "List apps", ReadOnly: true, Role: auth.Viewer,
		Description: "Apps with their ID, image, domains, status and services (running/desired instances).",
		Props:       map[string]any{"project": pStr("only this project"), "environment": pStr("only this environment")},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			v, err := c.api("GET", "/api/apps", nil)
			return filterList(v, map[string]string{"project": a.str("project"), "environment": a.str("environment")}), err
		}},
	{Name: "get_app", Title: "Get an app", ReadOnly: true, Role: auth.Viewer,
		Description: "An app's full definition (services, domains, resources, source) and its env variable names. Env values are never returned.",
		Props:       map[string]any{"app": pApp}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			return c.api("GET", appEP(a.str("app")), nil)
		}},
	{Name: "app_security", Title: "Security checklist", ReadOnly: true, Role: auth.Viewer,
		Description: "An app's security checklist: per service whether it runs as non-root, has a read-only root filesystem, no-new-privileges, dropped capabilities, no secrets in plain config files, HTTPS with security headers; for the image whether it is pinned or signed and scanned without critical/high vulnerabilities. Each check has pass/warn/fail, a fix and, where safe, a merge patch for PATCH /api/apps/{id} (or flotila security -fix). With project instead of app: the project's apps by score, lowest first.",
		Props:       map[string]any{"app": pApp, "project": pStr("instead of app: the project's summary"), "environment": pStr("with project: only this environment")},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if a.str("app") != "" {
				return c.api("GET", appEP(a.str("app"), "/security"), nil)
			}
			if a.str("project") == "" {
				return nil, errors.New("app or project is required")
			}
			q := url.Values{}
			if e := a.str("environment"); e != "" {
				q.Set("environment", e)
			}
			return c.api("GET", "/api/projects/"+url.PathEscape(a.str("project"))+"/security?"+q.Encode(), nil)
		}},
	{Name: "diagnose_app", Title: "Diagnose an app", ReadOnly: true, Role: auth.Viewer,
		Description: "One checklist of what is wrong with an app and what to do: instances and crash loops, the last deploy and why it failed, health checks, OOM kills and memory, CPU throttling, the edge (DNS pointing at it, certificates, routes), 5xx and latency against the alert rules and SLOs, linked databases, unresolved env references and secrets, volumes near full, firing alerts, blocking image vulnerabilities, pause/sleep/maintenance, freezes and approvals, recent error logs (logs scope). Each check: ok/warn/fail/unknown, a finding, why it matters, an action and a UI link. Start here when an app misbehaves.",
		Props:       map[string]any{"app": pApp}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			return c.api("GET", appEP(a.str("app"), "/diagnose"), nil)
		}},
	{Name: "app_status", Title: "App status", ReadOnly: true, Role: auth.Viewer,
		Description: "An app's instances (service, state, health, version, node) and its latest deployment.",
		Props:       map[string]any{"app": pApp}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			ins, err := c.api("GET", appEP(a.str("app"), "/status"), nil)
			if err != nil {
				return nil, err
			}
			dep, err := c.api("GET", appEP(a.str("app"), "/deployment"), nil)
			if err != nil {
				return nil, err
			}
			return map[string]any{"instances": ins, "job": dep}, nil
		}},
	{Name: "app_explain", Title: "Why a deploy failed", ReadOnly: true, Role: auth.Viewer,
		Description: "Why an app's latest deploy (or job version) failed or is stuck: placement, image pull, OOM, crash, health check or deadline, a hint and the last log lines. kind is empty when all is well.",
		Props:       map[string]any{"app": pApp, "version": pStr("job version (default: the latest deployment)")}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			q := ""
			if v := a.str("version"); v != "" {
				q = "?version=" + url.QueryEscape(v)
			}
			return c.api("GET", appEP(a.str("app"), "/explain"+q), nil)
		}},
	{Name: "build_explain", Title: "Why a build failed", ReadOnly: true, Role: auth.Viewer,
		Description: "Why a git build of an app failed, from its log and task events: kind (dockerfile_missing, stack_unknown, git, platform, build_secret, disk_full, oom, push, base_image, dependencies, compile, timeout, repo_config, start, lost, unknown), a one-line summary, a hint with a docs link and the matching log lines. kind is empty while the build has not failed. Without build: the newest failed build.",
		Props:       map[string]any{"app": pApp, "build": pStr("build ID (default: the newest failed build)")}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			id := a.str("build")
			if id == "" {
				v, err := c.api("GET", appEP(a.str("app"), "/builds"), nil)
				if err != nil {
					return nil, err
				}
				bs, _ := v.([]any)
				for _, b := range bs { // newest first
					if m, ok := b.(map[string]any); ok && m["status"] == "failed" {
						id, _ = m["id"].(string)
						break
					}
				}
				if id == "" {
					return map[string]any{"kind": "", "summary": "no failed build"}, nil
				}
			}
			return c.api("GET", appEP(a.str("app"), "/builds/"+url.PathEscape(id)+"/explain"), nil)
		}},
	{Name: "app_activity", Title: "App activity", ReadOnly: true, Role: auth.Viewer,
		Description: "An app's timeline, newest first: deploys (with the settings that changed), rollbacks, builds, env changes (key names only), scaling, pauses, restarts, alerts, incidents, approvals, cron failures and notes edits. next continues with before.",
		Props: map[string]any{"app": pApp, "kinds": pStr("comma-separated: deploy, build, env, scale, restart, alert, incident, approval, cron, notes, other"),
			"before": pStr("the next value of the previous page"), "limit": pInt("1-200 (default 30)")}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			q := url.Values{"limit": {fmt.Sprint(a.num("limit", 30, 1, 200))}}
			if v := a.str("kinds"); v != "" {
				q.Set("kinds", v)
			}
			if v := a.str("before"); v != "" {
				q.Set("before", v)
			}
			return c.api("GET", appEP(a.str("app"), "/activity?"+q.Encode()), nil)
		}},
	{Name: "app_errors", Title: "App errors", ReadOnly: true, Role: auth.Viewer,
		Description: "An app's error groups from central logs (stack traces of Go, Python, Node, Java, Ruby, PHP grouped by service, exception type and top frames): title, count, first/last seen, errors per hour for 7 days, new and regression marks, status. With group: that group's latest occurrence (masked) and its trace.",
		Props:       map[string]any{"app": pApp, "status": pStr("open (default), resolved, ignored or all"), "group": pStr("a group's ID (16 hex digits): that group with its sample")}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			if g := a.str("group"); g != "" {
				return c.api("GET", appEP(a.str("app"), "/errors/"+url.PathEscape(g)), nil)
			}
			q := url.Values{}
			if v := a.str("status"); v != "" {
				q.Set("status", v)
			}
			return c.api("GET", appEP(a.str("app"), "/errors?"+q.Encode()), nil)
		}},
	{Name: "app_traffic", Title: "App traffic", ReadOnly: true, Role: auth.Viewer,
		Description: "Traffic of an app through the edge from its access log: requests, status classes over time, latency p50/p95/p99, top paths, status codes, referrers, user agents (and client IPs for project admins).",
		Props:       map[string]any{"app": pApp, "range": pStr("1h, 6h, 24h (default) or 7d"), "service": pStr("one service's domains only")}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			q := url.Values{"range": {cmp.Or(a.str("range"), "24h")}}
			if sv := a.str("service"); sv != "" {
				q.Set("service", sv)
			}
			return c.api("GET", appEP(a.str("app"), "/traffic?"+q.Encode()), nil)
		}},
	{Name: "app_logs", Title: "App logs", ReadOnly: true, Role: auth.Viewer,
		Description: "Recent stdout and stderr of one instance of an app (the first running one of the service unless instance is given).",
		Props: map[string]any{"app": pApp, "service": pStr("service name (default: the first)"),
			"instance": pStr("instance (allocation) ID or its first 8+ characters, from app_status"),
			"task":     pStr("a sidecar, init or post_stop task of the service (default: the app's own task)"),
			"bytes":    pInt("how much of the end of the output, 1000-65536 (default 8000)")},
		Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			id, inst := a.str("app"), a.str("instance")
			if inst == "" {
				v, err := c.api("GET", appEP(id, "/status"), nil)
				if err != nil {
					return nil, err
				}
				list, _ := v.([]any)
				for _, running := range []bool{true, false} {
					for _, it := range list {
						m, _ := it.(map[string]any)
						tasks, _ := m["tasks"].(map[string]any)
						_, hasTask := tasks[a.str("task")]
						if (a.str("service") == "" || m["service"] == a.str("service")) && (!running || m["status"] == "running") &&
							(a.str("task") == "" || a.str("task") == "app" || hasTask) {
							inst, _ = m["id"].(string)
							break
						}
					}
					if inst != "" {
						break
					}
				}
				if inst == "" {
					return nil, errors.New("no instances (app_status shows them)")
				}
			}
			q := url.Values{"alloc": {inst}, "tail": {fmt.Sprint(a.num("bytes", 8000, 1000, 65536))}}
			if t := a.str("task"); t != "" {
				q.Set("task", t)
			}
			return c.api("GET", appEP(id, "/logs?"+q.Encode()), nil)
		}},
	{Name: "search_logs", Title: "Search central logs", ReadOnly: true, Role: auth.Viewer,
		Description: "Search the central logs (when installed) of apps and databases: text, level, time range.",
		Props: map[string]any{"query": pStr("text to find"), "project": pStr(""), "environment": pStr(""),
			"app": pStr("app or database name (not the full ID)"), "level": pStr("error, warn, info or debug"),
			"range": pStr("15m, 1h, 6h, 24h, 7d (default 1h)"), "limit": pInt("1-500 (default 100)")},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			q := url.Values{"limit": {fmt.Sprint(a.num("limit", 100, 1, 500))}}
			for k, p := range map[string]string{"query": "q", "project": "project", "environment": "environment", "app": "app", "level": "level", "range": "range"} {
				if v := a.str(k); v != "" {
					q.Set(p, v)
				}
			}
			return c.api("GET", "/api/logs?"+q.Encode(), nil)
		}},
	{Name: "app_metrics", Title: "App metrics", ReadOnly: true, Role: auth.Viewer,
		Description: "CPU and memory of an app's instances now, or with range (1h, 6h, 24h, 7d, 15d) the history from Prometheus (with app autoscaling installed).",
		Props:       map[string]any{"app": pApp, "range": pStr("history range; empty = now")}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			if rg := a.str("range"); rg != "" {
				return c.api("GET", appEP(a.str("app"), "/metrics/history?range="+url.QueryEscape(rg)), nil)
			}
			return c.api("GET", appEP(a.str("app"), "/metrics"), nil)
		}},
	{Name: "list_addons", Title: "List add-ons", ReadOnly: true, Role: auth.Viewer,
		Description: "Add-ons (databases, s3, nats, ...) with their ID, kind, version, status and the apps linked to them.",
		Props:       map[string]any{"project": pStr("only this project"), "environment": pStr("only this environment")},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			v, err := c.api("GET", "/api/addons", nil)
			return filterList(v, map[string]string{"project": a.str("project"), "environment": a.str("environment")}), err
		}},
	{Name: "addon_schema", Title: "Add-on schema", ReadOnly: true, Role: auth.Deployer,
		Description: "A postgres, mysql or mariadb database's schema from its catalogs. Without table: the schemas and a page of tables and views (row estimates, sizes), filtered by schema and a name substring. With table: its columns, indexes, foreign keys (both ways), checks and a view's definition.",
		Props: map[string]any{"addon": pStr("add-on ID: <project>--<environment>--<name> (list_addons shows them)"),
			"database": pStr("a database inside the add-on (default: the main one)"), "table": pStr("one table or view to describe"), "schema": pStr("postgres schema (default for table: public)"),
			"q": pStr("only tables whose name contains this"), "limit": pInt("tables per page, 1-1000 (default 200)"), "offset": pInt("tables to skip")},
		Required: []string{"addon"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("addon"); err != nil {
				return nil, err
			}
			base := "/api/addons/" + url.PathEscape(a.str("addon")) + "/schema"
			q := url.Values{}
			if v := a.str("schema"); v != "" {
				q.Set("schema", v)
			}
			if v := a.str("database"); v != "" {
				q.Set("database", v)
			}
			if t := a.str("table"); t != "" {
				q.Set("name", t)
				return c.api("GET", base+"/table?"+q.Encode(), nil)
			}
			if v := a.str("q"); v != "" {
				q.Set("q", v)
			}
			q.Set("limit", fmt.Sprint(a.num("limit", schemaLimitDefault, 1, schemaLimitMax)))
			q.Set("offset", fmt.Sprint(a.num("offset", 0, 0, 1<<20)))
			return c.api("GET", base+"?"+q.Encode(), nil)
		}},
	{Name: "addon_explain", Title: "Explain a query", ReadOnly: true, Role: auth.Deployer,
		Description: "The plan of one SQL statement in a postgres, mysql or mariadb database as a tree (node type, table, index, estimated rows and cost; with mode analyze also actual rows and time), the most expensive nodes marked hot, and hints (sequential scans of large tables, estimates far off, filesorts, temporary tables). analyze (postgres, mariadb) runs the statement as the read-only console role in a transaction that is rolled back; it refuses statements that write.",
		Props: map[string]any{"addon": pStr("add-on ID: <project>--<environment>--<name> (list_addons shows them)"),
			"database": pStr("a database inside the add-on (default: the main one)"), "sql": pStr("one statement, without EXPLAIN"), "mode": pStr("plan (default) or analyze")},
		Required: []string{"addon", "sql"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("addon", "sql"); err != nil {
				return nil, err
			}
			mode := a.str("mode")
			if mode == "" {
				mode = "plan"
			}
			v, err := c.api("POST", "/api/addons/"+url.PathEscape(a.str("addon"))+"/query", map[string]any{"sql": a.str("sql"), "explain": mode, "database": a.str("database")})
			if m, ok := v.(map[string]any); ok {
				delete(m, "raw") // the tree has it all; keep the answer short
			}
			return v, err
		}},
	{Name: "addon_saved_query", Title: "Run a saved query", Role: auth.Deployer,
		Description: "Saved and built-in queries of a postgres, mysql, mariadb, redis or valkey database's SQL console (largest tables, blocking locks, slow queries, replication status, index usage, and the ones users saved). Without name: the list with each query's parameters. With name (or ID): runs it through the console with params bound as typed literals; read-only queries run as the read-only role, ones that write need the project's admin.",
		Props: map[string]any{"addon": pStr("add-on ID: <project>--<environment>--<name> (list_addons shows them)"),
			"database": pStr("a database inside the add-on (default: the main one)"),
			"name":     pStr("the saved query's name or ID; leave out to list them"),
			"params":   map[string]any{"type": "object", "description": "parameter values by name (strings, numbers or booleans); defaults fill the rest", "additionalProperties": true}},
		Required: []string{"addon"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("addon"); err != nil {
				return nil, err
			}
			base := "/api/addons/" + url.PathEscape(a.str("addon"))
			name := a.str("name")
			if name == "" {
				return c.api("GET", base+"/queries", nil)
			}
			body := map[string]any{"saved": name, "database": a.str("database")}
			if p, ok := a["params"].(map[string]any); ok && len(p) > 0 {
				body["params"] = p
			}
			return c.api("POST", base+"/query", body)
		}},
	{Name: "list_events", Title: "List events", ReadOnly: true, Role: auth.Viewer,
		Description: "The event log, newest first: deploys, builds, rollouts, alerts and changes made through the API (type audit). With after: the events after that number, oldest first.",
		Props: map[string]any{"project": pStr(""), "type": pStr("comma-separated types, e.g. deploy_failed,build_failed,audit"),
			"after": pInt("event number to continue after"), "limit": pInt("1-500 (default 50)")},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			q := url.Values{"limit": {fmt.Sprint(a.num("limit", 50, 1, 500))}}
			if v := a.str("project"); v != "" {
				q.Set("project", v)
			}
			if v := a.str("type"); v != "" {
				q.Set("type", v)
			}
			if _, ok := a["after"]; ok {
				q.Set("after", fmt.Sprint(a.num("after", 0, 0, 1<<62)))
			}
			return c.api("GET", "/api/events?"+q.Encode(), nil)
		}},
	{Name: "env_keys", Title: "Env variable names", ReadOnly: true, Role: auth.Viewer,
		Description: "The names of an app's env variables, each service's own env variables and the env groups it takes. Values are write-only and never returned.",
		Props:       map[string]any{"app": pApp}, Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			v, err := c.api("GET", appEP(a.str("app")), nil)
			if err != nil {
				return nil, err
			}
			m, _ := v.(map[string]any)
			ap, _ := m["app"].(map[string]any)
			return map[string]any{"env_keys": m["env_keys"], "service_env_keys": m["service_env_keys"], "env_groups": ap["env_groups"]}, nil
		}},
	{Name: "deploy", Title: "Deploy", Role: auth.Deployer,
		Description: "Deploy an app: an image app gets the given image; a git app builds its branch, or the given ref, and deploys the result.",
		Props:       map[string]any{"app": pApp, "image": pStr("image apps: the image to run"), "ref": pStr("git apps: branch, tag or commit (default: the app's)")},
		Required:    []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			id := a.str("app")
			if img := a.str("image"); img != "" {
				return c.api("PATCH", appEP(id), map[string]any{"image": img})
			}
			return c.api("POST", appEP(id, "/build"), map[string]any{"ref": a.str("ref")})
		}},
	{Name: "rollback", Title: "Roll back", Role: auth.Deployer, Destructive: true,
		Description: "Deploy an earlier build of a git app again: the given build, or the newest successful one before the running image. Image apps roll back with deploy and the earlier image.",
		Props:       map[string]any{"app": pApp, "build": pStr("build ID (default: the previous successful build)")},
		Required:    []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			id, target := a.str("app"), a.str("build")
			if target == "" {
				v, err := c.api("GET", appEP(id), nil)
				if err != nil {
					return nil, err
				}
				m, _ := v.(map[string]any)
				ap, _ := m["app"].(map[string]any)
				bs, err := c.api("GET", appEP(id, "/builds"), nil)
				if err != nil {
					return nil, err
				}
				list, _ := bs.([]any)
				seen := false
				for _, it := range list { // newest first
					b, _ := it.(map[string]any)
					if b["image"] == ap["image"] {
						seen = true
						continue
					}
					if seen && b["status"] == "succeeded" {
						target, _ = b["id"].(string)
						break
					}
				}
				if target == "" {
					return nil, errors.New("no earlier successful build (rollback is for git apps; image apps: deploy with the earlier image)")
				}
			}
			return c.api("POST", appEP(id, "/builds/"+url.PathEscape(target)+"/deploy"), nil)
		}},
	{Name: "set_env", Title: "Set env variables", Role: auth.Deployer, Destructive: true,
		Description: "Set or remove env variables of an app and redeploy it. Other variables keep their values.",
		Props: map[string]any{"app": pApp,
			"set":   map[string]any{"type": "object", "description": "variables to set: {\"NAME\": \"value\"}", "additionalProperties": map[string]any{"type": "string"}},
			"unset": map[string]any{"type": "array", "description": "variable names to remove", "items": map[string]any{"type": "string"}}},
		Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			env := map[string]any{}
			if set, ok := a["set"].(map[string]any); ok {
				for k, v := range set {
					s, ok := v.(string)
					if !ok {
						return nil, fmt.Errorf("set.%s: a string", k)
					}
					env[k] = s
				}
			}
			if unset, ok := a["unset"].([]any); ok {
				for _, k := range unset {
					if s, ok := k.(string); ok {
						env[s] = nil
					}
				}
			}
			if len(env) == 0 {
				return nil, errors.New("nothing to set or unset")
			}
			v, err := c.api("PATCH", appEP(a.str("app")), map[string]any{"env": env})
			if m, ok := v.(map[string]any); ok { // the answer is the app: keep it short
				ap, _ := m["app"].(map[string]any)
				return map[string]any{"app": a.str("app"), "env_keys": m["env_keys"], "image": ap["image"], "deployed": true}, nil
			}
			return v, err
		}},
	{Name: "compare_environments", Title: "Compare environments", ReadOnly: true, Role: auth.Viewer,
		Description: "Two environments of a project side by side, apps and databases matched by name: image or build commit, services, resources, domains, links, env keys (values only as equal or different, never shown) and what only one side has.",
		Props:       map[string]any{"project": pStr("project name"), "from": pStr("source environment, e.g. staging"), "to": pStr("target environment, e.g. production")},
		Required:    []string{"project", "from", "to"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("project", "from", "to"); err != nil {
				return nil, err
			}
			q := url.Values{"from": {a.str("from")}, "to": {a.str("to")}}
			return c.api("GET", "/api/projects/"+url.PathEscape(a.str("project"))+"/compare?"+q.Encode(), nil)
		}},
	{Name: "promote", Title: "Promote apps", Role: auth.Deployer, Destructive: true,
		Description: "Promote apps from one environment to the same-named apps of another: the source's image (git apps: its build), optionally the services' cpu and memory and the env keys the target lacks. Each app is a normal PATCH, so approvals, freezes, policies and signatures apply. dry_run shows what would change.",
		Props: map[string]any{"project": pStr("project name"), "from": pStr("source environment"), "to": pStr("target environment"),
			"apps":      map[string]any{"type": "array", "description": "app names (default: every app both environments have)", "items": map[string]any{"type": "string"}},
			"resources": map[string]any{"type": "boolean", "description": "also copy each service's cpu, memory_mb and memory_max_mb"},
			"env":       pStr(`"keys": add env keys the target lacks with empty values; "values": with the source's values`),
			"dry_run":   map[string]any{"type": "boolean", "description": "only show what would change"}},
		Required: []string{"project", "from", "to"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("project", "from", "to"); err != nil {
				return nil, err
			}
			body := map[string]any{"from": a.str("from"), "to": a.str("to"), "env": a.str("env")}
			if list, ok := a["apps"].([]any); ok {
				body["apps"] = list
			}
			for _, k := range []string{"resources", "dry_run"} {
				if v, ok := a[k].(bool); ok {
					body[k] = v
				}
			}
			return c.api("POST", "/api/projects/"+url.PathEscape(a.str("project"))+"/promote", body)
		}},
	{Name: "clone_app", Title: "Clone an app", Role: auth.Deployer,
		Description: "Clone an app into another environment or project as a new app: services, resources, health, cron jobs, config files, labels and the git source. Domains are left out unless given per service; env keys come with empty values unless the caller is the source project's admin; links follow databases of the same name in the target environment and are dropped otherwise (the answer lists them). Created like any new app, so quotas, policies and approvals apply.",
		Props: map[string]any{"app": pApp, "project": pStr("target project (default: the source's)"), "environment": pStr("target environment (default: the source's)"),
			"name":         pStr("the clone's name (default: the source's)"),
			"domains":      map[string]any{"type": "object", "description": `domains per service name, e.g. {"web": ["staging.example.com"]}`, "additionalProperties": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}},
			"env_values":   map[string]any{"type": "boolean", "description": "copy env values and secret files (default: when you are the source project's admin)"},
			"suspend_cron": map[string]any{"type": "boolean", "description": "the clone's cron entries start suspended"}},
		Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			body := map[string]any{"project": a.str("project"), "environment": a.str("environment"), "name": a.str("name")}
			for _, k := range []string{"domains", "env_values", "suspend_cron"} {
				if v, ok := a[k]; ok {
					body[k] = v
				}
			}
			return c.api("POST", "/api/apps/"+url.PathEscape(a.str("app"))+"/clone", body)
		}},
	{Name: "pause_app", Title: "Pause an app", Role: auth.Deployer, Destructive: true,
		Description: "Pause an app: every service is scaled to 0 (the job, volumes and backups stay) and its domains answer with a maintenance page until it is resumed. Autoscaling, sleeping and scheduled scaling do nothing while paused.",
		Props: map[string]any{"app": pApp,
			"suspend_cron": map[string]any{"type": "boolean", "description": "also suspend the app's cron entries until the resume"}},
		Required: []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			body := map[string]any{}
			if v, ok := a["suspend_cron"]; ok {
				body["suspend_cron"] = v
			}
			return c.api("POST", "/api/apps/"+url.PathEscape(a.str("app"))+"/pause", body)
		}},
	{Name: "resume_app", Title: "Resume an app", Role: auth.Deployer,
		Description: "Resume a paused app: its services get back the instance counts they had when it was paused (an autoscaled one its live count), and cron entries the pause suspended run again. Refused when the project's quota no longer allows it.",
		Props:       map[string]any{"app": pApp},
		Required:    []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			return c.api("POST", "/api/apps/"+url.PathEscape(a.str("app"))+"/resume", map[string]any{})
		}},
	{Name: "delete_impact", Title: "What a delete would break", ReadOnly: true, Role: auth.Deployer,
		Description: "Before deleting an app, a database, an environment or a project: what depends on it (apps that reference it, wait for it or deploy its builds, apps linked to a database, path-routing neighbours, dashboards, uptime checks and status pages, alert rules, the release pipeline, a GitOps file that would bring it back), what is destroyed and what is kept (trash, volumes, backups, pinned backups), the monthly cost freed and whether the delete would be refused. Deletes nothing; deleting itself is done in the UI or the CLI.",
		Props: map[string]any{"kind": pStr("app, addon, environment or project"), "id": pStr("app or add-on ID (project--environment--name)"),
			"project": pStr("environment or project: the project"), "environment": pStr("environment: its name"),
			"purge":      map[string]any{"type": "boolean", "description": "app or add-on: skip the trash"},
			"purge_data": map[string]any{"type": "boolean", "description": "also delete volumes"}},
		Required: []string{"kind"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			q := url.Values{"dry_run": {"true"}}
			for _, k := range []string{"purge", "purge_data"} {
				if v, _ := a[k].(bool); v {
					q.Set(k, "true")
				}
			}
			var path string
			switch a.str("kind") {
			case "app", "addon":
				if err := a.need("id"); err != nil {
					return nil, err
				}
				base := "/api/apps/"
				if a.str("kind") == "addon" {
					base = "/api/addons/"
				}
				path = base + url.PathEscape(a.str("id"))
			case "environment":
				if err := a.need("project", "environment"); err != nil {
					return nil, err
				}
				path = "/api/projects/" + url.PathEscape(a.str("project")) + "/environments/" + url.PathEscape(a.str("environment"))
			case "project":
				if err := a.need("project"); err != nil {
					return nil, err
				}
				path = "/api/projects/" + url.PathEscape(a.str("project"))
			default:
				return nil, errors.New("kind: app, addon, environment or project")
			}
			return c.api("DELETE", path+"?"+q.Encode(), nil)
		}},
	{Name: "undo_app", Title: "Undo an app's last change", Role: auth.Deployer, Destructive: true,
		Description: "Undo the last change of an app: the settings, env values, scale and image the newest deploy replaced come back (a pause is undone by resuming), sent as an ordinary change as you, so approvals, freezes, policies and quotas apply. With dry_run, only says whether it is possible and what would change (env values are never shown). Refused when the app changed after its last deploy, when the last change was a new build of a git app (roll back that build instead), or when an earlier env value or config file is no longer kept.",
		Props:       map[string]any{"app": pApp, "dry_run": map[string]any{"type": "boolean", "description": "only show what would be undone"}},
		Required:    []string{"app"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("app"); err != nil {
				return nil, err
			}
			path := "/api/apps/" + url.PathEscape(a.str("app")) + "/undo"
			if v, _ := a["dry_run"].(bool); v {
				return c.api("GET", path, nil)
			}
			return c.api("POST", path, map[string]any{})
		}},
	{Name: "bulk_apps", Title: "Bulk action on apps", Role: auth.Deployer, Destructive: true,
		Description: "Run one action on up to 50 apps at once: redeploy (a new job version rolled out instance by instance), restart (the running instances' tasks restart in place, no new version), pause, resume, scale (counts per service name) or env_set/env_unset. Each app goes through its own single-app route as you, so roles, approvals (a pending approval per app in a protected environment), freezes, policies and quotas apply per app. The answer has a result per app.",
		Props: map[string]any{"apps": map[string]any{"type": "array", "description": "app IDs (project--environment--name)", "items": map[string]any{"type": "string"}},
			"action":       pStr("redeploy, restart, pause, resume, scale, env_set or env_unset"),
			"counts":       map[string]any{"type": "object", "description": `scale: instances per service name, e.g. {"web": 2}`, "additionalProperties": map[string]any{"type": "integer"}},
			"env":          map[string]any{"type": "object", "description": "env_set: keys and values", "additionalProperties": map[string]any{"type": "string"}},
			"keys":         map[string]any{"type": "array", "description": "env_unset: the keys to remove", "items": map[string]any{"type": "string"}},
			"suspend_cron": map[string]any{"type": "boolean", "description": "pause: also suspend the apps' cron entries"}},
		Required: []string{"apps", "action"},
		Run: func(c *mcpCall, a mcpArgs) (any, error) {
			if err := a.need("action"); err != nil {
				return nil, err
			}
			body := map[string]any{"ids": a["apps"], "action": a.str("action")}
			for _, k := range []string{"counts", "env", "keys", "suspend_cron"} {
				if v, ok := a[k]; ok {
					body[k] = v
				}
			}
			return c.api("POST", "/api/apps/bulk", body)
		}},
}

func mcpToolByName(name string) *mcpTool {
	i := slices.IndexFunc(mcpTools, func(t *mcpTool) bool { return t.Name == name })
	if i < 0 {
		return nil
	}
	return mcpTools[i]
}

const mcpInstructions = "flotila runs apps and databases on Nomad. Apps are named <project>--<environment>--<name>: " +
	"start with list_projects or list_apps. Reads need any role; deploy, rollback and set_env need deployer. " +
	"Every write is in the audit log under your token's user."

// mcp: POST /api/mcp (JSON-RPC 2.0 messages, one or a batch).
func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" && !sameOrigin(r) { // DNS rebinding: browsers on other sites
		httpErr(w, http.StatusForbidden, errors.New("cross-origin request refused"))
		return
	}
	id, err := s.authenticate(r)
	if isIPRefused(err) {
		httpErr(w, http.StatusForbidden, err)
		return
	}
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="flotila"`)
		httpErr(w, http.StatusUnauthorized, err)
		return
	}
	if id.twoFactorBlocked() {
		refuseTwoFactor(w, id.TwoFactor)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 413, err)
		return
	}
	raw = bytes.TrimSpace(raw)
	var msgs []rpcMsg
	batch := len(raw) > 0 && raw[0] == '['
	if batch {
		err = json.Unmarshal(raw, &msgs)
	} else {
		var m rpcMsg
		err = json.Unmarshal(raw, &m)
		msgs = []rpcMsg{m}
	}
	if err != nil {
		writeJSON(w, rpcReply{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error: " + err.Error()}})
		return
	}
	var out []rpcReply
	for _, m := range msgs {
		res, rerr := s.mcpHandle(r, id, m)
		if len(m.ID) == 0 { // a notification (or a response from the client): no answer
			continue
		}
		rep := rpcReply{JSONRPC: "2.0", ID: m.ID}
		if rerr != nil {
			rep.Error = rerr
		} else {
			rep.Result = res
		}
		out = append(out, rep)
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if batch {
		writeJSON(w, out)
	} else {
		writeJSON(w, out[0])
	}
}

func (s *Server) mcpHandle(r *http.Request, id identity, m rpcMsg) (any, *rpcError) {
	if m.JSONRPC != "2.0" || m.Method == "" {
		return nil, &rpcError{-32600, "invalid request"}
	}
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(m.Params, &p)
		v := mcpVersions[0]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "flotila", "title": "flotila", "version": Version},
			"instructions":    mcpInstructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := []any{}
		for _, t := range mcpTools {
			// The best role in any project: the API checks each call in
			// its project (a deployer of one project gets deploy tools).
			if id.best().Allows(t.Role) {
				tools = append(tools, t.view())
			}
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string  `json:"name"`
			Arguments mcpArgs `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params: " + err.Error()}
		}
		t := mcpToolByName(p.Name)
		if t == nil {
			return nil, &rpcError{-32602, fmt.Sprintf("unknown tool %q", p.Name)}
		}
		if p.Arguments == nil {
			p.Arguments = mcpArgs{}
		}
		res, err := t.Run(&mcpCall{s: s, r: r}, p.Arguments)
		if err != nil {
			return mcpText(err.Error(), true), nil
		}
		if txt, ok := res.(string); ok {
			return mcpText(txt, false), nil
		}
		b, _ := json.MarshalIndent(res, "", " ")
		return mcpText(string(b), false), nil
	}
	if strings.HasPrefix(m.Method, "notifications/") {
		return nil, nil
	}
	return nil, &rpcError{-32601, fmt.Sprintf("method %q not found", m.Method)}
}

func mcpText(s string, isErr bool) map[string]any {
	if len(s) > mcpMaxText {
		s = strings.ToValidUTF8(s[len(s)-mcpMaxText:], "") // logs: the end matters most
		s = "[…cut to the last 64 KiB]\n" + s
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}, "isError": isErr}
}
