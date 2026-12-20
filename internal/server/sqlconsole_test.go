package server

import (
	"reflect"
	"strings"
	"testing"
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
