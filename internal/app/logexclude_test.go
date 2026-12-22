package app

import (
	"regexp"
	"strings"
	"testing"
)

func TestLogExclusionValidate(t *testing.T) {
	envs := []string{"production", "staging"}
	ok := []LogExclusion{
		{Contains: "GET /healthz"},
		{App: "web", Service: "web", Stream: "stdout", Environment: "staging", Regex: `^\d+\.\d+ kube-probe/1\.\d+`, Sample: 10},
		{Regex: `(?i)debug: [[:alpha:]]{3,}\{x\}[\]{]`, Note: "chatty debug lines"},
		{Regex: `it's [']`},
	}
	if err := (&ProjectLogs{Exclude: ok}).Validate(envs); err != nil {
		t.Fatal(err)
	}
	bad := map[string]LogExclusion{
		"contains or regex":         {},
		"not both":                  {Contains: "a", Regex: "a"},
		"no environment":            {Environment: "dev", Contains: "a"},
		"app name":                  {App: "Web", Contains: "a"},
		"stream":                    {Stream: "both", Contains: "a"},
		"missing closing )":         {Regex: "(a"},
		"literal { must be escaped": {Regex: "a{"},
		`\Q is not supported`:       {Regex: `\Qa.b\E`},
		`\< is not supported`:       {Regex: `\<word`},
		"octal escapes":             {Regex: `\101`},
		"no control characters":     {Contains: "a\tb"},
		"at most 500 characters":    {Contains: strings.Repeat("a", 501)},
		"sample":                    {Contains: "a", Sample: 1},
		"note: one line":            {Contains: "a", Note: "a\nb"},
		"invalid named capture":     {Regex: `(?<!x)a`},
	}
	for want, e := range bad {
		err := (&ProjectLogs{Exclude: []LogExclusion{e}}).Validate(envs)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", e, err, want)
		}
	}
	twice := &ProjectLogs{Exclude: []LogExclusion{{Contains: "a"}, {Contains: "a", Note: "again"}}}
	if err := twice.Validate(envs); err == nil || !strings.Contains(err.Error(), "the same as rule 0") {
		t.Fatalf("duplicate: %v", err)
	}
	many := &ProjectLogs{}
	for i := range MaxLogExclusions + 1 {
		many.Exclude = append(many.Exclude, LogExclusion{Contains: strings.Repeat("x", i+1)})
	}
	if err := many.Validate(envs); err == nil || !strings.Contains(err.Error(), "at most 20 rules") {
		t.Fatalf("21 rules: %v", err)
	}
}

func TestLogExclusionIDAndMatch(t *testing.T) {
	a := LogExclusion{App: "web", Contains: "GET /healthz"}
	b := a
	b.Note = "probes"
	if a.ID() != b.ID() || len(a.ID()) != 10 {
		t.Fatalf("ids %s %s", a.ID(), b.ID())
	}
	if b.Sample = 5; a.ID() == b.ID() {
		t.Fatal("sample must change the id")
	}
	if a.ComponentID("shop") != "exclude__shop__"+a.ID() {
		t.Fatal(a.ComponentID("shop"))
	}
	m, err := a.Matcher()
	if err != nil {
		t.Fatal(err)
	}
	if !m("production", "web", "web", "stdout", `10.0.0.1 "GET /healthz HTTP/1.1" 200`) || m("production", "api", "web", "stdout", "GET /healthz") ||
		m("production", "web", "web", "stdout", "GET /health") {
		t.Fatal("matcher")
	}
	// Contains is literal: regex characters match themselves.
	d := LogExclusion{Contains: "a.b (c)"}
	if m, _ := d.Matcher(); !m("", "", "", "", "x a.b (c) y") || m("", "", "", "", "axb (c)") {
		t.Fatal("contains is not literal")
	}
}

func TestVRLRegex(t *testing.T) {
	for in, want := range map[string]string{
		`^GET /healthz$`: `r'^GET /healthz$'`,
		`it's`:           `r'it\x27s'`,
		`it\'s`:          `r'it\x27s'`,
		`a\\'`:           `r'a\\\x27'`,
		`[']\d`:          `r'[\x27]\d'`,
		`\{"a":1\}`:      `r'\{"a":1\}'`,
	} {
		got := VRLRegex(in)
		if got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
		// The literal holds no quote but its ends, and means the same.
		body := got[2 : len(got)-1]
		if strings.Contains(body, "'") {
			t.Errorf("%s: quote inside %s", in, got)
		}
		re1, re2 := regexp.MustCompile(in), regexp.MustCompile(body)
		for _, s := range []string{"it's", `a\'`, "'7", `{"a":1}`, "GET /healthz"} {
			if re1.MatchString(s) != re2.MatchString(s) {
				t.Errorf("%s vs %s differ on %q", in, body, s)
			}
		}
	}
}
