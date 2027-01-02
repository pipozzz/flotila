package server

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestDesiredAppAndDiff(t *testing.T) {
	cur := &app.App{ID: "s--production--blog", Name: "blog", Project: "s", Environment: "production", Image: "ghost:5.1",
		Env:       map[string]string{"SECRET": "x", "OLD": "1"},
		Databases: []app.DBLink{{DB: "s--production--db", Name: "db", Kind: "postgres", Env: "DATABASE_URL"}},
		Services:  []app.Service{{Name: "web", Port: 2368, Count: 2, CPU: 200, MemoryMB: 256, Health: "/"}}}
	dbIDs := map[string]string{"production/db": "s--production--db"}
	kinds := map[string]string{"s--production--db": "postgres"}

	// The export of the app plans to no change.
	entry := canonApp(cur, "")
	for k := range cur.Env {
		entry["env"].(map[string]any)[k] = nil
	}
	var e map[string]any
	remarshal(entry, &e)
	_, want, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds)
	if err != nil {
		t.Fatal(err)
	}
	if f := diff(canonApp(cur, ""), canonApp(want, "")); len(f) != 0 {
		t.Fatalf("round trip differs: %v", f)
	}

	// Changes: image, one env value, a removed env key, count left out (default).
	remarshal(map[string]any{"image": "ghost:5.2", "env": map[string]any{"SECRET": nil, "NEW": 3},
		"databases": []any{map[string]any{"db": "db"}}, "services": []any{map[string]any{"name": "web", "port": 2368}}}, &e)
	body, want, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds)
	if err != nil {
		t.Fatal(err)
	}
	if got := body["env"].(map[string]any); got["SECRET"] != "x" || got["NEW"] != "3" {
		t.Fatalf("env body: %v", got)
	}
	got := diff(canonApp(cur, ""), canonApp(want, ""))
	if exp := []string{"env.NEW", "env.OLD", "image"}; !reflect.DeepEqual(got, exp) {
		t.Fatalf("diff %v, want %v", got, exp)
	}

	// null for a value that does not exist, and an unknown database.
	remarshal(map[string]any{"image": "x", "env": map[string]any{"NOPE": nil}, "services": []any{map[string]any{"name": "web"}}}, &e)
	if _, _, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds); err == nil {
		t.Fatal("null env without a current value: no error")
	}
	remarshal(map[string]any{"image": "x", "databases": []any{map[string]any{"db": "other"}}, "services": []any{map[string]any{"name": "web"}}}, &e)
	if _, _, err := desiredApp(e, cur, cur.ID, "s", "production", "blog", dbIDs, kinds); err == nil {
		t.Fatal("unknown database: no error")
	}
}

func TestDesiredGroup(t *testing.T) {
	cur := &app.EnvGroup{Project: "s", Name: "mail", Description: "mail", Env: map[string]string{"HOST": "smtp", "PASS": "x", "OLD": "1"}}

	// The export plans to no change.
	var f app.EnvGroupFile
	remarshal(exportGroup(cur), &f)
	want, err := desiredGroup(f, cur, "s", "", "mail")
	if err != nil {
		t.Fatal(err)
	}
	if d := diff(canonGroup(cur), canonGroup(want)); len(d) != 0 {
		t.Fatalf("round trip differs: %v", d)
	}

	// A kept secret, a new number, a removed key, a new description.
	f = app.EnvGroupFile{}
	remarshal(map[string]any{"description": "Mail", "env": map[string]any{"PASS": nil, "HOST": "smtp", "PORT": 587}}, &f)
	if want, err = desiredGroup(f, cur, "s", "", "mail"); err != nil {
		t.Fatal(err)
	}
	if want.Env["PASS"] != "x" || want.Env["PORT"] != "587" {
		t.Fatalf("env %v", want.Env)
	}
	if got, exp := diff(canonGroup(cur), canonGroup(want)), []string{"description", "env.OLD", "env.PORT"}; !reflect.DeepEqual(got, exp) {
		t.Fatalf("diff %v, want %v", got, exp)
	}

	// null without a current value, a map value, a bad key.
	for _, env := range []map[string]any{{"NOPE": nil}, {"X": map[string]any{"a": 1}}, {"1BAD": "x"}} {
		f = app.EnvGroupFile{}
		remarshal(map[string]any{"env": env}, &f)
		if _, err := desiredGroup(f, cur, "s", "", "mail"); err == nil {
			t.Fatalf("env %v: no error", env)
		}
	}
	if groupID("s", "", "mail") != "s/mail" || groupID("s", "prod", "mail") != "s/prod/mail" {
		t.Fatal("groupID")
	}
}

