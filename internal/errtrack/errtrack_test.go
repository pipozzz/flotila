package errtrack

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)

// lines makes lines of one instance 10 ms apart; "E|" marks level error,
// "O|" stdout (default stderr).
func lines(svc, alloc string, ls ...string) []Line {
	var out []Line
	for i, l := range ls {
		ln := Line{Time: t0.Add(time.Duration(i) * 10 * time.Millisecond), Stream: "stderr", Service: svc, Alloc: alloc, Task: "app"}
		for {
			if m, ok := strings.CutPrefix(l, "E|"); ok {
				ln.Level, l = "error", m
				continue
			}
			if m, ok := strings.CutPrefix(l, "O|"); ok {
				ln.Stream, l = "stdout", m
				continue
			}
			break
		}
		ln.Msg = l
		out = append(out, ln)
	}
	return out
}

func one(t *testing.T, ls []Line) (*Event, Summary) {
	t.Helper()
	evs := Join(ls)
	if len(evs) != 1 {
		var texts []string
		for _, e := range evs {
			texts = append(texts, e.Text())
		}
		t.Fatalf("%d events, want 1: %q", len(evs), texts)
	}
	return evs[0], Summarize(evs[0].Service, evs[0])
}

func TestLanguages(t *testing.T) {
	cases := []struct {
		name, typ, msg, culprit string
		lines                   []string
		n                       int // lines in the event
	}{
		{"go", "runtime error", "index out of range [5] with length 3", "main.handler", []string{
			"E|panic: runtime error: index out of range [5] with length 3",
			"",
			"goroutine 1 [running]:",
			"main.handler(0xc000010000, {0x0, 0x0})",
			"\t/app/main.go:12 +0x1d",
			"main.main()",
			"\t/app/main.go:20 +0x25",
			"exit status 2",
		}, 8},
		{"python", "ValueError", "invalid literal for int() with base 10: 'x'", "app/views.py in parse", []string{
			"Traceback (most recent call last):",
			`  File "/srv/app/main.py", line 10, in <module>`,
			"    main()",
			`  File "/srv/app/views.py", line 4, in parse`,
			"    return int(s)",
			"ValueError: invalid literal for int() with base 10: 'x'",
		}, 6},
		{"node", "TypeError", "Cannot read properties of undefined (reading 'id')", "getUser", []string{
			"E|TypeError: Cannot read properties of undefined (reading 'id')",
			"    at getUser (/app/src/users.js:12:20)",
			"    at async /app/src/index.js:30:5",
		}, 3},
		{"java", "java.lang.IllegalStateException", "boom", "com.example.App.run", []string{
			"O|E|2026-12-26 10:00:00.123 ERROR 1 --- [main] c.e.App : request failed",
			"O|java.lang.IllegalStateException: boom",
			"O|\tat com.example.App.run(App.java:12)",
			"O|\tat com.example.App.main(App.java:5)",
			"O|Caused by: java.io.IOException: closed",
			"O|\t... 2 more",
		}, 6},
		{"ruby", "NoMethodError", "undefined method 'name' for nil", "app/user.rb in User#show", []string{
			"E|app/user.rb:3:in 'User#show': undefined method 'name' for nil (NoMethodError)",
			"\tfrom app/main.rb:10:in '<main>'",
		}, 2},
		{"php", "Exception", "boom", "html/index.php", []string{
			"E|PHP Fatal error:  Uncaught Exception: boom in /var/www/html/index.php:3",
			"Stack trace:",
			"#0 {main}",
			"  thrown in /var/www/html/index.php on line 3",
		}, 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, s := one(t, lines("web", "a1", c.lines...))
			if len(e.Lines) != c.n {
				t.Errorf("lines %d, want %d: %q", len(e.Lines), c.n, e.Lines)
			}
			if s.Type != c.typ || s.Message != c.msg || s.Culprit() != c.culprit {
				t.Errorf("type %q msg %q culprit %q (frames %q)", s.Type, s.Message, s.Culprit(), s.Frames)
			}
			if len(s.Fingerprint) != 16 {
				t.Errorf("fingerprint %q", s.Fingerprint)
			}
		})
	}
}

