package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestClickHouseNative(t *testing.T) {
	d := drillDB("clickhouse", "")
	g := DBJob(d).TaskGroups[0]
	if p := g.Networks[0].DynamicPorts; len(p) != 2 || p[0].To != 8123 || p[1].Label != "native" || p[1].To != 9000 ||
		len(g.Services) != 2 || g.Services[1].Name != "shop--production--main--native" || g.Services[1].PortLabel != "native" {
		t.Fatalf("clickhouse ports %+v %+v", p, g.Services)
	}
	if ports := g.Tasks[0].Config["ports"].([]string); len(ports) != 2 || ports[1] != "native" {
		t.Fatalf("ports %v", ports)
	}

	// Links: the HTTP URL, the native URL from the native service, and a
	// native part ranging over it too.
	a := &app.App{ID: "shop--prod--web", Databases: []app.DBLink{{DB: "shop--prod--olap", Name: "olap", Kind: "clickhouse", Env: "CLICKHOUSE_URL",
		EnvParts: map[string]string{"native_hostport": "CH_NATIVE", "host": "CH_HOST"}}}}
	tmpl := *linkTemplate(a, "p").EmbeddedTmpl
	for _, want := range []string{
		`{{ range service "shop--prod--olap" }}CLICKHOUSE_URL={{ printf "http://app:%s@%s:%d/olap" (index $v "shop--prod--olap").Value .Address .Port | toJSON }}`,
		`{{ range service "shop--prod--olap--native" }}CLICKHOUSE_NATIVE_URL={{ printf "clickhouse://app:%s@%s:%d/olap" (index $v "shop--prod--olap").Value .Address .Port | toJSON }}` + "\n{{ end }}",
		"CH_HOST={{ .Address | toJSON }}\n",
		`{{ range service "shop--prod--olap--native" }}CH_NATIVE={{ printf "%s:%d" .Address .Port | toJSON }}`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("link template lacks %s\n%s", want, tmpl)
		}
	}
}
