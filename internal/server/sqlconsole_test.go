package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestParseCSVResult(t *testing.T) {
	r := parseCSVResult("id,name\n1,\"a, b\"\n2,\"line\nbreak\"\n", false)
	if !reflect.DeepEqual(r.Columns, []string{"id", "name"}) || len(r.Rows) != 2 || r.Rows[0][1] != "a, b" || r.Rows[1][1] != "line\nbreak" || r.Message != "" {
		t.Fatalf("%+v", r)
	}
	if r := parseCSVResult("INSERT 0 3\n", false); r.Message != "INSERT 0 3" || len(r.Columns) != 0 {
		t.Fatalf("status: %+v", r)
	}
	if r := parseCSVResult("CREATE TABLE\nINSERT 0 2\n", false); r.Message != "INSERT 0 2" || len(r.Columns) != 0 {
		t.Fatalf("statuses: %+v", r)
	}
	if r := parseCSVResult("CREATE TABLE\nid,v\n1,x\n", false); r.Message != "" || len(r.Rows) != 1 || r.Columns[0] != "id" {
		t.Fatalf("status then rows: %+v", r)
	}
	if r := parseCSVResult("CREATE TABLE\n", false); r.Message != "CREATE TABLE" {
		t.Fatalf("create: %+v", r)
	}
	if r := parseCSVResult("ID\n", false); r.Message != "" || r.Columns[0] != "ID" {
		t.Fatalf("one-column header: %+v", r)
	}
	var b strings.Builder
	b.WriteString("n\n")
	for i := range consoleRowsMax + 5 {
		b.WriteString(strings.Repeat("x", i%3+1) + "\n")
	}
	if r := parseCSVResult(b.String(), false); len(r.Rows) != consoleRowsMax || !r.Truncated {
		t.Fatalf("rows %d truncated %v", len(r.Rows), r.Truncated)
	}
}

func TestParseTSVResult(t *testing.T) {
	r := parseTSVResult("id\tnote\n1\ttab\\there\n2\tNULL\n", false)
	if !reflect.DeepEqual(r.Columns, []string{"id", "note"}) || r.Rows[0][1] != "tab\there" || r.Rows[1][1] != "NULL" {
		t.Fatalf("%+v", r)
	}
	if r := parseTSVResult("", false); r.Message != "OK" {
		t.Fatalf("empty: %+v", r)
	}
}

func TestSplitCommand(t *testing.T) {
	for in, want := range map[string][]string{
		`GET user:1`:             {"GET", "user:1"},
		`  hset k "a b" 'c d'  `: {"hset", "k", "a b", "c d"},
		`SET k "say \"hi\""`:     {"SET", "k", `say "hi"`},
		`SET k ""`:               {"SET", "k", ""},
	} {
		got, err := splitCommand(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{``, `   `, `GET "open`} {
		if _, err := splitCommand(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if redisReadCommands["SET"] || redisReadCommands["FLUSHALL"] || redisReadCommands["CONFIG"] || !redisReadCommands["HGETALL"] {
		t.Fatal("read commands")
	}
}

func TestLimitedBuffer(t *testing.T) {
	b := limitedBuffer{max: 5}
	b.Write([]byte("abc"))
	b.Write([]byte("defg"))
	if b.String() != "abcde" || !b.cut {
		t.Fatalf("%q %v", b.String(), b.cut)
	}
}

// TestConsoleClientCommands: what psql or the mysql client would run
// themselves (a shell command in the database's container) never reaches
// them, in either mode; ordinary SQL with backslashes in strings does.
func TestConsoleClientCommands(t *testing.T) {
	for _, c := range []struct {
		kind, sql string
		bad       bool
	}{
		{"postgres", `\! id`, true},
		{"postgres", `\o |id`, true},
		{"postgres", "  \\copy t to program 'id'", true},
		{"postgres", `SELECT E'\\!', 1; \! id`, false}, // sent to the server whole: a syntax error there
		{"mysql", `\! id`, true},
		{"mysql", "SELECT 1;\nsystem id", true},
		{"mariadb", "select 1;\n  SYSTEM id", true},
		{"mariadb", `pager id`, true},
		{"mysql", `SELECT 1 \P id`, true},
		{"mysql", `tee /tmp/x`, true},
		{"mysql", `SELECT 'a\tb', 'c\\', 'd\'e' FROM t WHERE x LIKE 'a\_%'`, false},
		{"mysql", "SELECT system FROM t", false},
		{"mysql", `SELECT '\\!'`, false}, // an escaped backslash, then "!"
		{"redis", `\! id`, false},        // arguments of redis-cli, not a shell
	} {
		if err := consoleClientCommand(c.kind, c.sql); (err != nil) != c.bad {
			t.Errorf("%s %q: %v", c.kind, c.sql, err)
		}
	}

	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	for _, kind := range []string{"postgres", "mysql"} {
		d := &app.Database{ID: "p--prod--" + kind, Name: kind, Kind: kind, Project: "p", Environment: "prod"}
		if err := s.store.PutDB(d); err != nil {
			t.Fatal(err)
		}
		for _, write := range []bool{false, true} {
			body := fmt.Sprintf(`{"sql": %q, "write": %v}`, `\! id`, write)
			r := httptest.NewRequest("POST", "/api/addons/"+d.ID+"/query", strings.NewReader(body))
			r.SetPathValue("name", d.ID)
			r = r.WithContext(context.WithValue(withAuditNote(r).Context(), idKey{}, identity{Name: "admin", Role: auth.Admin, base: auth.Admin, baseAll: true}))
			w := httptest.NewRecorder()
			s.queryDB(w, r)
			if w.Code != 422 || !strings.Contains(w.Body.String(), "not run by the console") {
				t.Errorf("%s write=%v: %d %s", kind, write, w.Code, w.Body)
			}
		}
	}
}
