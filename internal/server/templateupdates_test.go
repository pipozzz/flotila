package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

const tmplV1 = `
name: demo
version: "1.0.0"
params:
  - {name: domain, required: true}
  - {name: tag, default: "1.0"}
  - {name: secret_key, secret: true}
apps:
  "${name}":
    image: "nginx:${tag}"
    env: {SECRET_KEY: "${secret_key}", MODE: prod}
    services:
      - {name: web, port: 80, domains: ["${domain}"], memory_mb: 256}
      - {name: old, command: [sleep, infinity], env: {OLD_SECRET: s3cr3t-old}}
`

const tmplV2 = `
name: demo
version: "1.1.0"
params:
  - {name: domain, required: true}
  - {name: tag, default: "1.1"}
  - {name: secret_key, secret: true}
apps:
  "${name}":
    image: "nginx:${tag}"
    env: {SECRET_KEY: "${secret_key}", MODE: prod, NEW_KEY: "on", TOKEN: "${secret_key}-x"}
    services:
      - {name: web, port: 80, domains: ["${domain}"], memory_mb: 512}
      - {name: worker, command: [work]}
`

func mustTemplate(t *testing.T, src string) *templates.Template {
	t.Helper()
	tp, err := templates.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	tp.Ref, tp.Source = tp.Name, "custom"
	return tp
}

