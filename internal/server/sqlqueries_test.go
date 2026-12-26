package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestQueryPlaceholders(t *testing.T) {
	for _, c := range []struct {
		kind, text string
		want       string
	}{
		{"postgres", "SELECT * FROM t WHERE id = :id AND name = :name", "[id name]"},
		{"postgres", "SELECT x::int, y::text FROM t WHERE a = :a", "[a]"},
		{"postgres", "SELECT ':no', \":no\", E'\\':no', $$ :no $$, $tag$ :no $tag$ -- :no\n, /* :no */ :yes", "[yes]"},
		{"postgres", "SELECT arr[1:n] FROM t WHERE x=:x", "[x]"},
		{"postgres", "SELECT 'it''s :no' , :p", "[p]"},
		{"mysql", "SET @a := 1; SELECT * FROM t WHERE a = :a # :no\n -- :no\n AND `:no` = \":no\" AND '\\':no' = 'x'", "[a]"},
		{"mysql", "SELECT 1--:a", "[a]"}, // -- without a space is not a comment in mysql
		{"redis", "GET user:42", "[]"},
		{"redis", "HGET :key field", "[key]"},
		{"redis", `GET ":no" ':no'`, "[]"},
		{"postgres", "SELECT ':unterminated", "[]"},
	} {
		var got []string
		for _, p := range queryPlaceholders(c.kind, c.text) {
			got = append(got, p.name)
		}
		if g := fmt.Sprint(got); g != c.want && !(c.want == "[]" && len(got) == 0) {
			t.Errorf("%s %q: %s, want %s", c.kind, c.text, g, c.want)
		}
	}
}

