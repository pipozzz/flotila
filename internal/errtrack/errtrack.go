// Package errtrack groups error lines of an app's output like an error
// tracker does, without an SDK: it joins the lines of a multi-line stack
// trace (Go, Python, Node, Java, Ruby, PHP) into one event, normalizes
// the text (numbers, hex, UUIDs, quoted values, line numbers) and keys a
// group by the exception type and the top frames (server/errors.go keeps
// the groups).
package errtrack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Line is one line of output from central logs.
type Line struct {
	Time    time.Time
	Msg     string
	Stream  string // stdout | stderr
	Level   string // error | warn | info | debug | ""
	Service string // the task group
	Alloc   string // the instance (8 characters)
	Task    string
	TraceID string
}

// Event is one error: the lines of a stack trace joined.
type Event struct {
	Time    time.Time
	Last    time.Time // its last line's
	Service string
	Alloc   string
	TraceID string
	Lines   []string
	// Source: "logs" (lines from central logs; "" too) or "traces" (an
	// OpenTelemetry exception event, Exception).
	Source string
	// Type and Message, when the source named them (an exception event's
	// exception.type and exception.message), win over the ones read from
	// the lines.
	Type, Message string
}

// Text is the event's lines joined by newlines.
func (e *Event) Text() string { return strings.Join(e.Lines, "\n") }

const (
	// MaxLines and MaxBytes cap one event (a runaway trace).
	MaxLines = 60
	MaxBytes = 8 << 10
	// joinGap: lines further apart than this are never one trace.
	joinGap = 2 * time.Second
)

var (
	// A line that starts an error without a level (stderr): a word that
	// says so, or the first line of a known trace.
	errWordRe = regexp.MustCompile(`(?i)\b(panic|fatal|exception|error|traceback|uncaught)\b|^Traceback \(most recent call last\)`)
	// Continuation lines of a trace, whatever the language.
	contRe = regexp.MustCompile(`^(\s+\S|\s*$|Caused by:|Suppressed:|\.\.\. \d+ more|goroutine \d+ \[|created by |\[signal |exit status \d+|Stack trace:|PHP Stack trace:|PHP\s+\d+\. |#\d+ |During handling of the above exception|The above exception was the direct cause|Exception in thread )`)
	// A Go frame's function line (not indented): pkg.Func(...).
	goFuncRe = regexp.MustCompile(`^[\w./*()\[\]{}%-]+\(.*\)$`)
	// An exception type line: java.lang.Foo: msg, TypeError: msg, ValueError.
	excLineRe = regexp.MustCompile(`^(?:Exception in thread "[^"]*" )?((?:[A-Za-z_$][\w$]*(?:\.|\\|::))*[\w$]*(?:Exception|Error|Exit|Interrupt|Throwable|Failure|Fault))(?:: ?(.*))?$`)
)

// isCont says whether l continues the open event e.
func isCont(e *Event, l string) bool {
	if contRe.MatchString(l) {
		return true
	}
	first := e.Lines[0]
	switch {
	case strings.HasPrefix(first, "panic:") || strings.HasPrefix(first, "fatal error:"):
		return goFuncRe.MatchString(l) // a Go frame's function line
	case strings.HasPrefix(l, "Traceback (most recent call last)"):
		// After a log line (Python's logger.exception), or chained after
		// "During handling of the above exception" and a blank line.
		if len(e.Lines) == 1 {
			return !excLineRe.MatchString(first)
		}
		for i := len(e.Lines) - 1; i >= 0; i-- {
			if t := strings.TrimSpace(e.Lines[i]); t != "" {
				return strings.HasPrefix(t, "During handling of the above exception") || strings.HasPrefix(t, "The above exception was the direct cause")
			}
		}
		return false
	case excLineRe.MatchString(l):
		// Python ends its traceback with the exception; Java names it
		// after a log line, before the frames. A second exception (after
		// one, or after frames) is a new error.
		if excLineRe.MatchString(first) || exceptions(e) > 0 {
			return false
		}
		return traceback(e) || !hasFrames(e)
	}
	return false
}

// traceback says whether e holds a Python traceback.
func traceback(e *Event) bool {
	for _, l := range e.Lines {
		if strings.HasPrefix(l, "Traceback (most recent call last)") {
			return true
		}
	}
	return false
}

// exceptions counts e's exception lines after its first line (after its
// last traceback's start: a chained exception has its own).
func exceptions(e *Event) int {
	n := 0
	for _, l := range e.Lines[1:] {
		switch {
		case strings.HasPrefix(l, "Traceback (most recent call last)"):
			n = 0
		case excLineRe.MatchString(l):
			n++
		}
	}
	return n
}

