package dotenv

import (
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	src := "\xef\xbb\xbf# comment\r\n" +
		"\r\n" +
		"PLAIN=hello\r\n" +
		"export EXPORTED=yes\n" +
		"  SPACED = padded value   \n" +
		"TRAILING=v # a comment\n" +
		"HASH=a#b\n" +
		"EMPTY=\n" +
		"EMPTY_COMMENT= # nothing\n" +
		"SINGLE='lit $X \\n # not a comment' # comment\n" +
		"DOUBLE=\"a\\nb\\tc\\\"d\\\\e\\$f\\qg\"\n" +
		"MULTI=\"line1\n" +
		"line2\n" +
		"\"\n" +
		"SQML='one\n" +
		"two'\n" +
		"REF=${{db.DATABASE_URL}}\n" +
		"lower_case=1\n" +
		"export=keyword\n" +
		"URL=postgres://u:p@h/db?x=1\n"
	r := Parse([]byte(src))
	if len(r.Errors) != 0 {
		t.Fatalf("errors: %+v", r.Errors)
	}
	want := map[string]string{
		"PLAIN": "hello", "EXPORTED": "yes", "SPACED": "padded value", "TRAILING": "v", "HASH": "a#b",
		"EMPTY": "", "EMPTY_COMMENT": "", "SINGLE": "lit $X \\n # not a comment",
		"DOUBLE": "a\nb\tc\"d\\e$f\\qg", "MULTI": "line1\nline2\n", "SQML": "one\ntwo",
		"REF": "${{db.DATABASE_URL}}", "lower_case": "1", "export": "keyword", "URL": "postgres://u:p@h/db?x=1",
	}
	if got := r.Env(); !maps.Equal(got, want) {
		t.Fatalf("env:\n got %q\nwant %q", got, want)
	}
	lines := map[string]int{}
	for _, e := range r.Keys() {
		lines[e.Key] = e.Line
	}
	if lines["PLAIN"] != 3 || lines["MULTI"] != 12 || lines["SQML"] != 15 || lines["REF"] != 17 || lines["URL"] != 20 {
		t.Fatalf("lines: %v", lines)
	}
}

func TestParseErrorsAndDuplicates(t *testing.T) {
	src := strings.Join([]string{
		"A=1",           // 1
		"not an assign", // 2
		"1BAD=x",        // 3
		"BAD-NAME=x",    // 4
		"A=2",           // 5
		`Q="open`,       // 6: never closed, the rest is still read
		"B=3",           // 7
		`C="x" junk`,    // 8
		"=nokey",        // 9
		"A=3",           // 10
		strings.Repeat("K", 65) + "=x",
	}, "\n")
	r := Parse([]byte(src))
	var got []int
	for _, e := range r.Errors {
		got = append(got, e.Line)
		if strings.Contains(e.Error, "BAD") || strings.Contains(e.Error, "junk") || strings.Contains(e.Error, "open") {
			t.Errorf("error quotes the file: %q", e.Error)
		}
	}
	if want := []int{2, 3, 4, 6, 8, 9, 11}; !reflect.DeepEqual(got, want) {
		t.Fatalf("error lines %v, want %v (%+v)", got, want, r.Errors)
	}
	if env := r.Env(); !maps.Equal(env, map[string]string{"A": "3", "B": "3"}) {
		t.Fatalf("env %v", env)
	}
	if want := []Duplicate{{Key: "A", Lines: []int{1, 5, 10}}}; !reflect.DeepEqual(r.Duplicates, want) {
		t.Fatalf("duplicates %+v", r.Duplicates)
	}
	if keys := r.Keys(); len(keys) != 2 || keys[0] != (Entry{Key: "B", Line: 7}) || keys[1] != (Entry{Key: "A", Line: 10}) {
		t.Fatalf("keys %+v", keys)
	}
	if err := r.Err(); err == nil || !strings.Contains(err.Error(), "line 2:") || !strings.Contains(err.Error(), "and 4 more") {
		t.Fatalf("err %v", err)
	}
	if Parse([]byte("A=1\n")).Err() != nil {
		t.Fatal("no errors expected")
	}
}

func TestParseEmpty(t *testing.T) {
	for _, src := range []string{"", "\n\n", "# only\n  # comments", "\xef\xbb\xbf"} {
		r := Parse([]byte(src))
		if len(r.Entries)+len(r.Errors)+len(r.Duplicates) != 0 {
			t.Fatalf("%q: %+v", src, r)
		}
	}
}
