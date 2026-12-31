package render

import (
	"strings"
	"testing"
	"text/template"

	"github.com/pipozzz/flotila/internal/yamlx"
)

// Docker's requests to the registry's domain must not get nodes banned, nor
// the UI's own requests an admin.
func TestCrowdSecLeavesRegistryOut(t *testing.T) {
	type svc struct{ Tags []string }
	for _, c := range []struct {
		services []svc
		flotila  []svc
		want     string
	}{
		{nil, nil, `["false"]`},
		{[]svc{{[]string{"flotila"}}}, []svc{{[]string{"flotila"}}}, `["false"]`},
		{[]svc{{[]string{"flotila", "flotila.domain=registry.example.com"}}}, nil, `["false","evt.Meta.target_fqdn == 'registry.example.com'"]`},
		{nil, []svc{{[]string{"flotila", "flotila.domain=admin.example.com"}}, {[]string{"flotila", "flotila.domain=admin.example.com"}}},
			`["false","evt.Meta.target_fqdn == 'admin.example.com' && !(evt.Meta.http_status == '401' && evt.Meta.http_verb == 'POST') && (evt.Meta.http_path startsWith '/api/' || evt.Meta.http_path startsWith '/assets/')"]`},
	} {
		tmpl := template.Must(template.New("").Funcs(template.FuncMap{
			"service": func(name string) []svc {
				if name == "flotila|any" {
					return c.flotila
				}
				return c.services
			},
			"contains":   func(sub, s string) bool { return strings.Contains(s, sub) },
			"replaceAll": func(f, to, s string) string { return strings.ReplaceAll(s, f, to) },
		}).Parse(crowdsecRegistry))
		var b strings.Builder
		if err := tmpl.Execute(&b, nil); err != nil {
			t.Fatal(err)
		}
		j, err := yamlx.ToJSON([]byte(b.String()))
		if err != nil || !strings.Contains(strings.NewReplacer(`'`, "'", `": `, `":`, `\u0026`, "&").Replace(string(j)), `"expression":`+c.want) {
			t.Errorf("%v: %v\n%s\n%s", c.services, err, j, b.String())
		}
	}
}