func hasFrames(e *Event) bool {
	for _, l := range e.Lines[1:] {
		if frameOf(l) != "" {
			return true
		}
	}
	return false
}

// isStart says whether a line that continues nothing starts an error.
func isStart(l Line) bool {
	if strings.TrimSpace(l.Msg) == "" {
		return false
	}
	if l.Level == "error" {
		return true
	}
	return l.Stream == "stderr" && l.Level == "" && (errWordRe.MatchString(l.Msg) || excLineRe.MatchString(strings.TrimSpace(l.Msg)))
}

// Join turns lines (oldest first) into events: a line that starts an
// error opens one per instance and task, and the lines that follow it
// within joinGap and look like a trace's are added to it. Lines that
// neither start nor continue an error are dropped. Structured (JSON)
// lines carry their own trace: one event each.
func Join(lines []Line) []*Event {
	type key struct{ svc, alloc, task string }
	open := map[key]*Event{}
	last := map[key]time.Time{}
	var out []*Event
	for _, l := range lines {
		k := key{l.Service, l.Alloc, l.Task}
		msg := strings.TrimRight(l.Msg, "\r\n")
		if e := open[k]; e != nil && l.Time.Sub(last[k]) <= joinGap && !strings.HasPrefix(strings.TrimSpace(msg), "{") && isCont(e, msg) {
			add(e, msg)
			last[k], e.Last = l.Time, l.Time
			if e.TraceID == "" {
				e.TraceID = l.TraceID
			}
			continue
		}
		delete(open, k)
		if text, ok := structured(msg); ok {
			if l.Level == "error" {
				e := &Event{Time: l.Time, Last: l.Time, Service: l.Service, Alloc: l.Alloc, TraceID: l.TraceID}
				for _, t := range strings.Split(text, "\n") {
					add(e, strings.TrimRight(t, "\r"))
				}
				out = append(out, e)
			}
			continue
		}
		l.Msg = msg
		if !isStart(l) {
			continue
		}
		e := &Event{Time: l.Time, Last: l.Time, Service: l.Service, Alloc: l.Alloc, TraceID: l.TraceID, Lines: []string{clip(msg, MaxBytes)}}
		open[k], last[k] = e, l.Time
		out = append(out, e)
	}
	for _, e := range out {
		// Trailing blank lines (a Go panic's) are not part of it.
		for len(e.Lines) > 1 && strings.TrimSpace(e.Lines[len(e.Lines)-1]) == "" {
			e.Lines = e.Lines[:len(e.Lines)-1]
		}
	}
	return out
}

// Exception makes an event of an OpenTelemetry exception event: its
// exception.type, exception.message and exception.stacktrace. The lines
// are the stack trace, after a "type: message" line when the trace does
// not carry the message itself (a Go stack, a Python traceback cut short).
func Exception(at time.Time, service, traceID, typ, msg, stack string) *Event {
	typ, msg = clip(strings.TrimSpace(typ), 200), strings.TrimSpace(msg)
	e := &Event{Time: at, Last: at, Service: service, TraceID: traceID, Source: "traces", Type: typ, Message: clip(msg, 1000)}
	stack = strings.TrimRight(stack, "\r\n\t ")
	head := strings.Trim(typ+": "+msg, ": ")
	if typ == "" || msg == "" {
		head = typ + msg
	}
	if head != "" && !strings.Contains(stack, head) {
		add(e, clip(head, MaxBytes))
	}
	if stack != "" {
		for _, l := range strings.Split(stack, "\n") {
			add(e, clip(strings.TrimRight(l, "\r"), MaxBytes))
		}
	}
	if len(e.Lines) == 0 {
		e.Lines = []string{"exception"}
	}
	return e
}

func add(e *Event, l string) {
	n := 0
	for _, x := range e.Lines {
		n += len(x) + 1
	}
	if len(e.Lines) >= MaxLines || n+len(l) > MaxBytes {
		return
	}
	e.Lines = append(e.Lines, l)
}

