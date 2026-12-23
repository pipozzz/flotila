package server

import (
	"archive/tar"
	"bytes"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/tarsafe"
)

// Fuzz targets of the server's parsers and escapers. The seeds run with
// go test; go test -fuzz=^FuzzX$ explores (CONTRIBUTING.md).

// FuzzNotifyTemplate: a channel's template parses or fails cleanly, and
// what renders stays within the output cap without control characters.
func FuzzNotifyTemplate(f *testing.F) {
	for _, s := range []string{
		"{{.Icon}} {{.Title}}\n{{.Message}}",
		`{{if .Resolved}}resolved{{else}}{{upper .Severity}}{{end}}: {{trunc 20 .Name}} {{date "2006-01-02" .Time "Europe/Bratislava"}}`,
		`{{with .Link}}<{{.}}|open>{{end}} {{replace "a" "b" .App}} {{default "-" .Rule}} {{len .Text}} {{index . "Kind"}}`,
		`{{range .Text}}x{{end}}`, `{{define "x"}}y{{end}}`, `{{template "t"}}`, `{{call .Kind}}`, `{{printf "%v" 1}}`,
		`{{.Missing}}`, `{{$x := .Name}}{{$x}}`, `{{print .Text .Text .Text .Text .Text}}`, `{{"\x00"}}`, "{{/* c */}}",
		`{{replace "" "x" .Name}}`, `{{trunc -1 .Name}}`, `{{date .Name .Time}}`, `{{if}}`, `{{`, "", " ",
		`{{block "b" .}}x{{end}}`, `{{break}}`, `{{.Kind.Foo}}`, `{{and 1 0}}{{or 0 "x"}}{{not true}}{{eq 1 1}}{{lt 1 2}}`,
	} {
		f.Add(s, "slack", "deploy_failed", "web: health check failing <!channel> @everyone *x*")
	}
	f.Add("{{.Message}}", "discord", "check_down", "@here [link](https://evil) `code`")
	f.Add("{{.Message}}", "teams", "default", "a|b")
	f.Add("{{.Message}}", "email", "test", "\x1b[31mred\r\nX-Header: y")
	f.Fuzz(func(t *testing.T, src, kind, ev, detail string) {
		if len(src) > 2*tmplMaxBytes || len(detail) > 16<<10 || len(kind) > 32 || len(ev) > 64 {
			t.Skip()
		}
		e := tmplSample(ev)
		e.Detail = detail
		out, err := renderNotifyTemplate(src, kind, e)
		if err != nil {
			return
		}
		if len(out) > tmplMaxOut || !utf8.ValidString(out) {
			t.Fatalf("output of %d bytes, valid UTF-8 %v", len(out), utf8.ValidString(out))
		}
		if i := strings.IndexFunc(out, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }); i >= 0 {
			t.Fatalf("control character in %q", out)
		}
	})
}

// FuzzEscapers: a printed value cannot open markup or mention a channel.
func FuzzEscapers(f *testing.F) {
	for _, s := range []string{"@everyone", "@EVERYONE and @Here", "*bold* _it_ ~s~ `c` [l](u) <x> # h | t", "https://example.com/a?b=c",
		"https://example.com/@x", "http://", "\\*", "@@everyone", "@ever​yone", "a&b<c>d", "<!here>", "&amp;"} {
		f.Add(s)
	}
	slack := tmplEscaper("slack")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 16<<10 {
			t.Skip()
		}
		md := escapeMarkdown(s)
		if !isBareURL(s) {
			for i := 0; i < len(md); i++ {
				switch md[i] {
				case '\\':
					i++
				case '*', '_', '~', '`', '|', '[', ']', '(', ')', '<', '>', '#':
					t.Fatalf("%q: unescaped %q in %q", s, md[i], md)
				}
			}
		}
		low := asciiLower(md)
		for _, m := range []string{"@everyone", "@here", "@channel", "@all"} {
			if strings.Contains(low, m) {
				t.Fatalf("%q: mention %s left in %q", s, m, md)
			}
		}
		sl := slack(s)
		if strings.ContainsAny(sl, "<>") {
			t.Fatalf("%q: slack %q", s, sl)
		}
		for i := strings.IndexByte(sl, '&'); i >= 0; i = nextAmp(sl, i) {
			if rest := sl[i:]; !strings.HasPrefix(rest, "&amp;") && !strings.HasPrefix(rest, "&lt;") && !strings.HasPrefix(rest, "&gt;") {
				t.Fatalf("%q: slack %q has a raw &", s, sl)
			}
		}
	})
}

