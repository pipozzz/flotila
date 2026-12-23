package dotenv

import (
	"maps"
	"strings"
	"testing"
	"unicode/utf8"
)

// quoteEnv writes value as a double-quoted .env value Parse reads back.
func quoteEnv(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)
	return `"` + r.Replace(v) + `"`
}

// FuzzParse: Parse never fails as a whole, reports only valid names and
// lines inside the file, and the entries written back as KEY="value"
// read as the same variables.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"PLAIN=hello\nexport EXPORTED=yes\n  SPACED = padded value   \nTRAILING=v # a comment\n",
		"SINGLE='lit $X \\n # not a comment' # comment\nDOUBLE=\"a\\nb\\tc\\\"d\\\\e\\$f\\qg\"\n",
		"MULTI=\"line1\nline2\n\"\nSQML='one\ntwo'\n",
		"\xef\xbb\xbf# comment\r\nA=1\r\n",
		"REF=${{db.DATABASE_URL}}\nURL=postgres://u:p@h/db?x=1\n",
		"A=1\nA=2\nnot an assign\n1BAD=x\nQ=\"open\nB=3\n",
		"C='x' trailing\nD=\"\\\"",
		"E=\"\\",
		"export=keyword\nexport\tTAB=1\n",
		"=\n==\n#\n",
		"K=\"\"\"\nL=''\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		r := Parse(data)
		lines := strings.Count(string(data), "\n") + 1
		for _, e := range r.Entries {
			if !nameRe.MatchString(e.Key) || e.Line < 1 || e.Line > lines {
				t.Fatalf("entry %q at line %d of %d", e.Key, e.Line, lines)
			}
		}
		for _, e := range r.Errors {
			if e.Line < 1 || e.Line > lines {
				t.Fatalf("error at line %d of %d", e.Line, lines)
			}
		}
		_ = r.Err()
		env := r.Env()
		if len(r.Keys()) != len(env) {
			t.Fatalf("keys %d, env %d", len(r.Keys()), len(env))
		}
		var b strings.Builder
		for _, e := range r.Keys() {
			b.WriteString(e.Key + "=" + quoteEnv(env[e.Key]) + "\n")
		}
		back := Parse([]byte(b.String()))
		if len(back.Errors) > 0 {
			t.Fatalf("written back: %v\n%s", back.Err(), b.String())
		}
		got := back.Env()
		if !maps.Equal(got, env) {
			// Parse reads the file as text: invalid UTF-8 stays as bytes on
			// both sides, so any difference is a bug.
			t.Fatalf("round trip:\n got %q\nwant %q (utf8 %v)", got, env, utf8.Valid(data))
		}
	})
}
