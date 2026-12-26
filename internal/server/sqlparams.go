package server

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/store"
)

// Parameters of saved queries: :name in the text, outside string
// literals, quoted identifiers, comments and (postgres) dollar quotes, not
// after a word character or another colon (so ::int casts, := and keys
// like user:42 stay as they are). Each is replaced by a literal of its
// declared type, never by the given text: numbers are parsed and printed
// again (negative ones in parentheses, so "x-:n" cannot become a comment),
// booleans are TRUE/FALSE, strings are quoted by the rules of the
// database's parser (postgres E'…' with \ and ' escaped, which does not
// depend on standard_conforming_strings; mysql/mariadb '…' with \ doubled
// and ' doubled, which stays one literal with and without
// NO_BACKSLASH_ESCAPES; redis a
// double-quoted word as splitCommand reads it). Where the scanner finds a
// placeholder assumes the servers' default modes; saved runs pin them
// (standard_conforming_strings on, sql_mode without NO_BACKSLASH_ESCAPES
// and ANSI_QUOTES), so the text is read the same way by both.

var queryParamNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,39}$`)

const (
	queryParamsMax   = 20
	queryParamValMax = 4096
)

var queryParamTypes = map[string]bool{"int": true, "float": true, "bool": true, "string": true}

// placeholder is one :name in a query's text, text[start:end].
type placeholder struct {
	name       string
	start, end int
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// queryPlaceholders finds the parameters of a query for a database kind.
func queryPlaceholders(kind, text string) []placeholder {
	var out []placeholder
	pg := kind == "postgres"
	my := kind == "mysql" || kind == "mariadb"
	redis := !pg && !my
	n := len(text)
	// skipQuoted returns the index after the literal starting at i with
	// quote q; doubling q escapes it, and backslash escapes when bs.
	skipQuoted := func(i int, q byte, bs bool) int {
		for j := i + 1; j < n; j++ {
			switch {
			case bs && text[j] == '\\':
				j++
			case text[j] == q:
				if !redis && j+1 < n && text[j+1] == q {
					j++
					continue
				}
				return j + 1
			}
		}
		return n
	}
	for i := 0; i < n; {
		c := text[i]
		switch {
		case c == '\'':
			bs := my
			if pg && i > 0 && (text[i-1] == 'E' || text[i-1] == 'e') && (i == 1 || !isWordByte(text[i-2])) {
				bs = true
			}
			i = skipQuoted(i, c, bs)
		case c == '"':
			i = skipQuoted(i, c, my || redis)
		case c == '`' && my:
			i = skipQuoted(i, c, false)
		case !redis && c == '-' && i+1 < n && text[i+1] == '-' && (pg || i+2 >= n || text[i+2] == ' ' || text[i+2] == '\t' || text[i+2] == '\n' || text[i+2] == '\r'):
			i = skipLine(text, i)
		case my && c == '#':
			i = skipLine(text, i)
		case !redis && c == '/' && i+1 < n && text[i+1] == '*':
			if e := strings.Index(text[i+2:], "*/"); e >= 0 {
				i = i + 2 + e + 2
			} else {
				i = n
			}
		case pg && c == '$' && (i == 0 || !isWordByte(text[i-1])):
			j := i + 1
			for j < n && (isIdentStart(text[j]) || j > i+1 && isWordByte(text[j])) {
				j++
			}
			if j < n && text[j] == '$' {
				tag := text[i : j+1]
				if e := strings.Index(text[j+1:], tag); e >= 0 {
					i = j + 1 + e + len(tag)
				} else {
					i = n
				}
			} else {
				i++
			}
		case c == ':' && i+1 < n && isIdentStart(text[i+1]) && (i == 0 || (text[i-1] != ':' && !isWordByte(text[i-1]))):
			j := i + 1
			for j < n && isWordByte(text[j]) && text[j] < 0x80 {
				j++
			}
			out = append(out, placeholder{name: text[i+1 : j], start: i, end: j})
			i = j
		default:
			i++
		}
	}
	return out
}

func skipLine(text string, i int) int {
	if e := strings.IndexByte(text[i:], '\n'); e >= 0 {
		return i + e + 1
	}
	return len(text)
}

