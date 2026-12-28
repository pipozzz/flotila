package server

import (
	_ "embed"
	"encoding"
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pipozzz/flotila/internal/app"
)

// The OpenAPI description is generated from the route table itself: the
// registrations in server.go are embedded and parsed (method, path, the
// role need() asks for, the approval gate, the handler's name and its
// trailing comment), so it cannot drift from the routes. Schemas of the
// main records come from the Go types by reflection over their JSON tags.

//go:embed server.go
var serverSource string

type apiRoute struct {
	Method, Path string
	Auth         string // need | open | self (the handler authenticates itself)
	Role         string // viewer | deployer | admin (need only)
	Gate         string // approval gate name, if any
	Idempotent   bool   // takes an Idempotency-Key (idempotency.go)
	Handler      string
	Comment      string
}

var (
	routeLine   = regexp.MustCompile(`^\s*mux\.HandleFunc\("([A-Z]+) (/[^"]*)",\s*(.*)$`)
	routeNeed   = regexp.MustCompile(`^s\.need(?:Any|Opt)?\(([VDA])\b`)
	routeGate   = regexp.MustCompile(`s\.gate\("([^"]+)"`)
	routeIdent  = regexp.MustCompile(`s\.([a-zA-Z0-9]+)`)
	routeParam  = regexp.MustCompile(`\{([a-zA-Z0-9_]+)(?:\.\.\.)?\}`)
	roleLetters = map[string]string{"V": "viewer", "D": "deployer", "A": "admin"}
)

// parseRoutes reads the mux.HandleFunc registrations with a literal
// pattern (one per line) out of Go source.
func parseRoutes(src string) []apiRoute {
	var out []apiRoute
	for _, line := range strings.Split(src, "\n") {
		m := routeLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		r := apiRoute{Method: m[1], Path: m[2], Auth: "self"}
		rest := m[3]
		if i := strings.Index(rest, "// "); i >= 0 {
			r.Comment = strings.TrimSpace(rest[i+3:])
			rest = rest[:i]
		}
		if n := routeNeed.FindStringSubmatch(rest); n != nil {
			r.Auth, r.Role = "need", roleLetters[n[1]]
		} else if strings.HasPrefix(rest, "s.open(") {
			r.Auth = "open"
		}
		if g := routeGate.FindStringSubmatch(rest); g != nil {
			r.Gate = g[1]
		}
		r.Idempotent = strings.Contains(rest, "s.idempotent(")
		for _, id := range routeIdent.FindAllStringSubmatch(rest, -1) {
			switch id[1] {
			case "need", "needAny", "needOpt", "open", "gate", "idempotent":
			default:
				r.Handler = id[1]
			}
		}
		out = append(out, r)
	}
	return out
}

// inHandlers: the code's words that the public API calls otherwise.
var inHandlers = strings.NewReplacer("DBs", "Addons", "DB", "Addon", "PITR", "PointInTimeRecovery", "PG", "Postgres")

// humanize turns a handler name into a summary: listProjects -> "List
// projects", getDB -> "Get add-on".
func humanize(name string) string {
	if rest, ok := strings.CutPrefix(name, "db"); ok {
		name = "addon" + rest
	}
	name = inHandlers.Replace(name)
	var b strings.Builder
	for i, c := range name {
		if unicode.IsUpper(c) && i > 0 {
			b.WriteByte(' ')
			c = unicode.ToLower(c)
		}
		if i == 0 {
			c = unicode.ToUpper(c)
		}
		b.WriteRune(c)
	}
	out := strings.Replace(b.String(), " c i ", " CI ", 1)
	return addonWord.ReplaceAllString(out, "${1}dd-on")
}

var addonWord = regexp.MustCompile(`\b([Aa])ddon`)

// schemaGen builds JSON Schemas (OpenAPI 3.1 dialect) from Go types.
type schemaGen struct {
	defs  map[string]any
	names map[reflect.Type]string
}

var (
	timeType    = reflect.TypeFor[time.Time]()
	rawType     = reflect.TypeFor[json.RawMessage]()
	jsonMarshal = reflect.TypeFor[json.Marshaler]()
	textMarshal = reflect.TypeFor[encoding.TextMarshaler]()
)

func (g *schemaGen) schema(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t == rawType:
		return map[string]any{}
	case t.Implements(jsonMarshal) || reflect.PointerTo(t).Implements(jsonMarshal):
		return map[string]any{} // its own encoding
	case t.Implements(textMarshal) || reflect.PointerTo(t).Implements(textMarshal):
		return map[string]any{"type": "string"}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "contentEncoding": "base64"}
		}
		return map[string]any{"type": "array", "items": g.schema(t.Elem())}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": g.schema(t.Elem())}
	case reflect.Struct:
		if t.Name() == "" { // anonymous: inline
			props := map[string]any{}
			g.fields(t, props)
			return map[string]any{"type": "object", "properties": props}
		}
		return map[string]any{"$ref": "#/components/schemas/" + g.define(t)}
	}
	return map[string]any{} // interfaces and the rest: anything
}