// structured reads a JSON log line: its message, error and stack as text.
func structured(msg string) (string, bool) {
	t := strings.TrimSpace(msg)
	if !strings.HasPrefix(t, "{") {
		return "", false
	}
	var m map[string]any
	if json.Unmarshal([]byte(t), &m) != nil {
		return "", false
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	text := str("msg", "message", "@message")
	if e := str("error", "err", "exception", "exc_info"); e != "" && !strings.Contains(e, "\n") {
		if text == "" {
			text = e
		} else {
			text += ": " + e
		}
	}
	stack := str("stack", "stacktrace", "stack_trace", "trace", "exc_info", "exception")
	if strings.Contains(stack, "\n") {
		if text == "" || strings.Contains(stack, text) {
			text = stack
		} else {
			text += "\n" + stack
		}
	}
	if text == "" {
		text = t
	}
	return text, true
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// ---------- normalizing ----------

var normRes = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://\S+`), "<url>"},
	{regexp.MustCompile(`\b[\w.+-]+@[\w-]+(?:\.[\w-]+)+\b`), "<email>"},
	{regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?`), "<time>"},
	{regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`), "<uuid>"},
	{regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`), "<hex>"},
	{regexp.MustCompile(`\b[0-9a-fA-F]{8,}\b`), "<hex?>"}, // with a digit (IDs, hashes; not words)
	{regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`), "<ip>"},
	{regexp.MustCompile(`(?:^|\s)(?:\.{0,2}/[\w.@~+-]+)+/?`), " <path>"},
	{regexp.MustCompile(`\b[A-Za-z_-]*\d[\w-]*\b`), "<id?>"}, // tokens with digits of 8 or more characters (request IDs)
	{regexp.MustCompile(`"(?:[^"\\]|\\.)*"`), `"<v>"`},
	{regexp.MustCompile(`'(?:[^'\\\n]|\\.)*'`), `'<v>'`},
	{regexp.MustCompile(`\d+(?:\.\d+)?`), "<n>"},
}

var spaceRe = regexp.MustCompile(`\s+`)

// Normalize makes one line comparable across occurrences: URLs, emails,
// times, UUIDs, hex values, addresses, paths, IDs with digits, quoted
// values and numbers replaced, spaces folded.
func Normalize(s string) string {
	for _, r := range normRes {
		if r.repl == "<id?>" {
			s = r.re.ReplaceAllStringFunc(s, func(m string) string {
				if len(m) >= 8 && strings.ContainsFunc(m, func(c rune) bool { return c < '0' || c > '9' }) {
					return "<id>"
				}
				return m
			})
			continue
		}
		if r.repl == "<hex?>" {
			s = r.re.ReplaceAllStringFunc(s, func(m string) string {
				if strings.ContainsAny(m, "0123456789") {
					return "<hex>"
				}
				return m
			})
			continue
		}
		s = r.re.ReplaceAllString(s, r.repl)
	}
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

// ---------- types and frames ----------

var (
	goPanicRe   = regexp.MustCompile(`^(panic|fatal error): (.*)$`)
	rubyRe      = regexp.MustCompile(`^(\S+?):\d+:in [` + "`" + `'](.+?)': (.*) \(([A-Z]\w*(?:::\w+)*)\)$`)
	phpRe       = regexp.MustCompile(`^(?:PHP )?(Fatal error|Warning|Parse error|Notice):\s+(?:Uncaught )?(?:([A-Za-z_\\][\w\\]*): )?(.*?)(?: in (\S+?)(?::\d+| on line \d+))?$`)
	pyFrameRe   = regexp.MustCompile(`^\s+File "([^"]+)", line \d+, in (\S+)`)
	jvFrameRe   = regexp.MustCompile(`^\s+at ([\w$.<>/]+)\(`)
	nodeFrameRe = regexp.MustCompile(`^\s+at (?:async )?(?:(\S+) \((.+?)(?::\d+)*\)|(.+?)(?::\d+)+)$`)
	rbFrameRe   = regexp.MustCompile(`^\s+from (\S+?):\d+:in [` + "`" + `'](.+?)'$`)
	phpFrameRe  = regexp.MustCompile(`^#\d+ (?:(\S+?)\(\d+\): )?(\S+?)\(`)
	goFileRe    = regexp.MustCompile(`^\t(\S+?)(?::\d+)?(?: \+0x[0-9a-f]+)?$`)
	levelPrefix = regexp.MustCompile(`(?i)^(?:<time>\s*)?(?:\[?(?:error|err|fatal|panic|critical|crit|e)\]?:?\s+)?`)
)

// frameOf is a line's frame (function or file, no line numbers), or "".
func frameOf(l string) string {
	if m := pyFrameRe.FindStringSubmatch(l); m != nil {
		return base(m[1]) + " in " + m[2]
	}
	if m := jvFrameRe.FindStringSubmatch(l); m != nil {
		return m[1]
	}
	if m := rbFrameRe.FindStringSubmatch(l); m != nil {
		return base(m[1]) + " in " + m[2]
	}
	if m := nodeFrameRe.FindStringSubmatch(l); m != nil {
		if m[1] != "" {
			return m[1]
		}
		return base(m[3])
	}
	if m := phpFrameRe.FindStringSubmatch(l); m != nil {
		return m[2]
	}
	return ""
}

// base strips directories that differ between machines: the last two
// path elements.
func base(p string) string {
	p = strings.TrimPrefix(p, "file://")
	parts := strings.Split(p, "/")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, "/")
}