// validQueryParams checks a saved query's parameters against its text:
// every :name declared once with a type, every declared one used, and
// defaults that are values of their type.
func validQueryParams(kind, text string, params []store.QueryParam) error {
	if len(params) > queryParamsMax {
		return fmt.Errorf("params: at most %d", queryParamsMax)
	}
	declared := map[string]bool{}
	for i := range params {
		p := &params[i]
		if !queryParamNameRe.MatchString(p.Name) {
			return fmt.Errorf("params: %q is not a name (letters, digits, _; at most 40)", p.Name)
		}
		if declared[p.Name] {
			return fmt.Errorf("params: %s twice", p.Name)
		}
		declared[p.Name] = true
		if p.Type == "" {
			p.Type = "string"
		}
		if !queryParamTypes[p.Type] {
			return fmt.Errorf("params: %s: type int, float, bool or string", p.Name)
		}
		if len(p.Help) > 200 {
			return fmt.Errorf("params: %s: help of at most 200 characters", p.Name)
		}
		if p.Default != "" {
			if _, err := queryLiteral(kind, p.Type, p.Default); err != nil {
				return fmt.Errorf("params: %s: default: %w", p.Name, err)
			}
		}
	}
	used := map[string]bool{}
	for _, ph := range queryPlaceholders(kind, text) {
		if !declared[ph.name] {
			return fmt.Errorf("sql: :%s is not a declared parameter", ph.name)
		}
		used[ph.name] = true
	}
	for _, p := range params {
		if !used[p.Name] {
			return fmt.Errorf("params: %s is not used in the text (:%s)", p.Name, p.Name)
		}
	}
	return nil
}

// bindQueryParams puts the values (else the defaults) into the text as
// literals. Every parameter needs a value; names the query does not
// declare are refused.
func bindQueryParams(kind, text string, params []store.QueryParam, vals map[string]string) (string, error) {
	for k := range vals {
		if !slices.ContainsFunc(params, func(p store.QueryParam) bool { return p.Name == k }) {
			return "", fmt.Errorf("params: the query has no parameter %s", k)
		}
	}
	lits := map[string]string{}
	for _, p := range params {
		v, ok := vals[p.Name]
		if !ok {
			v = p.Default
			if v == "" {
				return "", fmt.Errorf("params: %s needs a value (%s)", p.Name, p.Type)
			}
		}
		lit, err := queryLiteral(kind, p.Type, v)
		if err != nil {
			return "", fmt.Errorf("params: %s: %w", p.Name, err)
		}
		lits[p.Name] = lit
	}
	phs := queryPlaceholders(kind, text)
	var b strings.Builder
	last := 0
	for _, ph := range phs {
		lit, ok := lits[ph.name]
		if !ok {
			return "", fmt.Errorf("sql: :%s is not a declared parameter", ph.name)
		}
		b.WriteString(text[last:ph.start])
		b.WriteString(lit)
		last = ph.end
	}
	b.WriteString(text[last:])
	return b.String(), nil
}

// queryLiteral is v as a literal of type typ in the database's language.
func queryLiteral(kind, typ, v string) (string, error) {
	redis := kind != "postgres" && kind != "mysql" && kind != "mariadb"
	num := func(s string, neg bool) string {
		if neg && !redis {
			return "(" + s + ")"
		}
		return s
	}
	switch typ {
	case "int":
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return "", errors.New("not an integer")
		}
		return num(strconv.FormatInt(n, 10), n < 0), nil
	case "float":
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return "", errors.New("not a number")
		}
		if f == 0 {
			f = 0 // not -0, which would print as "-0" without parentheses
		}
		return num(strconv.FormatFloat(f, 'f', -1, 64), f < 0), nil
	case "bool":
		t, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return "", errors.New("not true or false")
		}
		if redis {
			return strconv.FormatBool(t), nil
		}
		return strings.ToUpper(strconv.FormatBool(t)), nil
	case "string":
		if len(v) > queryParamValMax || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return "", fmt.Errorf("text of at most %d bytes without NUL", queryParamValMax)
		}
		switch kind {
		case "postgres":
			return "E'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(v) + "'", nil
		case "mysql", "mariadb":
			return "'" + strings.NewReplacer(`\`, `\\`, `'`, `''`).Replace(v) + "'", nil
		default:
			return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`, nil
		}
	}
	return "", fmt.Errorf("unknown type %q", typ)
}
