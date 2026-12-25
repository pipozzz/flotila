package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
)

// ProjectLogs is a project's log settings.
type ProjectLogs struct {
	// Exclude: lines of the project's apps the log collector drops (or
	// samples) before central logs and log drains (render.LogCollector).
	Exclude []LogExclusion `json:"exclude,omitempty"`
	// MaskSecrets: false shows the apps' output without masking their
	// secret env values (server/masksecrets.go); nil or true masks them.
	MaskSecrets *bool `json:"mask_secrets,omitempty"`
}

// Empty: nothing set ({} removes the settings).
func (l *ProjectLogs) Empty() bool { return l == nil || len(l.Exclude) == 0 && l.MaskSecrets == nil }

// MasksSecrets says whether the apps' output is masked (the default).
func (l *ProjectLogs) MasksSecrets() bool { return l == nil || l.MaskSecrets == nil || *l.MaskSecrets }

// LogExclusion drops the lines of a project's apps that match it: all of
// its scope fields (empty: any) and Contains or Regex on the message.
// With Sample N it keeps one of every N matching lines instead.
type LogExclusion struct {
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Service     string `json:"service,omitempty"`
	Stream      string `json:"stream,omitempty"` // stdout | stderr
	// Contains: a substring of the line, case-sensitive.
	Contains string `json:"contains,omitempty"`
	// Regex: an RE2 expression searched in the line (Vector's Rust regex
	// shares the syntax; the few differences are refused).
	Regex string `json:"regex,omitempty"`
	// Sample: keep one in Sample matching lines (0: drop them all).
	Sample int    `json:"sample,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Log exclusion limits.
const (
	MaxLogExclusions  = 20
	MaxLogPatternLen  = 500
	MaxLogSampleRate  = 100000
	maxLogExclNoteLen = 200
)

// ID names the rule in the collector's config and its counters: a hash of
// what it matches (not the note), so a rule keeps its counters when others
// move and starts new ones when it changes.
func (e *LogExclusion) ID() string {
	h := sha256.Sum256([]byte(strings.Join([]string{e.Environment, e.App, e.Service, e.Stream, e.Contains, e.Regex, fmt.Sprint(e.Sample)}, "\x00")))
	return hex.EncodeToString(h[:5])
}

// ComponentID is the rule's transform in the collector's config.
func (e *LogExclusion) ComponentID(project string) string {
	return "exclude__" + project + "__" + e.ID()
}

// Pattern is the rule's regular expression: Regex, or Contains quoted.
func (e *LogExclusion) Pattern() string {
	if e.Regex != "" {
		return e.Regex
	}
	return regexp.QuoteMeta(e.Contains)
}

// Matcher says whether a line of an app's service on a stream is
// matched by the rule (the sample rate aside).
func (e *LogExclusion) Matcher() (func(env, appName, service, stream, line string) bool, error) {
	re, err := regexp.Compile(e.Pattern())
	if err != nil {
		return nil, err
	}
	return func(env, appName, service, stream, line string) bool {
		if e.Environment != "" && e.Environment != env || e.App != "" && e.App != appName ||
			e.Service != "" && e.Service != service || e.Stream != "" && e.Stream != stream {
			return false
		}
		return re.MatchString(line)
	}, nil
}

// Validate checks a project's log settings against its environments.
func (l *ProjectLogs) Validate(environments []string) error {
	if l == nil {
		return nil
	}
	var errs []error
	if len(l.Exclude) > MaxLogExclusions {
		errs = append(errs, fmt.Errorf("logs.exclude: at most %d rules", MaxLogExclusions))
	}
	seen := map[string]int{}
	for i := range l.Exclude {
		e := &l.Exclude[i]
		pre := fmt.Sprintf("logs.exclude[%d]: ", i)
		if err := e.validate(environments); err != nil {
			errs = append(errs, fmt.Errorf("%s%w", pre, err))
			continue
		}
		if j, ok := seen[e.ID()]; ok {
			errs = append(errs, fmt.Errorf("%sthe same as rule %d", pre, j))
		}
		seen[e.ID()] = i
	}
	return errors.Join(errs...)
}

func (e *LogExclusion) validate(environments []string) error {
	var errs []error
	if e.Environment != "" {
		if !slices.Contains(environments, e.Environment) {
			errs = append(errs, fmt.Errorf("environment: no environment %q", e.Environment))
		}
	}
	if e.App != "" {
		if err := ValidSegment("app", e.App); err != nil {
			errs = append(errs, err)
		}
	}
	if e.Service != "" {
		if err := ValidSegment("service", e.Service); err != nil {
			errs = append(errs, err)
		}
	}
	if e.Stream != "" && e.Stream != "stdout" && e.Stream != "stderr" {
		errs = append(errs, errors.New("stream: stdout or stderr (empty: both)"))
	}
	switch {
	case e.Contains == "" && e.Regex == "":
		errs = append(errs, errors.New("contains or regex: what the lines to drop have"))
	case e.Contains != "" && e.Regex != "":
		errs = append(errs, errors.New("contains or regex, not both"))
	case e.Contains != "":
		if err := logPatternText("contains", e.Contains); err != nil {
			errs = append(errs, err)
		}
	default:
		if err := logPatternText("regex", e.Regex); err != nil {
			errs = append(errs, err)
		} else if err := ValidLogRegex(e.Regex); err != nil {
			errs = append(errs, err)
		}
	}
	if e.Sample < 0 || e.Sample == 1 || e.Sample > MaxLogSampleRate {
		errs = append(errs, fmt.Errorf("sample: keep one in 2-%d matching lines (0: drop them all)", MaxLogSampleRate))
	}
	if len(e.Note) > maxLogExclNoteLen || strings.ContainsAny(e.Note, "\n\r") {
		errs = append(errs, fmt.Errorf("note: one line, at most %d characters", maxLogExclNoteLen))
	}
	return errors.Join(errs...)
}

func logPatternText(field, s string) error {
	if len(s) > MaxLogPatternLen {
		return fmt.Errorf("%s: at most %d characters", field, MaxLogPatternLen)
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return fmt.Errorf("%s: no control characters (use \\t or \\n in a regex)", field)
	}
	return nil
}

// repeatRe is a valid counted repetition at a '{'.
var repeatRe = regexp.MustCompile(`^\{[0-9]+(,[0-9]*)?\}`)

// ValidLogRegex checks that a regular expression compiles both as Go's
// RE2 and as the Rust regex Vector's VRL uses: Go's syntax, without the
// constructs the two read differently (\Q..\E quoting, \< \> which are
// word boundaries in Rust, a '{' that does not start a repetition, which
// Go takes literally and Rust refuses).
func ValidLogRegex(s string) error {
	if _, err := syntax.Parse(s, syntax.Perl); err != nil {
		return fmt.Errorf("regex: %w", err)
	}
	inClass := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			switch s[i+1] {
			case 'Q', 'E', '<', '>':
				return fmt.Errorf("regex: \\%c is not supported (escape each character instead)", s[i+1])
			case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				return errors.New(`regex: octal escapes are not supported (use \x..)`)
			}
			i++
		case inClass:
			if c == ']' {
				inClass = false
			} else if c == '[' && strings.HasPrefix(s[i+1:], ":") {
				if end := strings.Index(s[i+1:], ":]"); end >= 0 {
					i += end + 2
				}
			}
		case c == '[':
			inClass = true
			// A ']' (or '^]') right after '[' is a literal.
			if strings.HasPrefix(s[i+1:], "^]") {
				i += 2
			} else if strings.HasPrefix(s[i+1:], "]") {
				i++
			}
		case c == '{':
			if !repeatRe.MatchString(s[i:]) {
				return errors.New(`regex: a literal { must be escaped as \{`)
			}
		}
	}
	return nil
}

// VRLRegex is a regular expression as a VRL regex literal (r'...'). A
// quote would end the literal, so it is written as \x27, which means the
// same in RE2 and Rust's regex, inside a class too.
func VRLRegex(pattern string) string {
	var b strings.Builder
	b.WriteString("r'")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '\\' && i+1 < len(pattern):
			if pattern[i+1] == '\'' {
				b.WriteString(`\x27`)
			} else {
				b.WriteByte(c)
				b.WriteByte(pattern[i+1])
			}
			i++
		case c == '\'':
			b.WriteString(`\x27`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("'")
	return b.String()
}