func TestGrouping(t *testing.T) {
	trace := func(id, line string) []Line {
		return lines("web", "a1",
			"E|TypeError: Cannot read properties of undefined (reading '"+id+"')",
			"    at getUser (/app/src/users.js:"+line+":20)")
	}
	_, a := one(t, trace("id", "12"))
	_, b := one(t, trace("name", "14")) // other message, line number moved
	if a.Fingerprint != b.Fingerprint {
		t.Error("same type and frames: one group")
	}
	ev := Join(trace("id", "12"))[0]
	if c := Summarize("worker", ev); c.Fingerprint == a.Fingerprint {
		t.Error("another service: another group")
	}
	// Without frames: the normalized message keys it.
	_, g1 := one(t, lines("web", "a1", "E|2026-12-26T10:00:00Z ERROR order 1234 failed for user 9f0c1e2a-0000-4000-8000-000000000000"))
	_, g2 := one(t, lines("web", "a1", "E|2026-12-27T11:30:00Z ERROR order 99 failed for user 1a2b3c4d-0000-4000-8000-000000000001"))
	_, g3 := one(t, lines("web", "a1", "E|ERROR payment declined"))
	if g1.Fingerprint != g2.Fingerprint || g1.Fingerprint == g3.Fingerprint {
		t.Errorf("generic: %s %s %s", g1.Fingerprint, g2.Fingerprint, g3.Fingerprint)
	}
}

