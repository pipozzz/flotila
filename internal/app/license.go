package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// License rules of a guardrail policy (Policy.Licenses): SPDX identifiers
// allowed or denied in an image's packages, read from the SBOM the image
// scan keeps (store.SBOM). A package's licenses are SPDX expressions
// ("MIT", "MIT OR Apache-2.0", "(A AND B) OR C"): OR is allowed when any
// alternative is, AND when every part is, "A WITH exception" counts as A.
// A package without license data, or one whose text is not an SPDX
// expression ("BSD 3-Clause"), counts as LicenseUnknown.
type LicensePolicy struct {
	// Allow: only these identifiers (and LicenseUnknown when listed); empty:
	// anything not denied.
	Allow []string `json:"allow,omitempty"`
	// Deny: never these identifiers (LicenseUnknown too when listed).
	Deny []string `json:"deny,omitempty"`
	// Missing: what an image without an SBOM yet gets (not scanned yet,
	// or scanning off): warn (default: deploys are never held by a scan
	// that has not run), deny, or allow (nothing said). Images flotila
	// builds are deployed before any scan sees them, so for them deny
	// counts as warn.
	Missing string `json:"missing,omitempty"`
}

// LicenseUnknown stands for a package without a license an SBOM can name.
const LicenseUnknown = "unknown"

const (
	licenseListMax = 100
	licenseExprMax = 512
	licenseDepth   = 16
)

const (
	MissingWarn  = "warn"
	MissingDeny  = "deny"
	MissingAllow = "allow"
)