func nextAmp(s string, i int) int {
	j := strings.IndexByte(s[i+1:], '&')
	if j < 0 {
		return -1
	}
	return i + 1 + j
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// logUnquote reads a LogsQL quoted string written by logQuote.
func logUnquote(t *testing.T, q string) string {
	t.Helper()
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		t.Fatalf("not quoted: %q", q)
	}
	var b strings.Builder
	body := q[1 : len(q)-1]
	for i := 0; i < len(body); i++ {
		switch c := body[i]; c {
		case '\\':
			if i+1 == len(body) {
				t.Fatalf("%q ends in a backslash", q)
			}
			i++
			b.WriteByte(body[i])
		case '"':
			t.Fatalf("%q: unescaped quote", q)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// FuzzLogFilter: a quoted value reads back as itself (control characters
// as spaces), and a project-limited user's filter always keeps to their
// projects and the apps' namespace.
func FuzzLogFilter(f *testing.F) {
	f.Add("", "", "", "web", "", "error", `x" or project:="other`, "")
	f.Add("platform", "shop", "production", "", "", "", "", "")
	f.Add("all", "other", "", "", "", "warn", "a\\", "0123456789abcdef0123456789ABCDEF")
	f.Add("apps", "shop", "x y", "", "web", "info", "\x00\n\"", "nothex")
	f.Fuzz(func(t *testing.T, scope, project, env, appName, service, level, q, trace string) {
		var want strings.Builder
		for _, r := range q { // an invalid byte reads as U+FFFD
			if r < 0x20 {
				r = ' '
			}
			want.WriteRune(r)
		}
		if got := logUnquote(t, logQuote(q)); got != want.String() {
			t.Fatalf("logQuote(%q) reads back as %q", q, got)
		}
		v := url.Values{"scope": {scope}, "project": {project}, "environment": {env}, "app": {appName}, "service": {service}, "level": {level}, "q": {q}, "trace": {trace}}
		filter, err := logFilter(identity{Name: "dev", Role: auth.Deployer, Projects: []string{"shop"}}, v)
		if err != nil {
			return
		}
		if !strings.HasPrefix(filter, `namespace:="default" `) {
			t.Fatalf("filter %q leaves the apps' namespace", filter)
		}
		if !strings.Contains(filter, ` project:in("shop")`) && !strings.Contains(filter, ` project:="shop"`) {
			t.Fatalf("filter %q leaves the user's projects", filter)
		}
	})
}

// FuzzPlainMarkdown: a postmortem's Markdown turns into text without a
// panic, valid UTF-8 in, valid UTF-8 out.
func FuzzPlainMarkdown(f *testing.F) {
	for _, s := range []string{"# Title\n**bold** __b__ `code` [link](https://example.com/x) [bad](javascript:x)", "[a](https://x) [", "######", "***`*", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 64<<10 {
			t.Skip()
		}
		if out := plainMarkdown(s); utf8.ValidString(s) && !utf8.ValidString(out) {
			t.Fatalf("%q: invalid UTF-8 out", s)
		}
	})
}

// tarOf writes entries "<type> <name> [<link>]" as a tar stream.
func tarOf(entries ...string) []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range entries {
		typ, rest, _ := strings.Cut(e, " ")
		name, link, _ := strings.Cut(rest, " ")
		h := &tar.Header{Name: name, Linkname: link, Mode: 0o644, ModTime: time.Unix(1700000000, 0)}
		switch typ {
		case "f":
			h.Typeflag, h.Size = tar.TypeReg, 5
		case "d":
			h.Typeflag = tar.TypeDir
		case "s":
			h.Typeflag = tar.TypeSymlink
		case "h":
			h.Typeflag = tar.TypeLink
		case "c":
			h.Typeflag = tar.TypeChar
		case "x":
			h.Typeflag = tar.TypeXGlobalHeader
			h.PAXRecords = map[string]string{"comment": "x"}
		}
		tw.WriteHeader(h)
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("hello"))
		}
	}
	tw.Close()
	return b.Bytes()
}

// FuzzSanitizeTar: an uploaded tar stream is refused or re-encoded with
// safe names only, and the re-encoded stream passes again unchanged.
func FuzzSanitizeTar(f *testing.F) {
	f.Add(tarOf("d app", "f app/a.txt", "s app/l a.txt", "h app/h app/a.txt"))
	f.Add(tarOf("f ../evil"))
	f.Add(tarOf("f /etc/passwd"))
	f.Add(tarOf("s l /etc", "f l/passwd"))
	f.Add(tarOf("h h ../../x"))
	f.Add(tarOf("c dev"))
	f.Add(tarOf("x g", "f "+strings.Repeat("long/", 40)+"name"))
	f.Add([]byte("not a tar"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		var out bytes.Buffer
		var st tarStats
		if err := sanitizeTar(bytes.NewReader(data), &out, &st); err != nil {
			return
		}
		tr := tar.NewReader(bytes.NewReader(out.Bytes()))
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("own output does not read: %v", err)
			}
			n := strings.TrimSuffix(h.Name, "/")
			if c, ok := tarsafe.Name(n); !ok || c != n {
				t.Fatalf("unsafe name %q in the output", h.Name)
			}
			if h.Typeflag == tar.TypeLink {
				if c, ok := tarsafe.Name(h.Linkname); !ok || c != h.Linkname {
					t.Fatalf("unsafe hard link %q -> %q", h.Name, h.Linkname)
				}
			}
		}
		var again bytes.Buffer
		var st2 tarStats
		if err := sanitizeTar(bytes.NewReader(out.Bytes()), &again, &st2); err != nil {
			t.Fatalf("own output refused: %v", err)
		}
		if !bytes.Equal(again.Bytes(), out.Bytes()) || st2 != st {
			t.Fatalf("second pass changed the stream (%+v, %+v)", st, st2)
		}
	})
}
