package paasimport

import (
	"os"
	"testing"

	"github.com/pipozzz/flotila/internal/yamlx"
)

func readSeed(f *testing.F, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		f.Fatal(err)
	}
	return b
}

// FuzzHeroku: a Procfile and app.json convert or fail cleanly, and the
// result renders as a flotila.yaml that reads back.
func FuzzHeroku(f *testing.F) {
	f.Add(readSeed(f, "testdata/rails.Procfile"), readSeed(f, "testdata/rails.app.json"))
	f.Add(readSeed(f, "testdata/node.Procfile"), []byte(nil))
	f.Add([]byte("web: a\nnonsense\nweb: b\n"), []byte(`{"name": "-"}`))
	f.Add([]byte("release: bin/migrate\nworker: bundle exec sidekiq -c ${CONCURRENCY:-5}\n"), []byte(`{"name":"x","env":{"S":{"generator":"secret"},"R":{"required":true},"V":"plain"},"addons":["heroku-postgresql:essential-0",{"plan":"heroku-redis","as":"CACHE"}],"formation":{"web":{"quantity":3,"size":"performance-l"}}}`))
	f.Add([]byte(""), []byte(`{"env": 5, "addons": "x", "formation": []}`))
	f.Add([]byte(":\n: :\n web :x"), []byte(`{"scripts":{"postdeploy":"x"},"buildpacks":[{"url":"heroku/ruby"}],"stack":"heroku-24"}`))
	f.Fuzz(func(t *testing.T, procfile, appJSON []byte) {
		if len(procfile)+len(appJSON) > 64<<10 {
			t.Skip()
		}
		for _, o := range []Options{{}, {Project: "shop", Environment: "production", Repo: "https://github.com/acme/shop", Branch: "main"}} {
			pf, _, err := Heroku(procfile, appJSON, o)
			if err != nil {
				continue
			}
			out, err := YAML(pf, "Heroku")
			if err != nil {
				t.Fatalf("YAML: %v", err)
			}
			if _, err := yamlx.ToJSON(out); err != nil {
				t.Fatalf("flotila.yaml does not read back: %v\n%s", err, out)
			}
		}
	})
}

// FuzzRender: a render.yaml converts or fails cleanly, and the result
// renders as a flotila.yaml that reads back.
func FuzzRender(f *testing.F) {
	f.Add(readSeed(f, "testdata/render.yaml"))
	f.Add(readSeed(f, "testdata/render-projects.yaml"))
	for _, s := range []string{
		"services: [{type: web, name: a}]",
		"services: [",
		"foo: 1",
		"services:\n- type: cron\n  name: c\n  schedule: \"*/5 * * * *\"\n  startCommand: x\n  repo: https://github.com/a/b\n",
		"databases: [{name: db, plan: pro, postgresMajorVersion: \"99\"}]\nservices: [{type: keyvalue, name: kv, ipAllowList: []}]\n",
		"envVarGroups: [{name: g, envVars: [{key: K, generateValue: true}, {key: S, sync: false}]}]\nservices: [{type: worker, name: w, envVars: [{fromGroup: g}, {key: U, fromDatabase: {name: db, property: connectionString}}]}]\n",
		"services: [{type: web, name: a, disk: {mountPath: /d, sizeGB: -1}, numInstances: 1e9, scaling: {minInstances: 5, maxInstances: 1}}]",
		"projects: [{name: p, environments: [{name: production, services: [{type: pserv, name: x, runtime: image, image: {url: nginx}}]}]}]",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		for _, o := range []Options{{}, {Project: "shop", Environment: "production", Repo: "https://github.com/acme/shop", Branch: "main"}} {
			pf, _, err := Render(data, o)
			if err != nil {
				continue
			}
			out, err := YAML(pf, "a Render Blueprint")
			if err != nil {
				t.Fatalf("YAML: %v", err)
			}
			if _, err := yamlx.ToJSON(out); err != nil {
				t.Fatalf("flotila.yaml does not read back: %v\n%s", err, out)
			}
		}
	})
}
