package render

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"text/template"
)

// The edge's Caddyfile template (deploy/jobs/edge.nomad.hcl) rendered with
// Go's text/template and stand-ins for consul-template's functions over a
// fake Consul catalog.

// edgeInst is one registered instance of a Consul service.
type edgeInst struct {
	Address     string
	Port        int
	Status      string
	Tags        []string
	ServiceMeta map[string]string
}

type edgeCatalog struct {
	order []string
	svcs  map[string][]edgeInst
}

func (c *edgeCatalog) add(name string, insts ...edgeInst) {
	if c.svcs == nil {
		c.svcs = map[string][]edgeInst{}
	}
	c.order = append(c.order, name)
	c.svcs[name] = insts
}

// edgeScratch is consul-template's scratch: keys and maps of a render.
type edgeScratch struct {
	keys map[string]any
	maps map[string]map[string]any
}

func (s *edgeScratch) Key(k string) bool          { _, ok := s.keys[k]; return ok }
func (s *edgeScratch) Get(k string) any           { return s.keys[k] }
func (s *edgeScratch) Set(k string, v any) string { s.keys[k] = v; return "" }
func (s *edgeScratch) MapSetX(k, mk string, v any) string {
	if s.maps[k] == nil {
		s.maps[k] = map[string]any{}
	}
	if _, ok := s.maps[k][mk]; !ok {
		s.maps[k][mk] = v
	}
	return ""
}
func (s *edgeScratch) MapValues(k string) []any {
	m := s.maps[k]
	var out []any
	for _, mk := range slices.Sorted(func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}) {
		out = append(out, m[mk])
	}
	return out
}

func toI64(v any) int64 {
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return r.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int64(r.Uint())
	}
	panic("not a number")
}

// edgeCaddyfile is the Caddyfile template of the edge job.
func edgeCaddyfile(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	_, part, ok := strings.Cut(string(src), `destination = "local/Caddyfile"`)
	if !ok {
		t.Fatal("no Caddyfile template")
	}
	_, part, _ = strings.Cut(part, "data = <<-EOT\n")
	part, _, _ = strings.Cut(part, "\n        EOT\n")
	// A heredoc is an HCL template: ${...} and %{...} are HCL's, $${ and
	// %%{ the literal characters. The Caddyfile template has none of HCL's.
	if i := strings.Index(strings.NewReplacer("$${", "", "%%{", "").Replace(part), "${"); i >= 0 {
		t.Fatalf("HCL interpolation in the Caddyfile template: %q", part[max(0, i-40):i+20])
	}
	if strings.Contains(strings.NewReplacer("$${", "", "%%{", "").Replace(part), "%{") {
		t.Fatal("an HCL directive (%{) in the Caddyfile template")
	}
	part = strings.NewReplacer("$${", "${", "%%{", "%{").Replace(part)
	lines := strings.Split(part, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, "        ") // <<- strips the common indent
	}
	return strings.Join(lines, "\n")
}

// edgeTestEnv: more of the task's environment for the template (task
// meta: NOMAD_META_<key>); tests that set it do not run in parallel.
var edgeTestEnv = map[string]string{}

// renderEdge renders the Caddyfile over the catalog and the edge variable.
func renderEdge(t *testing.T, cat *edgeCatalog, vars map[string]string) string {
	t.Helper()
	return renderEdgeCerts(t, cat, vars, nil)
}

// renderEdgeCerts renders it with the uploaded certificates' variable
// (nomad/jobs/flotila-edge/caddy) too.
func renderEdgeCerts(t *testing.T, cat *edgeCatalog, vars, certs map[string]string) string {
	t.Helper()
	return renderEdgeAll(t, cat, vars, certs, nil)
}