func TestJoinRules(t *testing.T) {
	// Two instances interleaved stay apart.
	ls := append(lines("web", "a1", "E|Error: one", "    at f (/a.js:1:1)"), lines("web", "a2", "E|Error: two", "    at g (/b.js:1:1)")...)
	ls[1], ls[2] = ls[2], ls[1]
	evs := Join(ls)
	if len(evs) != 2 || len(evs[0].Lines) != 2 || len(evs[1].Lines) != 2 {
		t.Fatalf("interleaved: %v", evs)
	}
	// A gap ends a trace; plain stderr lines are not errors.
	ls = lines("web", "a1", "E|Error: one", "starting server on :8080", "    at f (/a.js:1:1)")
	ls[2].Time = ls[1].Time.Add(5 * time.Second)
	if evs := Join(ls); len(evs) != 1 || len(evs[0].Lines) != 1 {
		t.Fatalf("gap: %v", evs)
	}
	// A second exception after frames is a new error (Node, Java).
	if evs := Join(lines("web", "a1", "E|Error: one", "    at f (/a.js:1:1)", "TypeError: two", "    at g (/b.js:1:1)")); len(evs) != 2 {
		t.Fatalf("two errors: %d", len(evs))
	}
	// stdout lines without a level are not errors.
	if evs := Join(lines("web", "a1", "O|Exception handling enabled")); len(evs) != 0 {
		t.Fatalf("stdout: %v", evs)
	}
	// Structured lines: one event each, the stack split.
	evs = Join(lines("web", "a1", `E|{"level":"error","msg":"query failed","error":"timeout","stack":"Error: timeout\n    at q (/db.js:3:1)"}`))
	if len(evs) != 1 || len(evs[0].Lines) != 3 || evs[0].Lines[0] != "query failed: timeout" {
		t.Fatalf("json: %q", evs[0].Lines)
	}
	// Two exceptions in a row are two errors; so is one after a finished
	// Python traceback.
	if evs := Join(lines("web", "a1", "E|Error: a", "E|Error: b")); len(evs) != 2 {
		t.Fatalf("exception after exception: %d", len(evs))
	}
	if evs := Join(lines("web", "a1", "Traceback (most recent call last):", `  File "a.py", line 1, in f`, "ValueError: x", "KeyError: y")); len(evs) != 2 {
		t.Fatalf("after a traceback: %d", len(evs))
	}
	// logger.exception and chained exceptions stay one error.
	e, s := one(t, lines("web", "a1", "E|ERROR:root:import failed", "Traceback (most recent call last):", `  File "/srv/a.py", line 3, in load`,
		"KeyError: 'id'", "", "During handling of the above exception, another exception occurred:", "",
		"Traceback (most recent call last):", `  File "/srv/b.py", line 9, in run`, "RuntimeError: import failed"))
	if len(e.Lines) != 10 || s.Type != "RuntimeError" || s.Culprit() != "srv/b.py in run" {
		t.Fatalf("chained: %d lines, %+v", len(e.Lines), s)
	}
	if !e.Last.After(e.Time) {
		t.Fatalf("last %v", e.Last)
	}
	// Caps.
	big := []string{"E|panic: boom"}
	for range 200 {
		big = append(big, "\t"+strings.Repeat("x", 300))
	}
	if e := Join(lines("web", "a1", big...))[0]; len(e.Lines) > MaxLines || len(e.Text()) > MaxBytes {
		t.Fatalf("cap: %d lines %d bytes", len(e.Lines), len(e.Text()))
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"user 42 at 2026-12-26T10:00:00.5Z":            "user <n> at <time>",
		"id 9f0c1e2a-0000-4000-8000-000000000000 gone": "id <uuid> gone",
		"ptr 0xc000123 hash deadbeef01 word facade":    "ptr <hex> hash <hex> word facade",
		`key "abc" and 'def' from 10.0.0.1:5432`:       `key "<v>" and '<v>' from <ip>`,
		"  many   spaces\t":                            "many spaces",
		"GET https://api.example.com/v1/x?a=1 failed":  "GET <url> failed",
		"mail to ops@example.com bounced":              "mail to <email> bounced",
		"open /var/data/file-7.db: denied":             "open <path>: denied",
		"request req_AbC9xYz12 user u42 failed":        "request <id> user u<n> failed",
	} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func FuzzNormalize(f *testing.F) {
	for _, s := range []string{"user 42 at 2026-12-26T10:00:00Z", `x "y\"z" 'q'`, "0xdeadbeef 9f0c1e2a-0000-4000-8000-000000000000", "1.2.3.4:5"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n := Normalize(s)
		if Normalize(n) != n {
			t.Fatalf("not stable: %q -> %q -> %q", s, n, Normalize(n))
		}
	})
}

func FuzzSummarize(f *testing.F) {
	f.Add("panic: boom\n\ngoroutine 1 [running]:\nmain.main()\n\t/a.go:1 +0x1")
	f.Add("Traceback (most recent call last):\n  File \"a.py\", line 1, in f\nValueError: x")
	f.Add("{\"level\":\"error\",\"msg\":\"x\",\"stack\":\"a\\nb\"}")
	f.Fuzz(func(t *testing.T, text string) {
		var ls []Line
		for i, l := range strings.Split(text, "\n") {
			ls = append(ls, Line{Time: t0.Add(time.Duration(i) * time.Millisecond), Msg: l, Stream: "stderr", Level: "error"})
		}
		for _, e := range Join(ls) {
			if len(e.Lines) == 0 || len(e.Lines) > MaxLines {
				t.Fatalf("lines: %d", len(e.Lines))
			}
			s := Summarize("web", e)
			if len(s.Fingerprint) != 16 || len(s.Frames) > topFrames || len(s.Title()) > 200 {
				t.Fatalf("summary: %+v", s)
			}
		}
	})
}

