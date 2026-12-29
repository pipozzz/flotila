package render

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// ResolvedAddrsKey is the item of a link variable that holds the text
// around the service address references of each env value (a JSON object
// of env name → segments): the text may carry secrets, so it stays out of
// the job, which names only the services and parts.
const ResolvedAddrsKey = "_addrs"

// AddrsItem is the ResolvedAddrsKey item of addrs.
func AddrsItem(addrs map[string]*app.AddrEnv) string {
	m := map[string][]string{}
	for k, a := range addrs {
		m[k] = a.Segments
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(m)
	return strings.TrimSpace(b.String())
}

// addrExpr is the template expression of a service address part, the
// service instance being e ("." or a variable).
func addrExpr(part, e string) string {
	if e == "." {
		e = ""
	}
	switch part {
	case "host":
		return e + ".Address"
	case "port":
		return e + ".Port"
	case "hostport":
		return fmt.Sprintf(`(printf "%%s:%%d" %s.Address %s.Port)`, e, e)
	}
	return fmt.Sprintf(`(printf "http://%%s:%%d" %s.Address %s.Port)`, e, e)
}

// addrInstances sets $a to the service's healthy instances. While there is
// none, a single one that is still registered stands in: a database that
// restarts in place keeps its address, so its apps keep running instead of
// restarting without the variable and once more with it. Of several (a
// database's members) nobody knows the next primary, so then there is none.
func addrInstances(svc string) string {
	return fmt.Sprintf(`{{ $a := service %[1]q }}{{ if not $a }}{{ $a = service "%[1]s|any" }}{{ if gt (len $a) 1 }}{{ $a = service %[1]q }}{{ end }}{{ end }}`, svc)
}

// addrRange ranges over them.
func addrRange(svc string) string { return addrInstances(svc) + "{{ range $a }}" }

// addrsTemplate renders the env values with service address references
// from the Consul catalog: the first instance (addrInstances) of each service, the
// text around from the link variable at path. A moved instance changes
// the value, so the task restarts (spread over a splay window), like a
// database link.
func addrsTemplate(addrs map[string]*app.AddrEnv, path string) *api.Template {
	var b strings.Builder
	fmt.Fprintf(&b, `{{ with nomadVar %q }}{{ with (index . %q).Value }}{{ $r := parseJSON . }}`, path, ResolvedAddrsKey)
	for _, k := range slices.Sorted(maps.Keys(addrs)) {
		a := addrs[k]
		fmt.Fprintf(&b, `{{ $s := index $r %q }}`, k)
		args := []string{"(index $s 0)"}
		for i, ref := range a.Refs {
			fmt.Fprintf(&b, `%s{{ range $i%d, $e%d := $a }}{{ if eq $i%d 0 }}`, addrInstances(ref.Service), i, i, i)
			args = append(args, addrExpr(ref.Part, fmt.Sprintf("$e%d", i)), fmt.Sprintf("(index $s %d)", i+1))
		}
		fmt.Fprintf(&b, "%s={{ print %s | toJSON }}\n", k, strings.Join(args, " "))
		b.WriteString(strings.Repeat("{{ end }}{{ end }}", len(a.Refs)))
	}
	b.WriteString(`{{ end }}{{ end }}`)
	return &api.Template{
		EmbeddedTmpl: ptr(b.String()),
		DestPath:     ptr("secrets/addrs.env"),
		Envvars:      ptr(true),
		ChangeMode:   ptr("restart"),
		Splay:        ptr(30 * time.Second),
	}
}

// addAddrs gives task the env values of addrs (none: nothing).
func addAddrs(task *api.Task, addrs map[string]*app.AddrEnv, path string) {
	if len(addrs) == 0 {
		return
	}
	task.Templates = append(task.Templates, addrsTemplate(addrs, path))
	consulReader(task)
}
