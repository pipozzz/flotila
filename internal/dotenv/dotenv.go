// Package dotenv parses .env files: KEY=value lines with comments,
// `export`, single quotes (literal), double quotes (escapes, may span
// lines) and unquoted values with trailing comments. Nothing is expanded:
// $VAR stays as written (flotila's own ${{app.KEY}} references pass
// through to the env resolver).
package dotenv

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// nameRe is flotila's env name rule (app.Validate).
var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// Entry is one assignment; Line is where it starts (1-based).
type Entry struct {
	Key   string `json:"key"`
	Value string `json:"-"`
	Line  int    `json:"line"`
}

// LineError is a line that could not be read. The message never quotes
// the line: it may be part of a secret.
type LineError struct {
	Line  int    `json:"line"`
	Error string `json:"error"`
}

// Duplicate is a key set on more than one line (the last one wins).
type Duplicate struct {
	Key   string `json:"key"`
	Lines []int  `json:"lines"`
}

// Result is a parsed file: entries in file order (duplicates included).
type Result struct {
	Entries    []Entry
	Errors     []LineError
	Duplicates []Duplicate
}

// Env is the file as variables; the last assignment of a key wins.
func (r Result) Env() map[string]string {
	m := make(map[string]string, len(r.Entries))
	for _, e := range r.Entries {
		m[e.Key] = e.Value
	}
	return m
}

// Keys are the entries without duplicates, each at its last line, in
// file order of those lines.
func (r Result) Keys() []Entry {
	last := map[string]int{}
	for i, e := range r.Entries {
		last[e.Key] = i
	}
	var out []Entry
	for i, e := range r.Entries {
		if last[e.Key] == i {
			out = append(out, Entry{Key: e.Key, Line: e.Line})
		}
	}
	return out
}

// Err summarises the errors (nil when there are none).
func (r Result) Err() error {
	if len(r.Errors) == 0 {
		return nil
	}
	var b strings.Builder
	for i, e := range r.Errors {
		if i == 3 {
			fmt.Fprintf(&b, "; and %d more", len(r.Errors)-3)
			break
		}
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "line %d: %s", e.Line, e.Error)
	}
	return fmt.Errorf("the .env file has errors: %s", b.String())
}

// Parse reads a .env file. It never fails as a whole: lines it cannot
// read are reported in Errors and skipped.
func Parse(data []byte) Result {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var res Result
	seen := map[string][]int{}
	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		line := strings.TrimLeft(lines[i], " \t")
		if line == "" || line[0] == '#' {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export"); ok && rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
			line = strings.TrimLeft(rest, " \t")
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			res.Errors = append(res.Errors, LineError{lineNo, "expected KEY=value"})
			continue
		}
		key := strings.TrimRight(line[:eq], " \t")
		if !nameRe.MatchString(key) {
			res.Errors = append(res.Errors, LineError{lineNo, "invalid variable name: letters, digits and _, not starting with a digit, at most 64"})
			continue
		}
		val, used, err := value(line[eq+1:], lines[i+1:])
		if err != "" {
			res.Errors = append(res.Errors, LineError{lineNo, err})
			continue
		}
		i += used
		res.Entries = append(res.Entries, Entry{Key: key, Value: val, Line: lineNo})
		seen[key] = append(seen[key], lineNo)
	}
	for k, ls := range seen {
		if len(ls) > 1 {
			res.Duplicates = append(res.Duplicates, Duplicate{Key: k, Lines: ls})
		}
	}
	sort.Slice(res.Duplicates, func(a, b int) bool { return res.Duplicates[a].Lines[0] < res.Duplicates[b].Lines[0] })
	return res
}

// value reads what follows "KEY=" (rest of the line, then the following
// lines for a quoted value that spans them). used = extra lines consumed.
func value(s string, next []string) (val string, used int, err string) {
	t := strings.TrimLeft(s, " \t")
	if t == "" || (t[0] == '#' && len(t) < len(s)) { // KEY= or KEY= # comment
		return "", 0, ""
	}
	s = t
	q := s[0]
	if q != '"' && q != '\'' {
		// Unquoted: a # after whitespace starts a comment.
		for j := 1; j < len(s); j++ {
			if s[j] == '#' && (s[j-1] == ' ' || s[j-1] == '\t') {
				s = s[:j]
				break
			}
		}
		return strings.TrimRight(s, " \t"), 0, ""
	}
	var b strings.Builder
	cur := s[1:]
	for {
		closed, after := scan(&b, cur, q)
		if closed {
			after = strings.TrimLeft(after, " \t")
			if after != "" && after[0] != '#' {
				return "", 0, "unexpected text after the closing quote"
			}
			return b.String(), used, ""
		}
		if used == len(next) {
			return "", 0, fmt.Sprintf("the %s quote is never closed", map[byte]string{'"': "double", '\'': "single"}[q])
		}
		b.WriteByte('\n')
		cur = next[used]
		used++
	}
}

// scan copies a quoted value's characters from s into b up to the closing
// quote q; in double quotes it reads the escapes \n \r \t \" \\ \$ (other
// backslashes are kept). It returns whether the quote closed on this line
// and what follows it.
func scan(b *strings.Builder, s string, q byte) (closed bool, after string) {
	for j := 0; j < len(s); j++ {
		c := s[j]
		if c == q {
			return true, s[j+1:]
		}
		if q == '"' && c == '\\' && j+1 < len(s) {
			switch s[j+1] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '"', '\\', '$':
				b.WriteByte(s[j+1])
			default:
				b.WriteByte('\\')
				b.WriteByte(s[j+1])
			}
			j++
			continue
		}
		b.WriteByte(c)
	}
	return false, ""
}
