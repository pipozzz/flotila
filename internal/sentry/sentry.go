// Package sentry reads what Sentry SDKs send: envelopes
// (https://develop.sentry.dev/sdk/envelopes/) and the error events in
// them, reduced to what an error group keeps: exception types and
// messages, stack frames, release and environment, the trace ID. Nothing
// else of an event is parsed (user, request, cookies, headers,
// breadcrumbs, tags, extra, frame variables), so none of it is stored.
package sentry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/errtrack"
)

const (
	// MaxEnvelope is the largest envelope read, after decompression.
	MaxEnvelope = 5 << 20
	// MaxEvent is the largest event item kept; a larger one is dropped.
	MaxEvent = 1 << 20
	// MaxItems: an envelope with more items is refused.
	MaxItems = 100
)

// Envelope is a parsed envelope: its header's event ID and its items.
type Envelope struct {
	EventID string
	Items   []Item
}

// Item is one item; TooLarge items carry no payload.
type Item struct {
	Type     string
	Payload  []byte
	TooLarge bool
}

var eventIDRe = regexp.MustCompile(`^[0-9a-fA-F-]{32,36}$`)

// Parse reads an envelope: a header line, then items of a header line
// and a payload (of the header's length, else up to the next newline).
func Parse(b []byte) (*Envelope, error) {
	if len(b) > MaxEnvelope {
		return nil, errors.New("envelope too large")
	}
	line, rest := cutLine(b)
	var h struct {
		EventID string `json:"event_id"`
	}
	if err := json.Unmarshal(line, &h); err != nil {
		return nil, fmt.Errorf("envelope header: %w", err)
	}
	env := &Envelope{}
	if eventIDRe.MatchString(h.EventID) {
		env.EventID = strings.ToLower(strings.ReplaceAll(h.EventID, "-", ""))
	}
	for len(bytes.TrimSpace(rest)) > 0 {
		if len(env.Items) == MaxItems {
			return nil, fmt.Errorf("more than %d items", MaxItems)
		}
		line, rest = cutLine(rest)
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ih struct {
			Type   string `json:"type"`
			Length *int64 `json:"length"`
		}
		if err := json.Unmarshal(line, &ih); err != nil {
			return nil, fmt.Errorf("item header: %w", err)
		}
		var payload []byte
		if ih.Length != nil {
			n := *ih.Length
			if n < 0 || n > int64(len(rest)) {
				return nil, errors.New("item length beyond the envelope")
			}
			payload, rest = rest[:n], rest[n:]
			if len(rest) > 0 && rest[0] == '\n' {
				rest = rest[1:]
			}
		} else {
			payload, rest = cutLine(rest)
		}
		it := Item{Type: clip(ih.Type, 64)}
		if len(payload) > MaxEvent {
			it.TooLarge = true
		} else {
			it.Payload = payload
		}
		env.Items = append(env.Items, it)
	}
	return env, nil
}

func cutLine(b []byte) (line, rest []byte) {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[:i], b[i+1:]
	}
	return b, nil
}

// Event is what an error group keeps of an SDK event.
type Event struct {
	EventID     string
	Time        time.Time
	Release     string
	Environment string
	Platform    string
	TraceID     string
	Fingerprint []string
	// Exceptions as Sentry orders them: the cause first, the one raised
	// last.
	Exceptions []Exception
}

// Exception is one exception of a (chained) error.
type Exception struct {
	Type   string
	Value  string
	Module string
	// Frames as Sentry orders them: the outermost first, the innermost
	// (where it was raised) last.
	Frames []Frame
}

// Frame is one stack frame.
type Frame struct {
	File     string
	Module   string
	Function string
	Line     int
	InApp    *bool
}

// raw shapes of an event (only the fields read).
type rawFrame struct {
	Filename string `json:"filename"`
	AbsPath  string `json:"abs_path"`
	Module   string `json:"module"`
	Function string `json:"function"`
	Lineno   any    `json:"lineno"`
	InApp    *bool  `json:"in_app"`
}

type rawException struct {
	Type       string `json:"type"`
	Value      any    `json:"value"`
	Module     string `json:"module"`
	Stacktrace *struct {
		Frames []rawFrame `json:"frames"`
	} `json:"stacktrace"`
}