// renderEdgeAll renders it with the client certificate CAs' variable
// (nomad/jobs/flotila-edge/caddy/caddy) too.
func renderEdgeAll(t *testing.T, cat *edgeCatalog, vars, certs, cas map[string]string) string {
	t.Helper()
	const certsPath = "nomad/jobs/flotila-edge/caddy"
	const casPath = "nomad/jobs/flotila-edge/caddy/caddy"
	sc := &edgeScratch{keys: map[string]any{}, maps: map[string]map[string]any{}}
	type item struct{ Value string }
	fns := template.FuncMap{
		"env": func(k string) string {
			if v, ok := edgeTestEnv[k]; ok {
				return v
			}
			return map[string]string{"NOMAD_PORT_http": "80", "NOMAD_PORT_https": "443", "NOMAD_IP_metrics": "10.0.0.1", "NOMAD_PORT_metrics": "9180"}[k]
		},
		"nomadVarExists": func(p string) bool {
			switch p {
			case certsPath:
				return certs != nil
			case casPath:
				return cas != nil
			}
			return vars != nil
		},
		"nomadVar": func(p string) map[string]item {
			if p == certsPath || p == casPath {
				src := certs
				if p == casPath {
					src = cas
				}
				m := map[string]item{}
				for k, v := range src {
					m[k] = item{v}
				}
				return m
			}
			// Every item the template reads (consul-template's nomadVar
			// answers an empty value for a missing one).
			m := map[string]item{}
			for _, k := range regexp.MustCompile(`\.([A-Z][A-Z0-9_]+)\.Value`).FindAllStringSubmatch(edgeCaddyfile(t), -1) {
				m[k[1]] = item{}
			}
			for k, v := range vars {
				m[k] = item{v}
			}
			return m
		},
		"services": func() []map[string]any {
			var out []map[string]any
			for _, n := range cat.order {
				var tags []string
				for _, in := range cat.svcs[n] {
					for _, tg := range in.Tags {
						if !slices.Contains(tags, tg) {
							tags = append(tags, tg)
						}
					}
				}
				out = append(out, map[string]any{"Name": n, "Tags": tags})
			}
			return out
		},
		"service": func(q string) []edgeInst {
			name, any := strings.CutSuffix(q, "|any")
			var out []edgeInst
			for _, in := range cat.svcs[name] {
				if any || in.Status == "passing" {
					out = append(out, in)
				}
			}
			return out
		},
		"scratch":         func() *edgeScratch { return sc },
		"regexMatch":      func(re, s string) bool { return regexp.MustCompile(re).MatchString(s) },
		"regexReplaceAll": func(re, repl, s string) string { return regexp.MustCompile(re).ReplaceAllString(s, repl) },
		"split":           func(sep, s string) []string { return strings.Split(s, sep) },
		"replaceAll":      func(old, new, s string) string { return strings.ReplaceAll(s, old, new) },
		"trimSpace":       strings.TrimSpace,
		"toLower":         strings.ToLower,
		"contains":        func(v string, l []string) bool { return slices.Contains(l, v) },
		"add":             func(b, a any) int64 { return toI64(a) + toI64(b) },
		"subtract":        func(b, a any) int64 { return toI64(a) - toI64(b) },
		"multiply":        func(b, a any) int64 { return toI64(a) * toI64(b) },
		"divide":          func(b, a any) int64 { return toI64(a) / toI64(b) },
		"modulo":          func(b, a any) int64 { return toI64(a) % toI64(b) },
		"loop": func(n any) []int64 {
			out := make([]int64, toI64(n))
			for i := range out {
				out[i] = int64(i)
			}
			return out
		},
		"parseInt": func(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n },
		"toJSON":   func(v any) string { b, _ := json.Marshal(v); return string(b) },
	}
	tp, err := template.New("Caddyfile").Funcs(fns).Parse(edgeCaddyfile(t))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tp.Execute(&b, nil); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Count(out, "{")-strings.Count(out, "}") != 0 {
		t.Fatalf("unbalanced braces:\n%s", out)
	}
	if p := os.Getenv("FLOTILA_EDGE_DUMP"); p != "" {
		os.WriteFile(p+"/"+strings.ReplaceAll(t.Name(), "/", "_")+".Caddyfile", []byte(out), 0o644)
	}
	return out
}

// edgeSite cuts a site's block out of a Caddyfile.
func edgeSite(t *testing.T, caddyfile, domain string) string {
	t.Helper()
	_, rest, ok := strings.Cut(caddyfile, "\n"+domain+" {\n")
	if !ok {
		t.Fatalf("no site %s in:\n%s", domain, caddyfile)
	}
	site, _, _ := strings.Cut(rest, "\n}\n")
	return site
}

// A reload closes every open websocket of a proxy without a close delay: each
// proxy to an app's instances (they stream) needs one.
func TestEdgeKeepsStreams(t *testing.T) {
	b, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	streams := strings.Count(string(b), "flush_interval -1\n")
	if kept := strings.Count(string(b), "stream_close_delay 24h\n"); streams == 0 || kept != streams {
		t.Errorf("%d streaming proxies, %d keep their streams on a reload", streams, kept)
	}
}
