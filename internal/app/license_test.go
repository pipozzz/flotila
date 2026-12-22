package app

import (
	"strings"
	"testing"
)

func TestParseLicense(t *testing.T) {
	for in, want := range map[string]string{
		"MIT":               "MIT",
		"MIT OR Apache-2.0": "OR(MIT,Apache-2.0)",
		"MIT or Apache-2.0": "OR(MIT,Apache-2.0)",
		"A AND B OR C":      "OR(AND(A,B),C)",
		"A AND (B OR C)":    "AND(A,OR(B,C))",
		"(MIT)":             "MIT",
		"((A OR B) AND C)":  "AND(OR(A,B),C)",
		"GPL-2.0+":          "GPL-2.0+",
		"GPL-2.0-only WITH Classpath-exception-2.0": "GPL-2.0-only",
		"LicenseRef-acme-1.0 AND MIT":               "AND(LicenseRef-acme-1.0,MIT)",
		"  BSD-3-Clause  ":                          "BSD-3-Clause",
	} {
		e, err := ParseLicense(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if got := show(e); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
	for _, in := range []string{
		"", "   ", "BSD 3-Clause", "MIT OR", "AND MIT", "(MIT", "MIT)", "MIT WITH", "MIT WITH (A)",
		"MIT; rm -rf /", "MIT,Apache-2.0", "A OR OR B", "()", "-MIT", "MIT++",
		strings.Repeat("(", 40) + "MIT" + strings.Repeat(")", 40),
		strings.Repeat("A OR ", 200) + "B",
	} {
		if _, err := ParseLicense(in); err == nil {
			t.Errorf("%q: parsed", in)
		}
	}
}

func show(e *LicenseExpr) string {
	if e.Op == "" {
		return e.ID
	}
	var parts []string
	for _, a := range e.Args {
		parts = append(parts, show(a))
	}
	return e.Op + "(" + strings.Join(parts, ",") + ")"
}

func TestLicenseAllows(t *testing.T) {
	deny := &LicensePolicy{Deny: []string{"GPL-3.0-only", "AGPL-3.0-only"}}
	allow := &LicensePolicy{Allow: []string{"MIT", "Apache-2.0", "BSD-3-Clause"}}
	allowUnknown := &LicensePolicy{Allow: []string{"MIT", "unknown"}}
	denyUnknown := &LicensePolicy{Deny: []string{"unknown"}}
	for _, c := range []struct {
		lp   *LicensePolicy
		lics []string
		want bool
	}{
		{deny, []string{"MIT"}, true},
		{deny, []string{"gpl-3.0-only"}, false}, // case-insensitive
		{deny, []string{"MIT OR GPL-3.0-only"}, true},
		{deny, []string{"MIT AND GPL-3.0-only"}, false},
		{deny, []string{"MIT", "GPL-3.0-only"}, false}, // several licenses: all apply
		{deny, nil, true},
		{deny, []string{"BSD 3-Clause"}, true}, // unknown, not denied
		{allow, []string{"MIT"}, true},
		{allow, []string{"ISC"}, false},
		{allow, []string{"ISC OR Apache-2.0"}, true},
		{allow, []string{"(MIT AND ISC) OR BSD-3-Clause"}, true},
		{allow, []string{"(MIT AND ISC) OR Zlib"}, false},
		{allow, []string{"Apache-2.0 WITH LLVM-exception"}, true},
		{allow, nil, false}, // unknown is not allowed unless listed
		{allow, []string{"not spdx at all"}, false},
		{allowUnknown, nil, true},
		{allowUnknown, []string{"not spdx at all"}, true},
		{denyUnknown, nil, false},
		{denyUnknown, []string{"MIT"}, true},
		{denyUnknown, []string{"BSD 3-Clause"}, false},
		// SPDX spellings of the same license: "+" is -or-later, the bare
		// GNU identifiers are -only.
		{deny, []string{"GPL-3.0"}, false},
		{deny, []string{"gpl-3.0"}, false},
		{deny, []string{"GPL-3.0+"}, true}, // or later: not -only
		{&LicensePolicy{Deny: []string{"GPL-2.0-or-later"}}, []string{"GPL-2.0+"}, false},
		{&LicensePolicy{Deny: []string{"GPL-2.0+"}}, []string{"GPL-2.0-or-later"}, false},
		{&LicensePolicy{Deny: []string{"LGPL-2.1"}}, []string{"LGPL-2.1-only"}, false},
		{&LicensePolicy{Allow: []string{"GPL-2.0-only"}}, []string{"GPL-2.0"}, true},
		{&LicensePolicy{Allow: []string{"GPL-2.0-only"}}, []string{"GPL-2.0+"}, false},
		{&LicensePolicy{Deny: []string{"GPL-2.0"}}, []string{"GPL-2.0-with-classpath"}, true},
	} {
		if got := c.lp.Allows(c.lics); got != c.want {
			t.Errorf("%+v %q: %v, want %v", *c.lp, c.lics, got, c.want)
		}
	}
}

func TestLicensePolicyValidate(t *testing.T) {
	ok := []LicensePolicy{
		{Deny: []string{"GPL-3.0-only"}},
		{Allow: []string{"MIT", "unknown", "LicenseRef-acme", "GPL-2.0+"}, Missing: "deny"},
		{Missing: "deny"},
		{Deny: []string{"AGPL-3.0"}, Missing: "allow"},
	}
	for _, lp := range ok {
		if err := lp.Validate(""); err != nil {
			t.Errorf("%+v: %v", lp, err)
		}
	}
	many := make([]string, 101)
	for i := range many {
		many[i] = "L" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	bad := map[string]LicensePolicy{
		"set allow or deny":   {},
		"missing: warn":       {Deny: []string{"MIT"}, Missing: "block"},
		"not an SPDX":         {Deny: []string{"MIT; DROP"}},
		"is not an SPDX":      {Allow: []string{"OR"}},
		"twice":               {Deny: []string{"MIT", "mit"}},
		"allowed and denied":  {Allow: []string{"MIT"}, Deny: []string{"MIT"}},
		"GPL-2.0+ is both":    {Allow: []string{"GPL-2.0+"}, Deny: []string{"GPL-2.0-or-later"}},
		"GPL-3.0-only twice":  {Deny: []string{"GPL-3.0", "GPL-3.0-only"}},
		"at most 100":         {Deny: many},
		"not an SPDX ident":   {Deny: []string{""}},
		"is not an SPDX id":   {Deny: []string{strings.Repeat("a", 90)}},
		"SPDX identifier (le": {Deny: []string{"=cmd|' /C calc'!A0"}},
	}
	for want, lp := range bad {
		err := lp.Validate("")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
	// In a policy: a license rule alone is a rule.
	p := Policy{Name: "lic", Licenses: &LicensePolicy{Deny: []string{"GPL-3.0-only"}}}
	if err := p.Validate(nil); err != nil {
		t.Error(err)
	}
	p.Licenses = &LicensePolicy{}
	if err := p.Validate(nil); err == nil || !strings.Contains(err.Error(), "policy lic: licenses: set allow or deny") {
		t.Error(err)
	}
}

// FuzzParseLicense: no input panics or nests deeper than the limit.
func FuzzParseLicense(f *testing.F) {
	for _, s := range []string{"MIT", "(A AND B) OR C WITH D", "((((", "A+ OR (B)", strings.Repeat("(", 300)} {
		f.Add(s)
	}
	lp := &LicensePolicy{Allow: []string{"MIT"}, Deny: []string{"GPL-2.0+"}}
	f.Fuzz(func(t *testing.T, s string) {
		if e, err := ParseLicense(s); err == nil && len(e.IDs()) == 0 {
			t.Errorf("%q: no identifiers", s)
		}
		lp.Allows([]string{s})
	})
}