type rawEvent struct {
	EventID     string          `json:"event_id"`
	Timestamp   any             `json:"timestamp"`
	Release     any             `json:"release"`
	Environment any             `json:"environment"`
	Platform    string          `json:"platform"`
	Fingerprint []any           `json:"fingerprint"`
	Exception   json.RawMessage `json:"exception"`
	Contexts    struct {
		Trace struct {
			TraceID string `json:"trace_id"`
		} `json:"trace"`
	} `json:"contexts"`
}

const (
	maxExceptions = 10
	maxFrames     = 250
	maxFP         = 20
)

var traceIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ParseEvent reads an event item's payload; now is the time when the
// event has none (or one far off).
func ParseEvent(b []byte, now time.Time) (*Event, error) {
	var r rawEvent
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	e := &Event{Time: now, Release: clip(str(r.Release), 200), Environment: clip(str(r.Environment), 64),
		Platform: clip(r.Platform, 32)}
	if eventIDRe.MatchString(r.EventID) {
		e.EventID = strings.ToLower(strings.ReplaceAll(r.EventID, "-", ""))
	}
	if t, ok := timestamp(r.Timestamp); ok && t.Before(now.Add(time.Minute)) && now.Sub(t) < 24*time.Hour {
		e.Time = t
	}
	if traceIDRe.MatchString(r.Contexts.Trace.TraceID) {
		e.TraceID = r.Contexts.Trace.TraceID
	}
	for i, f := range r.Fingerprint {
		if i == maxFP {
			break
		}
		e.Fingerprint = append(e.Fingerprint, clip(str(f), 200))
	}
	// "exception": {"values": [...]} or (older SDKs) the list itself.
	var excs []rawException
	if len(r.Exception) > 0 && r.Exception[0] == '[' {
		_ = json.Unmarshal(r.Exception, &excs)
	} else if len(r.Exception) > 0 {
		var v struct {
			Values []rawException `json:"values"`
		}
		_ = json.Unmarshal(r.Exception, &v)
		excs = v.Values
	}
	if len(excs) > maxExceptions {
		excs = excs[len(excs)-maxExceptions:] // the one raised is last
	}
	for _, x := range excs {
		ex := Exception{Type: clip(x.Type, 200), Value: clip(str(x.Value), 1000), Module: clip(x.Module, 200)}
		if x.Stacktrace != nil {
			fs := x.Stacktrace.Frames
			if len(fs) > maxFrames {
				fs = fs[len(fs)-maxFrames:] // the innermost are last
			}
			for _, f := range fs {
				file := f.Filename
				if file == "" {
					file = f.AbsPath
				}
				ln, _ := num(f.Lineno)
				ex.Frames = append(ex.Frames, Frame{File: clip(stripQuery(file), 300), Module: clip(f.Module, 200),
					Function: clip(f.Function, 200), Line: int(min(max(ln, 0), 1e7)), InApp: f.InApp})
			}
		}
		if ex.Type != "" || ex.Value != "" {
			e.Exceptions = append(e.Exceptions, ex)
		}
	}
	return e, nil
}

// HasException: the event carries an exception (events without one,
// messages and transactions, are not error groups).
func (e *Event) HasException() bool { return len(e.Exceptions) > 0 }

// Main is the exception raised (the last one).
func (e *Event) Main() *Exception { return &e.Exceptions[len(e.Exceptions)-1] }

