package app

import (
	"fmt"
	"reflect"
	"regexp"
	"regexp/syntax"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/cronexpr"
)

// printLicense writes a parsed expression fully parenthesized.
func printLicense(e *LicenseExpr) string {
	if e.Op == "" {
		return e.ID
	}
	parts := make([]string, len(e.Args))
	for i, a := range e.Args {
		parts[i] = printLicense(a)
	}
	return "(" + strings.Join(parts, " "+e.Op+" ") + ")"
}

// FuzzParseLicense: SPDX expressions parse or fail cleanly, name only
// valid identifiers, and print back to an expression that parses to the
// same tree.
func FuzzParseLicense(f *testing.F) {
	for _, s := range []string{
		"MIT", "Apache-2.0 OR MIT", "GPL-2.0-only WITH Classpath-exception-2.0", "(MIT AND BSD-3-Clause) or GPL-3.0+",
		"LicenseRef-custom", "MIT AND", "OR MIT", "((MIT)", "MIT)", "()", "MIT WITH", "MIT WITH (", "a and b or c and (d or e)",
		strings.Repeat("(", 20) + "MIT" + strings.Repeat(")", 20), "MIT OR OR MIT", "with", "Public Domain", "",
		strings.Repeat("MIT AND ", 100) + "MIT", "(A AND B) OR C WITH D", "((((", "A+ OR (B)", strings.Repeat("(", 300),
	} {
		f.Add(s)
	}
	lp := &LicensePolicy{Allow: []string{"MIT", "Apache-2.0"}, Deny: []string{"GPL-3.0-only"}}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4<<10 {
			t.Skip()
		}
		lp.Allows([]string{s})
		e, err := ParseLicense(s)
		if err != nil {
			return
		}
		if len(e.IDs()) == 0 {
			t.Fatalf("%q: no identifiers", s)
		}
		for _, id := range e.IDs() {
			if !ValidLicenseID(id) {
				t.Fatalf("%q: identifier %q", s, id)
			}
		}
		p := printLicense(e)
		e2, err := ParseLicense(p)
		if err != nil && len(p) <= licenseExprMax {
			t.Fatalf("%q printed as %q: %v", s, p, err)
		}
		if err == nil && !reflect.DeepEqual(e, e2) {
			t.Fatalf("%q printed as %q parses differently", s, p)
		}
	})
}

var fuzzNow = time.Date(2026, 6, 15, 12, 34, 56, 0, time.UTC)

// FuzzCron runs a cron expression through every place that reads one:
// the validations, maintenance schedules, freezes, environment schedules
// and scheduled scaling. Times found are on the right side of now.
func FuzzCron(f *testing.F) {
	for _, s := range []string{
		"0 3 * * *", "*/5 * * * *", "0 16 * * 5", "0 20 * * 1-5", "30 2 1 * *", "0 0 29 2 *", "0 0 31 2 *", "0 0 * * 7",
		"@daily", "@every 5m", "* * * * * * *", "0 0 0 1 1 * 2099", "* * * * * 2025", "60 24 32 13 8", "1-0 * * * *",
		"*/0 * * * *", "0 0 L * *", "0 0 * * 5L", "0 0 * * 1#3", "0 0 15W * *", "? ? ? ? ?", "", "     ", "a b c d e",
		"0,1,2,3,4,5,6,7,8,9,10 * * JAN-DEC MON-FRI",
	} {
		f.Add(s, "UTC")
	}
	f.Add("0 2 * * *", "Europe/Bratislava")
	f.Add("30 1 * 3 0", "America/New_York")
	f.Fuzz(func(t *testing.T, expr, tz string) {
		if len(expr) > 256 || len(tz) > 64 {
			t.Skip()
		}
		_ = hourlyCron("schedule", expr, "0 3 * * *")
		if n := cronNext(expr, fuzzNow); !n.IsZero() && !n.After(fuzzNow) {
			t.Fatalf("%q: next %v not after now", expr, n)
		}
		cronErrs := (&Cron{Name: "c", Schedule: expr, TimeZone: tz, Command: []string{"true"}}).validate()
		// The window computations run only on what the validations
		// accept: five fields that parse and match some time.
		e, err := cronexpr.Parse(expr)
		if err != nil || len(strings.Fields(expr)) != 5 {
			return
		}
		if e.Next(fuzzNow).IsZero() {
			if !strings.Contains(fmt.Sprint(cronErrs), "never matches") {
				t.Fatalf("%q never matches but a cron entry accepts it", expr)
			}
			return
		}
		if d := cronDue(expr, time.Time{}, fuzzNow); !d.IsZero() && d.After(fuzzNow) {
			t.Fatalf("%q: due %v after now", expr, d)
		}
		fr := &Freeze{Cron: expr, Duration: "2h", TimeZone: tz}
		if cur, next := fr.window(fuzzNow); cur != nil && (cur.Start.After(fuzzNow) || !fuzzNow.Before(cur.Until)) {
			t.Fatalf("%q: freeze %v-%v does not hold now", expr, cur.Start, cur.Until)
		} else if next != nil && !next.Start.After(fuzzNow) {
			t.Fatalf("%q: next freeze %v not after now", expr, next.Start)
		}
		p := &Project{Name: "p", Environments: []string{"production"}, Freezes: []Freeze{*fr}}
		p.validateFreezes()
		es := &EnvSchedule{Pause: []string{expr}, Resume: []string{"0 7 * * *"}, TimeZone: tz}
		_ = es.Validate()
		if cur, _ := es.At(fuzzNow); cur != nil && cur.Since.After(fuzzNow) {
			t.Fatalf("%q: schedule entry since %v after now", expr, cur.Since)
		}
		one := 1
		sv := &Service{Name: "web", Schedule: []ScaleEntry{{Cron: expr, Count: &one}}, ScheduleTZ: tz}
		sv.validateSchedule("")
		if cur, _ := sv.ScheduledAt(fuzzNow); cur != nil && cur.Since.After(fuzzNow) {
			t.Fatalf("%q: scale entry since %v after now", expr, cur.Since)
		}
	})
}