// A plain basic auth password (a template's param) plans like the save:
// hashed, the same password keeping the current hash (#630).
func TestDesiredAppBasicAuth(t *testing.T) {
	entry := func(pw string) map[string]any {
		var e map[string]any
		remarshal(map[string]any{"image": "rss:1", "services": []any{map[string]any{"name": "web", "port": 80,
			"domains": []any{"rss.example.com"}, "basic_auth": []any{map[string]any{"user": "ops", "password": pw}}}}}, &e)
		return e
	}
	// A new app: refused before as "password not hashed".
	body, want, err := desiredApp(entry("correct horse"), nil, "s--production--rss", "s", "production", "rss", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if h := want.Services[0].BasicAuth[0]; h.PasswordHash == "" || h.Password != "" {
		t.Fatalf("not hashed: %+v", h)
	}
	if b := body["services"].([]any)[0].(map[string]any)["basic_auth"].([]any)[0].(map[string]any); b["password"] != "correct horse" {
		t.Fatalf("body lost the password: %v", b)
	}
	cur := want
	// The same password again: no change.
	if _, w, err := desiredApp(entry("correct horse"), cur, cur.ID, "s", "production", "rss", nil, nil); err != nil {
		t.Fatal(err)
	} else if f := diff(canonApp(cur, ""), canonApp(w, "")); len(f) != 0 {
		t.Fatalf("same password plans %v", f)
	}
	// Another one: a change.
	if _, w, err := desiredApp(entry("another horse"), cur, cur.ID, "s", "production", "rss", nil, nil); err != nil {
		t.Fatal(err)
	} else if f := diff(canonApp(cur, ""), canonApp(w, "")); len(f) == 0 {
		t.Fatal("new password plans no change")
	}
	if _, _, err := desiredApp(entry("short"), nil, "s--production--rss", "s", "production", "rss", nil, nil); err == nil {
		t.Fatal("short password: no error")
	}
}

// An emptied list of a project's settings reaches its PUT, which keeps a
// missing one (#913).
func TestProjectBodyEmptyLists(t *testing.T) {
	for _, tc := range []struct {
		file string
		want bool
	}{{`{"protected":[],"freezes":[],"policies":[]}`, true}, {`{}`, false}} {
		var d struct {
			Protected []app.ProtectedEnv `json:"protected"`
			Freezes   []app.Freeze       `json:"freezes"`
			Policies  []app.Policy       `json:"policies"`
		}
		if err := json.Unmarshal([]byte(tc.file), &d); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(app.Project{Name: "p", Protected: d.Protected, Freezes: d.Freezes, Policies: d.Policies})
		var got map[string]any
		json.Unmarshal(b, &got)
		for _, k := range []string{"protected", "freezes", "policies"} {
			if _, ok := got[k]; ok != tc.want {
				t.Errorf("%s: %s sent: %v (%s)", tc.file, k, ok, b)
			}
		}
	}
}

// domains: [auto] in a file passes the plan's validation; the name is
// worked out after it.
func TestDesiredAppAutoDomain(t *testing.T) {
	var e map[string]any
	remarshal(map[string]any{"image": "web:1", "services": []any{map[string]any{"name": "web", "port": 80, "domains": []any{"auto"}}}}, &e)
	_, want, err := desiredApp(e, nil, "s--production--web", "s", "production", "web", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := want.Services[0].Domains; len(got) != 1 || got[0] != "auto" {
		t.Fatalf("domains %v", got)
	}
}

// {} in the file removes a setting: it goes to the PUT as {} (a missing one
// is kept there) and is compared and checked as nothing.
func TestDropEmptySettings(t *testing.T) {
	p := app.Project{Name: "shop", Environments: []string{"prod"}, Budget: &app.Budget{}, Terminal: &app.TerminalPolicy{}, Signatures: &app.SignaturePolicy{},
		Access: &app.AccessPolicy{}, Digest: &app.Digest{}, Pipeline: &app.Pipeline{}, Costs: &app.CostSettings{}}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"budget", "terminal", "signatures", "access", "digest", "pipeline", "costs"} {
		if !strings.Contains(string(b), `"`+k+`":{`) {
			t.Errorf("%s is not in the PUT: %s", k, b)
		}
	}
	dropEmptySettings(&p)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if doc := projectDoc(&p); len(doc) != 1 {
		t.Errorf("left: %v", doc)
	}
}

// Export writes every setting of a project a PUT takes: a new field of
// app.Project belongs in projectDoc (and ProjectFile) too.
func TestProjectDocCoversProject(t *testing.T) {
	notInFile := map[string]string{"name": "project", "environments": "their own part", "archived": "its routes only", "unarchived": "its routes only"}
	days := 3
	p := &app.Project{Description: "d", Previews: &app.Previews{}, Quota: &app.Quota{}, Protected: []app.ProtectedEnv{{}}, Freezes: []app.Freeze{{}},
		Signatures: &app.SignaturePolicy{PublicKey: "ours"}, Policies: []app.Policy{{}}, Access: &app.AccessPolicy{}, Budget: &app.Budget{}, Terminal: &app.TerminalPolicy{},
		Digest: &app.Digest{}, Backups: &app.BackupPolicy{}, Secrets: &app.SecretAge{}, TrashDays: &days, IdleDays: &days, Pipeline: &app.Pipeline{},
		Logs: &app.ProjectLogs{Exclude: []app.LogExclusion{{}}}, Costs: &app.CostSettings{}, Builds: &app.BuildSettings{}}
	doc := projectDoc(p)
	for typ, i := reflect.TypeFor[app.Project](), 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "-" || notInFile[name] != "" {
			continue
		}
		if _, ok := doc[name]; !ok {
			t.Errorf("%s: not exported", name)
		}
	}
	file := map[string]bool{}
	for typ, i := reflect.TypeFor[app.ProjectFile](), 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		file[name] = true
	}
	for k := range doc {
		if !file[k] {
			t.Errorf("%s: exported, but the file does not take it", k)
		}
	}
	if doc["signatures"].(*app.SignaturePolicy).PublicKey != "" || p.Signatures.PublicKey == "" {
		t.Error("the cluster's own public key belongs in the record, not in the file")
	}
}