func TestTemplateUpdateDiff(t *testing.T) {
	v1, v2 := mustTemplate(t, tmplV1), mustTemplate(t, tmplV2)
	values := map[string]string{"domain": "shop.example.com", "tag": "1.0"}
	_, apps, _, err := v1.Expand("shop", values)
	if err != nil {
		t.Fatal(err)
	}
	id := app.MakeID("p", "prod", "shop")
	_, cur, err := desiredApp(apps["shop"], nil, id, "p", "prod", "shop", map[string]string{}, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	secret := cur.Env["SECRET_KEY"]
	if len(secret) != 64 {
		t.Fatalf("secret %q", secret)
	}
	params, secrets := v1.RecordParams(values)
	if len(params) != 1 || params["domain"] == "" || !slices.Equal(secrets, []string{"secret_key"}) {
		t.Fatalf("recorded %v %v (the default tag is not kept, secrets by name only)", params, secrets)
	}
	o := &store.TemplateOrigin{App: id, Ref: "demo", Version: "1.0.0", Instance: "shop", Key: "shop", Params: params, Secrets: secrets}
	x1, err := expandFor(v1, o, cur)
	if err != nil {
		t.Fatal(err)
	}
	o.SpecHash, o.Hashes = x1.specHash, flatHashes(x1.flat)
	for k := range o.Hashes {
		if strings.Contains(k, secret) {
			t.Fatal("a secret in a path")
		}
	}
	// Same version: nothing to offer.
	if d := tmplDiff(o.Hashes, tmplFlatten(appDoc(cur), false), x1.flat, appDoc(cur), x1.doc); len(d) != 0 {
		t.Fatalf("unchanged template: %+v", d)
	}
	cur.Services[0].MemoryMB = 384 // the user's change

	x2, err := expandFor(v2, o, cur)
	if err != nil {
		t.Fatal(err)
	}
	if ver, ok := behind(o, x2); !ok || ver != "1.1.0" {
		t.Fatalf("behind %q %v", ver, ok)
	}
	d := tmplDiff(o.Hashes, tmplFlatten(appDoc(cur), false), x2.flat, appDoc(cur), x2.doc)
	got := map[string]tmplChange{}
	for _, c := range d {
		got[c.Path] = c
	}
	want := map[string]string{ // path → kind
		"image": "changed", "env.NEW_KEY": "added", "env.TOKEN": "added", "labels.template-version": "changed",
		"services[web].memory_mb": "changed", "services[worker]": "added", "services[old]": "removed",
	}
	for p, k := range want {
		if got[p].Kind != k {
			t.Errorf("%s: %+v, want %s", p, got[p], k)
		}
	}
	if len(got) != len(want) {
		t.Errorf("changes %v", d)
	}
	if c := got["services[web].memory_mb"]; !c.UserChanged || c.Default || c.From != "384" || c.To != "512" {
		t.Errorf("user's change: %+v", c)
	}
	if c := got["env.NEW_KEY"]; !c.Hidden || c.To != "" || !c.Default {
		t.Errorf("env values are never shown: %+v", c)
	}
	if c := got["env.TOKEN"]; !c.Secret || c.Default || c.To != "" {
		t.Errorf("a new secret is never generated: %+v", c)
	}
	if c := got["image"]; c.To != `"nginx:1.1"` || !c.Default {
		t.Errorf("image follows the new default tag: %+v", c)
	}
	if c := got["services[old]"]; strings.Contains(c.From, "s3cr3t") || !strings.Contains(c.From, "sleep") {
		t.Errorf("a dropped service's env values are never shown: %+v", c)
	}
	if c := got["services[worker]"]; !c.Item || !c.Default {
		t.Errorf("new service: %+v", c)
	}

	// A dropped entry the user added to is theirs: not removed by default.
	mine := tCopy(cur)
	mine.Service("old").Env = map[string]string{"MINE": "x"}
	for _, c := range tmplDiff(o.Hashes, tmplFlatten(appDoc(mine), false), x2.flat, appDoc(mine), x2.doc) {
		if c.Path == "services[old]" && (!c.UserChanged || c.Default) {
			t.Errorf("customised entry: %+v", c)
		}
	}

	var chosen []tmplChange
	for _, c := range d {
		if c.Default {
			chosen = append(chosen, c)
		}
	}
	curDoc := appDoc(cur)
	patch := mergeDiff(curDoc, tmplApply(curDoc, chosen), true)
	if _, ok := patch["env"].(map[string]any)["SECRET_KEY"]; ok {
		t.Fatalf("patch touches the secret: %v", patch)
	}
	body, err := mergedApp(cur, patch)
	if err != nil {
		t.Fatal(err)
	}
	var after app.App
	if err := json.Unmarshal(body, &after); err != nil {
		t.Fatal(err)
	}
	if after.Image != "nginx:1.1" || after.Env["SECRET_KEY"] != secret || after.Env["NEW_KEY"] != "on" || after.Env["MODE"] != "prod" {
		t.Errorf("after: %s %v", after.Image, after.Env)
	}
	if _, ok := after.Env["TOKEN"]; ok {
		t.Error("TOKEN needs the secret: not applied")
	}
	if after.Service("web").MemoryMB != 384 || after.Service("worker") == nil || after.Service("old") != nil {
		t.Errorf("services: %+v", after.Services)
	}
	if after.Labels["template-version"] != "1.1.0" {
		t.Errorf("labels %v", after.Labels)
	}

	// After the update the newer version is the baseline: the memory the
	// user kept is theirs, and so is the secret setting left out.
	o.Version, o.SpecHash, o.Hashes = x2.t.Version, x2.specHash, flatHashes(x2.flat)
	after.ID, after.Project, after.Environment, after.Name = id, "p", "prod", "shop"
	if d := tmplDiff(o.Hashes, tmplFlatten(appDoc(&after), false), x2.flat, appDoc(&after), x2.doc); len(d) != 0 {
		t.Errorf("after the update: %+v", d)
	}
}

func TestTemplatePathOps(t *testing.T) {
	doc := map[string]any{"services": []any{map[string]any{"name": "web", "count": 1.0}}}
	p := tPath{{Key: "services"}, {Key: "web", Item: true}, {Key: "env"}, {Key: "A"}}
	if p.String() != "services[web].env.A" || !p.secretPath() {
		t.Fatal(p.String())
	}
	tSet(doc, p, "x")
	if v, ok := tResolve(doc, p); !ok || v != "x" {
		t.Fatalf("set: %v", doc)
	}
	tDelete(doc, p[:2])
	if _, ok := tResolve(doc, p[:2]); ok {
		t.Fatalf("delete: %v", doc)
	}
	// Lists of unnamed values are one setting; duplicate names too.
	flat := tmplFlatten(map[string]any{"services": []any{map[string]any{"name": "a", "domains": []any{"x", "y"}}},
		"cron": []any{map[string]any{"name": "c"}, map[string]any{"name": "c"}}, "id": "skip"}, false)
	if _, ok := flat["services[a].domains"]; !ok || flat["cron"].JS == "" || len(flat) != 3 {
		t.Fatalf("flat %v", flat)
	}
}