// Summary is what groups an event: its exception type, message, top
// frames, and the fingerprint over them.
type Summary struct {
	Type    string
	Message string // the first occurrence's, as printed
	Frames  []string
	// Fingerprint (16 hex digits) keys the group within an app's service.
	Fingerprint string
}

// Title is the group's one line: type and message.
func (s Summary) Title() string {
	t := s.Message
	if s.Type != "" {
		if t == "" {
			t = s.Type
		} else {
			t = s.Type + ": " + t
		}
	}
	return clip(t, 200)
}

// Culprit is the top frame ("" when the trace had none).
func (s Summary) Culprit() string {
	if len(s.Frames) == 0 {
		return ""
	}
	return s.Frames[0]
}

// topFrames: how many frames key a group.
const topFrames = 3

// Summarize reads an event's type, message and frames and fingerprints
// it with the service: the type and top frames when it has frames, the
// type and normalized message when it has none, the normalized first
// line when it has no type either.
func Summarize(service string, e *Event) Summary {
	var s Summary
	var goFrames []string
	py := false
	for i, l := range e.Lines {
		t := strings.TrimSpace(l)
		switch {
		case i == 0 && goPanicRe.MatchString(t):
			m := goPanicRe.FindStringSubmatch(t)
			s.Type, s.Message = m[1], m[2]
			if rest, ok := strings.CutPrefix(m[2], "runtime error: "); ok {
				s.Type, s.Message = "runtime error", rest
			}
		case strings.HasPrefix(t, "Traceback (most recent call last)"):
			py = true
		case rubyRe.MatchString(t) && s.Type == "":
			m := rubyRe.FindStringSubmatch(t)
			s.Type, s.Message = m[4], m[3]
			s.Frames = append(s.Frames, base(m[1])+" in "+m[2])
		case phpRe.MatchString(t) && s.Type == "":
			m := phpRe.FindStringSubmatch(t)
			s.Type, s.Message = m[2], m[3]
			if s.Type == "" {
				s.Type = m[1]
			}
			if m[4] != "" && len(s.Frames) == 0 {
				s.Frames = append(s.Frames, base(m[4]))
			}
		case excLineRe.MatchString(t) && !strings.HasPrefix(t, "Caused by"):
			m := excLineRe.FindStringSubmatch(t)
			// Python: the last exception line is the one raised; the
			// others: the first named one (Caused by is the cause).
			if py || s.Type == "" {
				s.Type, s.Message = m[1], m[2]
			}
		default:
			if f := frameOf(l); f != "" {
				s.Frames = append(s.Frames, f)
			} else if m := goFileRe.FindStringSubmatch(l); m != nil && i > 0 && goFuncRe.MatchString(strings.TrimSpace(e.Lines[i-1])) {
				fn := strings.TrimSpace(e.Lines[i-1])
				if j := strings.LastIndex(fn, "("); j > 0 {
					fn = fn[:j]
				}
				goFrames = append(goFrames, fn)
			}
		}
	}
	if len(goFrames) > 0 {
		// The panicking function: skip the runtime's own frames.
		for _, f := range goFrames {
			// The OpenTelemetry SDK's own frames: RecordError taking the stack.
			if !strings.HasPrefix(f, "runtime.") && f != "panic" && !strings.HasPrefix(f, "panic(") && !strings.HasPrefix(f, "go.opentelemetry.io/") {
				s.Frames = append(s.Frames, f)
			}
		}
	}
	if py {
		// Python prints the innermost frame last.
		for i, j := 0, len(s.Frames)-1; i < j; i, j = i+1, j-1 {
			s.Frames[i], s.Frames[j] = s.Frames[j], s.Frames[i]
		}
	}
	if len(s.Frames) > topFrames {
		s.Frames = s.Frames[:topFrames]
	}
	if e.Type != "" {
		s.Type = e.Type
		if e.Message != "" || s.Message == "" {
			s.Message = e.Message
		}
	}
	key := service + "\x00" + s.Type + "\x00"
	switch {
	case s.Type != "" && len(s.Frames) > 0:
		key += strings.Join(s.Frames, "\x00")
	case s.Type != "":
		key += Normalize(s.Message)
	default:
		first := strings.TrimSpace(e.Lines[0])
		if text, ok := structured(first); ok {
			first = strings.SplitN(text, "\n", 2)[0]
		}
		s.Message = first
		key += levelPrefix.ReplaceAllString(Normalize(first), "")
	}
	s.Message = strings.TrimSpace(s.Message)
	sum := sha256.Sum256([]byte(key))
	s.Fingerprint = hex.EncodeToString(sum[:8])
	return s
}