func TestQueryLiteral(t *testing.T) {
	for _, c := range []struct {
		kind, typ, v, want string
		ok                 bool
	}{
		{"postgres", "int", " 42 ", "42", true},
		{"postgres", "int", "-5", "(-5)", true},
		{"postgres", "int", "1; DROP TABLE x", "", false},
		{"postgres", "int", "1.5", "", false},
		{"postgres", "float", "-1.25", "(-1.25)", true},
		{"postgres", "float", "NaN", "", false},
		{"postgres", "float", "-0", "0", true},
		{"postgres", "float", "-0.0", "0", true},
		{"postgres", "int", "-0", "0", true},
		{"postgres", "float", "1e400", "", false},
		{"postgres", "bool", "yes", "", false},
		{"postgres", "bool", "1", "TRUE", true},
		{"postgres", "string", `it's \ ok`, `E'it''s \\ ok'`, true},
		{"postgres", "string", "a\x00b", "", false},
		{"mysql", "string", `x' OR 1=1 -- \`, `'x'' OR 1=1 -- \\'`, true},
		{"mariadb", "string", `\'`, `'\\'''`, true},
		{"redis", "string", `a "b" \c`, `"a \"b\" \\c"`, true},
		{"redis", "int", "-3", "-3", true},
		{"redis", "bool", "false", "false", true},
		{"postgres", "date", "x", "", false},
	} {
		got, err := queryLiteral(c.kind, c.typ, c.v)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("%s %s %q: %q %v, want %q ok %v", c.kind, c.typ, c.v, got, err, c.want, c.ok)
		}
	}
	// A redis string literal reads back as the one word it was.
	for _, v := range []string{`a "b" \c`, "two words", `\"`, "new\nline", ""} {
		lit, _ := queryLiteral("redis", "string", v)
		words, err := splitCommand("GET " + lit)
		if err != nil || len(words) != 2 || words[1] != v {
			t.Errorf("redis %q: %q %v", v, words, err)
		}
	}
}

func TestBindQueryParams(t *testing.T) {
	params := []store.QueryParam{{Name: "id", Type: "int"}, {Name: "who", Type: "string", Default: "ana"}}
	got, err := bindQueryParams("postgres", "SELECT * FROM t WHERE id = :id AND n = :who OR m = :who", params, map[string]string{"id": "7"})
	if err != nil || got != "SELECT * FROM t WHERE id = 7 AND n = E'ana' OR m = E'ana'" {
		t.Errorf("bind: %q %v", got, err)
	}
	if _, err := bindQueryParams("postgres", "SELECT :id, :who", params, nil); err == nil {
		t.Error("a parameter without value or default was bound")
	}
	if _, err := bindQueryParams("postgres", "SELECT :id, :who", params, map[string]string{"id": "1", "x": "2"}); err == nil {
		t.Error("an unknown parameter was taken")
	}
	got, _ = bindQueryParams("postgres", "SELECT 10-:id", params[:1], map[string]string{"id": "-1"})
	if got != "SELECT 10-(-1)" {
		t.Errorf("negative: %q", got)
	}
	// A value cannot leave its literal.
	got, _ = bindQueryParams("mysql", "SELECT * FROM t WHERE n = :who", params[1:], map[string]string{"who": `\' OR 1=1 #`})
	if got != `SELECT * FROM t WHERE n = '\\'' OR 1=1 #'` {
		t.Errorf("mysql: %q", got)
	}
	if ph := queryPlaceholders("mysql", got); len(ph) != 0 {
		t.Errorf("bound text has placeholders: %v", ph)
	}
}

func TestValidQueryParams(t *testing.T) {
	for _, c := range []struct {
		text   string
		params []store.QueryParam
		ok     bool
	}{
		{"SELECT :a", []store.QueryParam{{Name: "a", Type: "int"}}, true},
		{"SELECT :a", []store.QueryParam{{Name: "a"}}, true}, // string by default
		{"SELECT :a", nil, false},
		{"SELECT 1", []store.QueryParam{{Name: "a", Type: "int"}}, false},
		{"SELECT :a", []store.QueryParam{{Name: "a", Type: "int"}, {Name: "a", Type: "int"}}, false},
		{"SELECT :a", []store.QueryParam{{Name: "a", Type: "time"}}, false},
		{"SELECT :a", []store.QueryParam{{Name: "a", Type: "int", Default: "x"}}, false},
		{"SELECT :a", []store.QueryParam{{Name: "a", Type: "int", Default: "3"}}, true},
		{"SELECT 1", []store.QueryParam{{Name: "1a", Type: "int"}}, false},
	} {
		if err := validQueryParams("postgres", c.text, c.params); (err == nil) != c.ok {
			t.Errorf("%q %+v: %v, want ok %v", c.text, c.params, err, c.ok)
		}
	}
}

func TestValidSavedQuery(t *testing.T) {
	d := &app.Database{ID: "shop--prod--pg", Project: "shop", Kind: "postgres"}
	viewer := identity{Name: "vic", Role: auth.Viewer, base: auth.Viewer, baseIn: []string{"shop"}}
	deployer := identity{Name: "dee", Role: auth.Deployer, base: auth.Deployer, baseIn: []string{"shop"}}
	ci := identity{Name: "ci:shop/deploy", Role: auth.Deployer, base: auth.Deployer, baseIn: []string{"shop"}}
	for _, c := range []struct {
		name string
		id   identity
		req  saveQueryReq
		ok   bool
	}{
		{"own", viewer, saveQueryReq{Name: "x", SQL: "SELECT 1"}, true},
		{"shared by viewer", viewer, saveQueryReq{Name: "x", SQL: "SELECT 1", Shared: true}, false},
		{"shared by deployer", deployer, saveQueryReq{Name: "x", SQL: "SELECT 1", Shared: true, Scope: "kind"}, true},
		{"own by ci", ci, saveQueryReq{Name: "x", SQL: "SELECT 1"}, false},
		{"shared by ci", ci, saveQueryReq{Name: "x", SQL: "SELECT 1", Shared: true}, true},
		{"meta-command", deployer, saveQueryReq{Name: "x", SQL: `\! sh`}, false},
		{"bad scope", deployer, saveQueryReq{Name: "x", SQL: "SELECT 1", Scope: "all"}, false},
		{"no name", deployer, saveQueryReq{SQL: "SELECT 1"}, false},
		{"no sql", deployer, saveQueryReq{Name: "x"}, false},
		{"long sql", deployer, saveQueryReq{Name: "x", SQL: "SELECT '" + strings.Repeat("a", sqlQueryTextMax) + "'"}, false},
		{"undeclared", deployer, saveQueryReq{Name: "x", SQL: "SELECT :a"}, false},
	} {
		q, err := validSavedQuery(c.id, d, c.req)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
		if err == nil {
			if c.req.Scope == "kind" && q.Database != "" || c.req.Scope == "" && q.Database != d.ID || c.req.Shared && q.Project != "shop" {
				t.Errorf("%s: %+v", c.name, q)
			}
		}
	}
	if _, err := validSavedQuery(deployer, &app.Database{ID: "x", Project: "shop", Kind: "mongodb"}, saveQueryReq{Name: "x", SQL: "db.x.find()"}); err == nil {
		t.Error("a mongodb query was saved")
	}
}

func TestQueryLibrary(t *testing.T) {
	for _, kind := range []string{"postgres", "mysql", "mariadb", "redis", "valkey"} {
		lib := queryLibrary(kind)
		if len(lib) < 4 {
			t.Errorf("%s: %d queries", kind, len(lib))
		}
		seen := map[string]bool{}
		for _, q := range lib {
			if seen[q.ID] || !strings.HasPrefix(q.ID, "builtin-") || q.Write || !q.Builtin || q.Kind != kind {
				t.Errorf("%s: %+v", kind, q)
			}
			seen[q.ID] = true
			params := append([]store.QueryParam(nil), q.Params...)
			if err := validQueryParams(kind, q.SQL, params); err != nil {
				t.Errorf("%s %s: %v", kind, q.ID, err)
			}
			if err := consoleClientCommand(kind, q.SQL); err != nil {
				t.Errorf("%s %s: %v", kind, q.ID, err)
			}
			if kind == "redis" || kind == "valkey" {
				w, _ := splitCommand(q.SQL)
				if !redisReadCommands[strings.ToUpper(w[0])] {
					t.Errorf("%s %s: not a read command", kind, q.ID)
				}
			}
		}
		if !seen["builtin-replication-status"] {
			t.Errorf("%s: no replication status", kind)
		}
	}
}

func TestQueryFor(t *testing.T) {
	d := &app.Database{ID: "shop--prod--pg", Project: "shop", Kind: "postgres"}
	for _, c := range []struct {
		q  store.SavedQuery
		ok bool
	}{
		{store.SavedQuery{Kind: "postgres", Database: d.ID}, true},
		{store.SavedQuery{Kind: "postgres"}, true},
		{store.SavedQuery{Kind: "mysql"}, false},
		{store.SavedQuery{Kind: "postgres", Database: "shop--prod--other"}, false},
		{store.SavedQuery{Kind: "postgres", Shared: true, Project: "shop"}, true},
		{store.SavedQuery{Kind: "postgres", Shared: true, Project: "other"}, false},
	} {
		if queryFor(c.q, d) != c.ok {
			t.Errorf("%+v: want %v", c.q, c.ok)
		}
	}
}

func FuzzBindQueryParams(f *testing.F) {
	f.Add("postgres", "SELECT * FROM t WHERE a = :v AND b = ':v'", `x' OR '1'='1`)
	f.Add("mysql", "SELECT :v # :v", `\'`)
	f.Add("redis", "GET :v", `a" b`)
	f.Fuzz(func(t *testing.T, kind, text, v string) {
		switch kind {
		case "postgres", "mysql", "mariadb", "redis":
		default:
			return
		}
		ph := queryPlaceholders(kind, text)
		if len(ph) == 0 || len(text) > 2000 {
			return
		}
		params := []store.QueryParam{}
		seen := map[string]bool{}
		for _, p := range ph {
			if !seen[p.name] {
				seen[p.name] = true
				params = append(params, store.QueryParam{Name: p.name, Type: "string"})
			}
		}
		vals := map[string]string{}
		for _, p := range params {
			vals[p.Name] = v
		}
		got, err := bindQueryParams(kind, text, params, vals)
		if err != nil {
			return
		}
		// The values are inside literals: what is outside them is the
		// text's own, so no placeholder count grows from a value.
		if n := len(queryPlaceholders(kind, got)); n > len(ph) {
			t.Fatalf("binding %q into %q added placeholders: %q", v, text, got)
		}
	})
}