func TestException(t *testing.T) {
	for _, c := range []struct {
		name, typ, msg, stack string
		wantType, wantCulprit string
		wantHead              bool // a "type: message" line added
	}{
		{name: "java", typ: "java.lang.IllegalStateException", msg: "order 42 missing",
			stack:    "java.lang.IllegalStateException: order 42 missing\n\tat com.shop.Orders.load(Orders.java:31)\n\tat com.shop.Api.get(Api.java:12)",
			wantType: "java.lang.IllegalStateException", wantCulprit: "com.shop.Orders.load"},
		{name: "python", typ: "ValueError", msg: "bad id 42",
			stack:    "Traceback (most recent call last):\n  File \"/app/shop/api.py\", line 10, in get\n    load(x)\n  File \"/app/shop/orders.py\", line 3, in load\n    raise ValueError(f\"bad id {x}\")\nValueError: bad id 42\n",
			wantType: "ValueError", wantCulprit: "shop/orders.py in load"},
		{name: "node", typ: "TypeError", msg: "x is undefined",
			stack:    "TypeError: x is undefined\n    at load (/app/src/orders.js:3:9)\n    at get (/app/src/api.js:9:2)",
			wantType: "TypeError", wantCulprit: "load"},
		{name: "go", typ: "*errors.errorString", msg: "user 42 not found",
			stack: "goroutine 7 [running]:\ngo.opentelemetry.io/otel/sdk/trace.recordStackTrace()\n\t/go/pkg/mod/go.opentelemetry.io/otel/sdk/trace/span.go:500 +0x4d\n" +
				"main.loadUser(0x2a)\n\t/app/main.go:31 +0x1d\nmain.main()\n\t/app/main.go:12 +0x25",
			wantType: "*errors.errorString", wantCulprit: "main.loadUser", wantHead: true},
		{name: "no stack", typ: "ConnectionError", msg: "refused", wantType: "ConnectionError", wantHead: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := Exception(t0, "web", "", c.typ, c.msg, c.stack)
			s := Summarize("web", e)
			if s.Type != c.wantType || s.Culprit() != c.wantCulprit || s.Message != c.msg {
				t.Fatalf("summary: %+v", s)
			}
			stackLines := 0
			if st := strings.TrimRight(c.stack, "\n"); st != "" {
				stackLines = len(strings.Split(st, "\n"))
			}
			if head := len(e.Lines) == stackLines+1 && e.Lines[0] == c.typ+": "+c.msg; head != c.wantHead {
				t.Fatalf("head line %v: %q", head, e.Lines)
			}
			if e.Source != "traces" {
				t.Fatalf("source %q", e.Source)
			}
			// Another occurrence with other values: the same group.
			e2 := Exception(t0, "web", "", c.typ, strings.ReplaceAll(c.msg, "42", "7"), strings.ReplaceAll(c.stack, "42", "7"))
			if s2 := Summarize("web", e2); s2.Fingerprint != s.Fingerprint {
				t.Fatalf("fingerprints differ: %+v vs %+v", s, s2)
			}
		})
	}
	// The same Java error printed to the logs: the same group.
	var ls []Line
	for i, l := range strings.Split("java.lang.IllegalStateException: order 42 missing\n\tat com.shop.Orders.load(Orders.java:31)\n\tat com.shop.Api.get(Api.java:12)", "\n") {
		ls = append(ls, Line{Time: t0.Add(time.Duration(i) * time.Millisecond), Msg: l, Stream: "stderr", Level: "error", Service: "web"})
	}
	evs := Join(ls)
	ex := Exception(t0, "web", "", "java.lang.IllegalStateException", "order 42 missing", "java.lang.IllegalStateException: order 42 missing\n\tat com.shop.Orders.load(Orders.java:31)\n\tat com.shop.Api.get(Api.java:12)")
	if len(evs) != 1 || Summarize("web", evs[0]).Fingerprint != Summarize("web", ex).Fingerprint {
		t.Fatalf("logs and traces group apart: %v", evs)
	}
	if e := Exception(t0, "web", "", "", "", ""); len(e.Lines) != 1 {
		t.Fatalf("empty: %q", e.Lines)
	}
}