// FuzzLogRegex: a pattern ValidLogRegex accepts compiles in Go, and its
// VRL literal ends at its last quote: every quote inside is escaped.
func FuzzLogRegex(f *testing.F) {
	for _, s := range []string{
		`^GET /health`, `(?i)error|fatal`, `a{2,3}`, `a{`, `\{x\}`, `[[:alpha:]]+`, `[]a]`, `[^]a]`, `\Qa.b\E`, `\<word\>`,
		`\1`, `\0`, `it's`, `[']`, `\'`, `a\`, `\x27`, `(?P<n>x)`, `\pL`, `[a-`, `(`, `x{1000}`, `x{1001}`, `\d+ms$`,
		`'; drop`, `[[:foo:]]`, `[[:alpha:]`, `\\'`, `[\]']`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 4<<10 {
			t.Skip()
		}
		_ = logPatternText("regex", s)
		if ValidLogRegex(s) != nil {
			return
		}
		if _, err := regexp.Compile(s); err != nil {
			t.Fatalf("%q accepted but does not compile: %v", s, err)
		}
		v := VRLRegex(s)
		if !strings.HasPrefix(v, "r'") || !strings.HasSuffix(v, "'") {
			t.Fatalf("%q: literal %q", s, v)
		}
		body := v[2 : len(v)-1]
		for i := 0; i < len(body); i++ {
			switch body[i] {
			case '\\':
				i++
			case '\'':
				t.Fatalf("%q: literal %q ends early", s, v)
			}
		}
		if strings.HasSuffix(body, `\`) && !strings.HasSuffix(body, `\\`) {
			t.Fatalf("%q: literal %q escapes its closing quote", s, v)
		}
		// The literal means the same pattern (\x27 for a quote).
		re1, err1 := syntax.Parse(s, syntax.Perl)
		re2, err2 := syntax.Parse(body, syntax.Perl)
		if err1 != nil || err2 != nil || re1.String() != re2.String() {
			t.Fatalf("%q: literal %q means another pattern (%v)", s, v, err2)
		}
	})
}

func TestCronNeverMatches(t *testing.T) {
	c := &Cron{Name: "c", Schedule: "1-0 * * * *", Command: []string{"true"}}
	if errs := c.validate(); !strings.Contains(fmt.Sprint(errs), "never matches") {
		t.Fatalf("errors %v", errs)
	}
}

// FuzzCredentialKind: any value is classified without a panic, the kind
// is one of the known texts (never a piece of the value), and a value
// that only references a secret is never a credential.
func FuzzCredentialKind(f *testing.F) {
	for _, s := range []string{"", "postgres://a:b0123456@h/db", "${{db.URL}}", "-----BEGIN RSA PRIVATE KEY-----",
		"eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.c2lnbmF0dXJlMTIz", "password=0123456789", "sealed:v1:abc"} {
		f.Add(s)
	}
	kinds := map[string]bool{}
	for _, p := range secretContentRes {
		kinds[p.kind] = true
	}
	f.Fuzz(func(t *testing.T, v string) {
		k := CredentialKind(v)
		if k != "" && !kinds[k] {
			t.Fatalf("unknown kind %q", k)
		}
		if strings.Contains(v, "${{") && k != "" {
			t.Fatalf("a reference taken for a credential: %q", v)
		}
	})
}