// define adds a struct type to the components once and returns its name.
func (g *schemaGen) define(t reflect.Type) string {
	if n, ok := g.names[t]; ok {
		return n
	}
	name := t.Name()
	if _, taken := g.defs[name]; taken {
		name = strings.ReplaceAll(t.PkgPath(), "/", "_") + "_" + name
	}
	g.names[t] = name
	g.defs[name] = nil // reserved: recursive types refer to it meanwhile
	props := map[string]any{}
	g.fields(t, props)
	g.defs[name] = map[string]any{"type": "object", "properties": props}
	return name
}

func (g *schemaGen) fields(t reflect.Type, props map[string]any) {
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		ft := f.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if f.Anonymous && name == "" && ft.Kind() == reflect.Struct {
			g.fields(ft, props) // embedded: its fields are promoted
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if strings.Contains(opts, "string") {
			props[name] = map[string]any{"type": "string"}
			continue
		}
		props[name] = g.schema(f.Type)
	}
}

// The answers of GET /api/apps/{name} and GET /api/addons/{name}.
type appDetail struct {
	App          app.App  `json:"app"`
	EnvKeys      []string `json:"env_keys"`
	ScheduleNext any      `json:"schedule_next,omitempty"`
	WebhookPath  string   `json:"webhook_url_path,omitempty"`
	WebhookKey   string   `json:"webhook_secret,omitempty"`
}

type dbDetail struct {
	DB         app.Database `json:"addon"`
	Summary    dbSummary    `json:"summary"`
	LinkedApps []string     `json:"linked_apps"`
	Peers      []string     `json:"peers"`
}

// Request and response bodies described with the Go types.
var openAPIBodies = map[string]struct{ req, resp any }{
	"GET /api/apps":               {resp: []appSummary{}},
	"GET /api/apps/{name}":        {resp: appDetail{}},
	"PUT /api/apps/{name}":        {req: app.App{}},
	"GET /api/addons":             {resp: []dbSummary{}},
	"GET /api/addons/{name}":      {resp: dbDetail{}},
	"PUT /api/addons/{name}":      {req: app.Database{}},
	"GET /api/projects":           {resp: []projectView{}},
	"GET /api/projects/{project}": {resp: projectView{}},
	"PUT /api/projects/{project}": {req: app.Project{}},
	"GET /api/system":             {resp: systemView{}},
}

// etagRoutes take If-Match (etag.go).
var etagRoutes = map[string]bool{
	"PUT /api/apps/{name}": true, "PATCH /api/apps/{name}": true, "DELETE /api/apps/{name}": true,
	"PUT /api/addons/{name}": true, "DELETE /api/addons/{name}": true,
	"PUT /api/projects/{project}": true, "DELETE /api/projects/{project}": true,
}