// spdxIDRe is an SPDX license identifier (or LicenseRef-…), with the "+"
// (or later) suffix.
var spdxIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,79}\+?$`)

// ValidLicenseID: id is an SPDX identifier or LicenseUnknown.
func ValidLicenseID(id string) bool {
	return spdxIDRe.MatchString(id) && !isLicenseOp(id)
}

func isLicenseOp(s string) bool {
	switch strings.ToUpper(s) {
	case "AND", "OR", "WITH":
		return true
	}
	return false
}

// Validate checks the rules (pre prefixes the messages).
func (lp *LicensePolicy) Validate(pre string) error {
	var errs []error
	pre += "licenses: "
	check := func(field string, ids []string) {
		if len(ids) > licenseListMax {
			errs = append(errs, fmt.Errorf("%s%s: at most %d identifiers", pre, field, licenseListMax))
			return
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if !ValidLicenseID(id) {
				errs = append(errs, fmt.Errorf("%s%s: %q is not an SPDX identifier (letters, digits, dots, dashes, an optional +; or unknown)", pre, field, clip(id, 90)))
				continue
			}
			if seen[canonLicenseID(id)] {
				errs = append(errs, fmt.Errorf("%s%s: %s twice", pre, field, id))
			}
			seen[canonLicenseID(id)] = true
		}
	}
	check("allow", lp.Allow)
	check("deny", lp.Deny)
	for _, a := range lp.Allow {
		for _, d := range lp.Deny {
			if canonLicenseID(a) == canonLicenseID(d) {
				errs = append(errs, fmt.Errorf("%s%s is both allowed and denied", pre, a))
			}
		}
	}
	switch lp.Missing {
	case "", MissingWarn, MissingDeny, MissingAllow:
	default:
		errs = append(errs, errors.New(pre+"missing: warn, deny or allow"))
	}
	if len(lp.Allow) == 0 && len(lp.Deny) == 0 && lp.Missing != MissingDeny {
		errs = append(errs, errors.New(pre+"set allow or deny (or missing: deny)"))
	}
	return errors.Join(errs...)
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// MissingMode is Missing with its default.
func (lp *LicensePolicy) MissingMode() string {
	if lp.Missing == "" {
		return MissingWarn
	}
	return lp.Missing
}

// gnuBareRe: the deprecated GNU identifiers without -only/-or-later
// ("GPL-2.0"), which SPDX defines as the -only ones.
var gnuBareRe = regexp.MustCompile(`^(a|l)?gpl-[0-9]\.[0-9]$|^gfdl-1\.[0-9]$`)

// canonLicenseID folds the spellings SPDX defines as the same license:
// case, "X+" = "X-or-later" and the deprecated bare GNU identifiers =
// "-only" ("GPL-2.0" = "GPL-2.0-only", "GPL-2.0+" = "GPL-2.0-or-later"),
// so a rule written one way catches packages labelled the other.
func canonLicenseID(id string) string {
	l := strings.ToLower(id)
	if base, ok := strings.CutSuffix(l, "+"); ok {
		return base + "-or-later"
	}
	if gnuBareRe.MatchString(l) {
		return l + "-only"
	}
	return l
}

// allowsID: one identifier against the lists (canonLicenseID: without
// regard to case, as SPDX matches them, and with "+" as -or-later).
func (lp *LicensePolicy) allowsID(id string) bool {
	c := canonLicenseID(id)
	for _, d := range lp.Deny {
		if canonLicenseID(d) == c {
			return false
		}
	}
	if len(lp.Allow) == 0 {
		return true
	}
	for _, a := range lp.Allow {
		if canonLicenseID(a) == c {
			return true
		}
	}
	return false
}

// Allows: a package with these licenses (each an SPDX expression; all of
// them apply) passes. No licenses: LicenseUnknown.
func (lp *LicensePolicy) Allows(licenses []string) bool {
	if len(licenses) == 0 {
		return lp.allowsID(LicenseUnknown)
	}
	for _, l := range licenses {
		e, err := ParseLicense(l)
		if err != nil {
			if !lp.allowsID(LicenseUnknown) {
				return false
			}
			continue
		}
		if !e.eval(lp.allowsID) {
			return false
		}
	}
	return true
}

// LicenseExpr is a parsed SPDX license expression.
type LicenseExpr struct {
	// Op: "" for a single identifier (ID), "AND" or "OR" over Args.
	Op   string
	ID   string
	Args []*LicenseExpr
}

func (e *LicenseExpr) eval(ok func(string) bool) bool {
	switch e.Op {
	case "AND":
		for _, a := range e.Args {
			if !a.eval(ok) {
				return false
			}
		}
		return true
	case "OR":
		for _, a := range e.Args {
			if a.eval(ok) {
				return true
			}
		}
		return false
	}
	return ok(e.ID)
}

// IDs are the identifiers the expression names, in order.
func (e *LicenseExpr) IDs() []string {
	if e.Op == "" {
		return []string{e.ID}
	}
	var out []string
	for _, a := range e.Args {
		out = append(out, a.IDs()...)
	}
	return out
}

// ParseLicense parses an SPDX license expression: identifiers joined by
// AND (binds tighter) and OR, parentheses, "id WITH exception" (read as
// id). Operators are matched without regard to case, as tools write them
// both ways.
func ParseLicense(s string) (*LicenseExpr, error) {
	if len(s) > licenseExprMax {
		return nil, errors.New("license expression too long")
	}
	toks, err := licenseTokens(s)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, errors.New("empty license expression")
	}
	p := &licParser{toks: toks}
	e, err := p.or(0)
	if err != nil {
		return nil, err
	}
	if p.i != len(p.toks) {
		return nil, fmt.Errorf("unexpected %q", p.toks[p.i])
	}
	return e, nil
}

func licenseTokens(s string) ([]string, error) {
	var out []string
	for f := range strings.FieldsSeq(s) {
		for f != "" {
			switch {
			case f[0] == '(' || f[0] == ')':
				out = append(out, f[:1])
				f = f[1:]
			default:
				n := strings.IndexAny(f, "()")
				if n < 0 {
					n = len(f)
				}
				w := f[:n]
				if !isLicenseOp(w) && !spdxIDRe.MatchString(w) {
					return nil, fmt.Errorf("%q is not an SPDX identifier", clip(w, 40))
				}
				out = append(out, w)
				f = f[n:]
			}
		}
	}
	return out, nil
}

type licParser struct {
	toks []string
	i    int
}

func (p *licParser) peekOp(op string) bool {
	return p.i < len(p.toks) && strings.EqualFold(p.toks[p.i], op)
}

func (p *licParser) or(depth int) (*LicenseExpr, error) {
	return p.binary("OR", depth, p.and)
}

func (p *licParser) and(depth int) (*LicenseExpr, error) {
	return p.binary("AND", depth, p.atom)
}

func (p *licParser) binary(op string, depth int, next func(int) (*LicenseExpr, error)) (*LicenseExpr, error) {
	first, err := next(depth)
	if err != nil {
		return nil, err
	}
	args := []*LicenseExpr{first}
	for p.peekOp(op) {
		p.i++
		a, err := next(depth)
		if err != nil {
			return nil, err
		}
		args = append(args, a)
	}
	if len(args) == 1 {
		return first, nil
	}
	return &LicenseExpr{Op: op, Args: args}, nil
}

func (p *licParser) atom(depth int) (*LicenseExpr, error) {
	if depth > licenseDepth {
		return nil, errors.New("license expression nested too deep")
	}
	if p.i >= len(p.toks) {
		return nil, errors.New("license expression ends early")
	}
	t := p.toks[p.i]
	p.i++
	switch {
	case t == "(":
		e, err := p.or(depth + 1)
		if err != nil {
			return nil, err
		}
		if p.i >= len(p.toks) || p.toks[p.i] != ")" {
			return nil, errors.New("missing )")
		}
		p.i++
		return e, nil
	case t == ")" || isLicenseOp(t):
		return nil, fmt.Errorf("unexpected %q", t)
	}
	e := &LicenseExpr{ID: t}
	if p.peekOp("WITH") {
		p.i++
		if p.i >= len(p.toks) || p.toks[p.i] == "(" || p.toks[p.i] == ")" || isLicenseOp(p.toks[p.i]) {
			return nil, errors.New("WITH needs an exception identifier")
		}
		p.i++ // the exception narrows the license; the license decides
	}
	return e, nil
}

// LicenseNames are the license names a package shows: its licenses, or
// LicenseUnknown.
func LicenseNames(licenses []string) []string {
	if len(licenses) == 0 {
		return []string{LicenseUnknown}
	}
	return licenses
}