// appFrames are the frames that describe the app, innermost first:
// those marked in_app when any is, else those not marked otherwise.
func (x *Exception) appFrames() []Frame {
	marked := false
	for _, f := range x.Frames {
		if f.InApp != nil && *f.InApp {
			marked = true
			break
		}
	}
	var out []Frame
	for i := len(x.Frames) - 1; i >= 0; i-- {
		f := x.Frames[i]
		if marked && (f.InApp == nil || !*f.InApp) {
			continue
		}
		if !marked && f.InApp != nil && !*f.InApp {
			continue
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		for i := len(x.Frames) - 1; i >= 0; i-- {
			out = append(out, x.Frames[i])
		}
	}
	return out
}

// key is a frame without its line: what stays the same across builds.
func (f Frame) key() string {
	where := f.Module
	if where == "" {
		where = base(f.File)
	}
	switch {
	case where == "":
		return f.Function
	case f.Function == "":
		return where
	}
	return where + " in " + f.Function
}

// String is a frame as shown: file:line in function.
func (f Frame) String() string {
	where := base(f.File)
	if where == "" {
		where = f.Module
	}
	if where != "" && f.Line > 0 {
		where += ":" + strconv.Itoa(f.Line)
	}
	switch {
	case where == "":
		return f.Function
	case f.Function == "":
		return where
	}
	return where + " in " + f.Function
}

const (
	topFrames  = 3  // frames that key a group
	showFrames = 10 // frames a group shows
)

// Summary is what keys and names an event's group.
type Summary struct {
	Type, Message string
	Culprit       string   // the top app frame, without a line
	Frames        []string // the top app frames as shown, innermost first
	Fingerprint   string   // 16 hex digits
}

// Summarize keys an event: the SDK's fingerprint when it sent one
// ("{{ default }}" standing for the default), else the raised
// exception's type and top app frames (its normalized message when it
// has no frames).
func (e *Event) Summarize() Summary {
	x := e.Main()
	fr := x.appFrames()
	s := Summary{Type: x.Type, Message: Scrub(x.Value)}
	var keys []string
	for i, f := range fr {
		if i == topFrames {
			break
		}
		keys = append(keys, f.key())
	}
	for i, f := range fr {
		if i == showFrames {
			break
		}
		s.Frames = append(s.Frames, f.String())
	}
	if len(keys) > 0 {
		s.Culprit = keys[0]
	}
	def := "sdk\x00" + x.Type + "\x00"
	if len(keys) > 0 {
		def += strings.Join(keys, "\x00")
	} else {
		def += errtrack.Normalize(x.Value)
	}
	key := def
	if len(e.Fingerprint) > 0 {
		parts := make([]string, len(e.Fingerprint))
		for i, p := range e.Fingerprint {
			if t := strings.ReplaceAll(p, " ", ""); t == "{{default}}" {
				p = def
			}
			parts[i] = p
		}
		key = "sdk-fp\x00" + strings.Join(parts, "\x00")
	}
	sum := sha256.Sum256([]byte(key))
	s.Fingerprint = hex.EncodeToString(sum[:8])
	return s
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

// Text is the sample an event leaves: the exceptions, the one raised
// first, each with its frames innermost first, then release and
// environment; at most errtrack's lines and bytes.
func (e *Event) Text() string {
	var lines []string
	for i := len(e.Exceptions) - 1; i >= 0 && len(lines) < errtrack.MaxLines; i-- {
		x := e.Exceptions[i]
		head := x.Type
		if v := Scrub(x.Value); v != "" {
			if head != "" {
				head += ": "
			}
			head += v
		}
		if i < len(e.Exceptions)-1 {
			head = "Caused by: " + head
		}
		lines = append(lines, head)
		for j := len(x.Frames) - 1; j >= 0 && j >= len(x.Frames)-20; j-- {
			lines = append(lines, "  at "+x.Frames[j].String())
		}
	}
	var meta []string
	if e.Release != "" {
		meta = append(meta, "release "+e.Release)
	}
	if e.Environment != "" {
		meta = append(meta, "environment "+e.Environment)
	}
	if len(meta) > 0 {
		lines = append(lines, "("+strings.Join(meta, ", ")+")")
	}
	if len(lines) > errtrack.MaxLines {
		lines = lines[:errtrack.MaxLines]
	}
	return clip(strings.Join(lines, "\n"), errtrack.MaxBytes)
}

var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	ipv4Re  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	ipv6Re  = regexp.MustCompile(`\b(?:[0-9a-fA-F]{1,4}:){4,7}[0-9a-fA-F]{1,4}\b`)
)

// Scrub replaces email and IP addresses in an exception's message.
func Scrub(s string) string {
	s = emailRe.ReplaceAllString(s, "<email>")
	s = ipv4Re.ReplaceAllString(s, "<ip>")
	return ipv6Re.ReplaceAllString(s, "<ip>")
}

// base keeps a path's last two elements (machines differ in the rest).
func base(p string) string {
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
		if j := strings.IndexByte(p, '/'); j >= 0 {
			p = p[j:] // a URL's host left out
		}
	}
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, "/")
}

// stripQuery drops a URL's query and fragment (cache busters, tokens).
func stripQuery(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return s[:i]
	}
	return s
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func num(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x > 1e9 || x < -1e9 {
			return 0, false
		}
		return int(x), true
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}

func timestamp(v any) (time.Time, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || x <= 0 || x > 1e11 {
			return time.Time{}, false
		}
		sec, frac := math.Modf(x)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true
	case string:
		for _, l := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999"} {
			if t, err := time.Parse(l, x); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

// clip cuts s to at most n bytes on a rune boundary, invalid UTF-8
// replaced.
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