// buildOpenAPI makes the document from the routes of server.go.
func buildOpenAPI(routes []apiRoute, version string) map[string]any {
	g := &schemaGen{defs: map[string]any{}, names: map[reflect.Type]string{}}
	g.defs["Error"] = map[string]any{"type": "object", "properties": map[string]any{"error": map[string]any{"type": "string"}}}
	errResps := map[string]any{}
	for name, d := range map[string]string{"Error": "Error", "Unauthorized": "Not signed in",
		"Forbidden": "Role, project or token scope does not allow it", "Frozen": "Deploy freeze",
		"RateLimited": "Too many requests (Retry-After)", "PreconditionFailed": "If-Match does not match the record's ETag (the current one in ETag)",
		"Conflict": "A request with this Idempotency-Key is still running", "Unprocessable": "Invalid request, or an Idempotency-Key reused for another request"} {
		errResps[name] = map[string]any{"description": d, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/Error"}}}}
	}
	errResp := func(name string) map[string]any { return map[string]any{"$ref": "#/components/responses/" + name} }
	paths := map[string]map[string]any{}
	opIDs := map[string]int{}
	tags := map[string]bool{}
	for _, r := range routes {
		if r.Path == "/" {
			continue // the UI
		}
		path := routeParam.ReplaceAllString(r.Path, "{$1}")
		op := map[string]any{}
		id := r.Handler
		if id == "" {
			id = strings.ToLower(r.Method) + strings.NewReplacer("/", "_", "{", "", "}", "", ".", "", "-", "_").Replace(path)
		}
		if opIDs[id]++; opIDs[id] > 1 {
			id += "_" + strconv.Itoa(opIDs[id])
		}
		op["operationId"] = id
		if r.Handler != "" {
			op["summary"] = humanize(r.Handler)
		}
		if r.Comment != "" {
			op["description"] = r.Comment
		}
		segs := strings.Split(strings.Trim(path, "/"), "/")
		tag := segs[0]
		if tag == "api" && len(segs) > 1 {
			tag = segs[1]
		}
		tags[tag] = true
		op["tags"] = []string{tag}
		var params []any
		for _, p := range routeParam.FindAllStringSubmatch(r.Path, -1) {
			params = append(params, map[string]any{"name": p[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
		}
		pattern := r.Method + " " + r.Path
		if r.Idempotent {
			params = append(params, map[string]any{"name": "Idempotency-Key", "in": "header", "required": false, "schema": map[string]any{"type": "string", "maxLength": 255},
				"description": "Kept 24 h per credential: a retry with the same key and request gets the first response again (Idempotent-Replayed: true)"})
		}
		if etagRoutes[pattern] {
			params = append(params, map[string]any{"name": "If-Match", "in": "header", "required": false, "schema": map[string]any{"type": "string"},
				"description": "The ETag of the record's GET: 412 when the record changed since"})
		}
		if params != nil {
			op["parameters"] = params
		}
		ok := map[string]any{"description": "OK"}
		if b, found := openAPIBodies[pattern]; found {
			if b.req != nil {
				op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": g.schema(reflect.TypeOf(b.req))}}}
			}
			if b.resp != nil {
				ok["content"] = map[string]any{"application/json": map[string]any{"schema": g.schema(reflect.TypeOf(b.resp))}}
			}
		}
		resps := map[string]any{"200": ok, "default": errResp("Error")}
		switch r.Auth {
		case "need":
			op["x-flotila-role"] = r.Role
			if sc, ok := routeScopes[pattern]; ok {
				op["x-flotila-scope"] = sc
			}
			resps["401"] = errResp("Unauthorized")
			resps["403"] = errResp("Forbidden")
		case "open":
			op["security"] = []any{} // no sign-in
		case "self":
			op["security"] = []any{}
			op["x-flotila-auth"] = "the handler checks its own credential (secret URL, signature or token)"
		}
		if r.Gate != "" {
			op["x-flotila-approval-gate"] = r.Gate
			resps["202"] = map[string]any{"description": "Waiting for an approval (protected environment)"}
			resps["423"] = errResp("Frozen")
		}
		if r.Idempotent {
			resps["409"] = errResp("Conflict")
			resps["422"] = errResp("Unprocessable")
		}
		if etagRoutes[pattern] {
			resps["412"] = errResp("PreconditionFailed")
		}
		resps["429"] = errResp("RateLimited")
		op["responses"] = resps
		if paths[path] == nil {
			paths[path] = map[string]any{}
		}
		paths[path][strings.ToLower(r.Method)] = op
	}
	tagList := make([]string, 0, len(tags))
	for t := range tags {
		tagList = append(tagList, t)
	}
	sort.Strings(tagList)
	var tagObjs []any
	for _, t := range tagList {
		tagObjs = append(tagObjs, map[string]any{"name": t})
	}
	for n, d := range g.defs {
		if d == nil {
			delete(g.defs, n)
		}
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "flotila API",
			"version":     version,
			"description": "Generated from the control plane's route table. x-flotila-role is the account or project role a route needs, x-flotila-scope the token scope. See https://flotila.dev/reference/api",
		},
		"servers": []any{map[string]any{"url": "/"}},
		"tags":    tagObjs,
		"paths":   paths,
		"components": map[string]any{
			"schemas":   g.defs,
			"responses": errResps,
			"securitySchemes": map[string]any{
				"token":   map[string]any{"type": "http", "scheme": "bearer", "description": "An API token (flotila login, Account page) or a CI token"},
				"session": map[string]any{"type": "apiKey", "in": "cookie", "name": sessionCookie},
			},
		},
		"security": []any{map[string]any{"token": []any{}}, map[string]any{"session": []any{}}},
	}
}

var openAPIDoc = sync.OnceValues(func() ([]byte, error) {
	return json.Marshal(buildOpenAPI(parseRoutes(serverSource), Version))
})

// getOpenAPI: GET /api/openapi.json, the API's description (no data).
func (s *Server) getOpenAPI(w http.ResponseWriter, r *http.Request) {
	b, err := openAPIDoc()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Query().Get("download") != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="flotila-openapi.json"`)
	}
	w.Write(b)
}
