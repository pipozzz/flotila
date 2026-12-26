package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"text/template/parse"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Notification message templates: a channel's "templates" maps an event
// kind (or "default") to a text/template that replaces the built-in text
// (title = first line, the rest = detail). The template sees only a map of
// the event's documented fields (notifyTemplateData), may call only the
// functions in tmplAllowed, and cannot define, include or range. Every
// value an action prints is escaped for the channel's format by a hidden
// last command added to the parse tree (tmplEscaper); the template's own
// text is the admin's markup. Rendering writes into a capped buffer and
// runs under a deadline; any error falls back to the built-in text. The
// template only makes text: the destination (URL, chat, recipients) is
// the channel's and never comes from it.

const (
	tmplMaxBytes   = 4096     // one template's source
	tmplMaxCount   = 20       // templates per channel
	tmplMaxTotal   = 40 << 10 // all of a channel's templates, JSON-encoded (a variable holds 64 KiB)
	tmplMaxOut     = 8192     // rendered text
	tmplMaxLayout  = 64       // date layout
	tmplBudget     = 200 * time.Millisecond
	tmplSendPeriod = 10 * time.Second // preview sends per channel
)

// tmplFields are the keys of the data a template sees (documented in
// docs/guide/notifications.md).
var tmplFields = []string{"Kind", "Severity", "Project", "Environment", "App", "Name", "Message", "Title", "Text", "Link", "Time", "Resolved", "Rule", "Icon", "Runbook"}

// tmplAllowed are the functions a template may call: text/template's
// comparison and logic builtins without call, printf, html, js and
// urlquery, plus the helpers in tmplHelpers.
var tmplAllowed = []string{"and", "or", "not", "len", "index", "eq", "ne", "lt", "le", "gt", "ge", "print",
	"upper", "lower", "trim", "trunc", "replace", "contains", "hasPrefix", "hasSuffix", "default", "date"}

// capStr keeps a helper's result within the output cap.
func capStr(s string) string {
	if len(s) <= tmplMaxOut {
		return s
	}
	return strings.ToValidUTF8(s[:tmplMaxOut], "")
}

// tmplPrint is print with the output cap checked as it goes.
func tmplPrint(args ...any) (string, error) {
	var b strings.Builder
	for i, a := range args {
		s := fmt.Sprint(a)
		if i > 0 {
			if _, isStr := a.(string); !isStr {
				if _, prevStr := args[i-1].(string); !prevStr {
					b.WriteByte(' ')
				}
			}
		}
		if b.Len()+len(s) > tmplMaxOut {
			return "", errTmplTooLong
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

var tmplHelpers = template.FuncMap{
	"print": tmplPrint,
	"upper": func(s string) string { return capStr(strings.ToUpper(s)) },
	"lower": func(s string) string { return capStr(strings.ToLower(s)) },
	"trim":  strings.TrimSpace,
	"trunc": func(n int, s string) string {
		if n < 1 {
			return ""
		}
		return truncRunes(s, n)
	},
	"replace": func(old, repl, s string) (string, error) {
		if old == "" {
			return "", errors.New("replace: empty old string")
		}
		if n := strings.Count(s, old); n > 0 && len(s)+n*(len(repl)-len(old)) > tmplMaxOut {
			return "", errors.New("replace: result too long")
		}
		return strings.ReplaceAll(s, old, repl), nil
	},
	"contains":  func(sub, s string) bool { return strings.Contains(s, sub) },
	"hasPrefix": func(p, s string) bool { return strings.HasPrefix(s, p) },
	"hasSuffix": func(p, s string) bool { return strings.HasSuffix(s, p) },
	"default": func(d string, s any) string {
		if v, ok := s.(string); ok && v != "" {
			return v
		}
		if v, ok := s.(bool); ok {
			return strconv.FormatBool(v)
		}
		return d
	},
	// date formats .Time (RFC 3339) with a Go layout, in UTC or a zone.
	"date": func(layout, ts string, zone ...string) (string, error) {
		if len(layout) > tmplMaxLayout || (len(zone) > 0 && len(zone[0]) > tmplMaxLayout) {
			return "", errors.New("date: layout too long")
		}
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			return "", errors.New("date: not an RFC 3339 time")
		}
		if len(zone) > 0 {
			loc, err := time.LoadLocation(zone[0])
			if err != nil {
				return "", fmt.Errorf("date: unknown time zone %q", zone[0])
			}
			t = t.In(loc)
		}
		return t.Format(layout), nil
	},
}

// tmplKeys are the keys a channel's templates may use.
func tmplKeys() []string { return append([]string{"default"}, notifyEvents...) }

// tmplEscaper escapes a printed value for the channel's format: Slack's
// and Google Chat's control characters as entities, Markdown for
// Discord, Mattermost and Teams (and their @everyone-style mentions);
// the other kinds send plain text (Matrix's HTML part escapes the whole
// message, emails are text/plain, JSON bodies are encoded).
func tmplEscaper(kind string) func(string) string {
	switch kind {
	case "slack", "googlechat":
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
		return r.Replace
	case "discord", "mattermost", "teams":
		return escapeMarkdown
	}
	return func(s string) string { return s }
}

var mdEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`,
	"[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`, "<", `\<`, ">", `\>`, "#", `\#`)

// escapeMarkdown escapes Markdown and breaks channel-wide mentions with a
// zero-width space after the @.
func escapeMarkdown(s string) string {
	if isBareURL(s) { // .Link: backslashes would break the autolink
		return s
	}
	s = mdEscaper.Replace(s)
	for _, m := range []string{"@everyone", "@here", "@channel", "@all"} {
		s = replaceFold(s, m, "@​"+m[1:])
	}
	return s
}

// isBareURL: the whole value is one http(s) URL without spaces, brackets,
// quotes, backticks, pipes or an @, which chat Markdown autolinks as it is
// (it cannot mask a link, start code or mention anyone).
func isBareURL(s string) bool {
	if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
		return false
	}
	if strings.ContainsFunc(s, func(r rune) bool {
		return r <= ' ' || r > '~' || strings.ContainsRune("[]()<>`'\"|@\\*_~", r)
	}) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Host != ""
}

// replaceFold replaces old (lowercase ASCII) in s, ignoring case.
func replaceFold(s, old, repl string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if i+len(old) <= len(s) && strings.EqualFold(s[i:i+len(old)], old) {
			b.WriteString(repl)
			i += len(old)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// parseNotifyTemplate parses a template and checks it uses only what is
// allowed, then appends the escaper to every printing action.
func parseNotifyTemplate(src, kind string) (*template.Template, error) {
	if len(src) > tmplMaxBytes {
		return nil, fmt.Errorf("longer than %d bytes", tmplMaxBytes)
	}
	if !utf8.ValidString(src) {
		return nil, errors.New("not valid UTF-8")
	}
	if strings.TrimSpace(src) == "" {
		return nil, errors.New("empty")
	}
	esc := tmplEscaper(kind)
	funcs := template.FuncMap{"_esc": func(v any) string { return esc(capStr(fmt.Sprint(v))) }}
	for k, f := range tmplHelpers {
		funcs[k] = f
	}
	// call, printf, html, js, urlquery and slice are refused by the tree
	// check below; overriding call is a second lock.
	funcs["call"] = func(...any) (string, error) { return "", errors.New("call is not allowed") }
	t, err := template.New("t").Funcs(funcs).Option("missingkey=error").Parse(src)
	if err != nil {
		return nil, tmplErr(err)
	}
	if len(t.Templates()) > 1 {
		return nil, errors.New("define and block are not allowed")
	}
	if t.Tree == nil || t.Tree.Root == nil {
		return nil, errors.New("empty")
	}
	if err := checkTmplNode(t.Tree.Root); err != nil {
		return nil, err
	}
	addEscaper(t.Tree.Root)
	return t, nil
}

// tmplErr shortens text/template's messages ("template: t:1:5: …").
func tmplErr(err error) error {
	msg := strings.TrimPrefix(err.Error(), "template: ")
	msg = strings.ReplaceAll(msg, `executing "t" at `, "at ")
	if strings.HasPrefix(msg, "t:") {
		msg = "line " + msg[2:]
	}
	return errors.New(msg)
}

// checkTmplNode allows text, fields, variables, constants, if and with,
// and calls of the allowed functions only.
func checkTmplNode(n parse.Node) error {
	switch n := n.(type) {
	case nil:
		return nil
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, c := range n.Nodes {
			if err := checkTmplNode(c); err != nil {
				return err
			}
		}
	case *parse.TextNode, *parse.CommentNode, *parse.DotNode, *parse.FieldNode, *parse.VariableNode,
		*parse.StringNode, *parse.NumberNode, *parse.BoolNode, *parse.NilNode:
		return nil
	case *parse.ActionNode:
		return checkTmplNode(n.Pipe)
	case *parse.IfNode:
		return checkBranch(&n.BranchNode)
	case *parse.WithNode:
		return checkBranch(&n.BranchNode)
	case *parse.RangeNode:
		return errors.New("range is not allowed")
	case *parse.TemplateNode:
		return errors.New("template is not allowed")
	case *parse.BreakNode, *parse.ContinueNode:
		return errors.New("break and continue are not allowed")
	case *parse.PipeNode:
		if n == nil {
			return nil
		}
		for _, c := range n.Cmds {
			if err := checkTmplNode(c); err != nil {
				return err
			}
		}
	case *parse.CommandNode:
		for _, a := range n.Args {
			if err := checkTmplNode(a); err != nil {
				return err
			}
		}
	case *parse.IdentifierNode:
		if !slices.Contains(tmplAllowed, n.Ident) {
			return fmt.Errorf("function %q is not allowed (allowed: %s)", n.Ident, strings.Join(tmplAllowed, ", "))
		}
	case *parse.ChainNode:
		return checkTmplNode(n.Node)
	default:
		return fmt.Errorf("%s is not allowed", n.String())
	}
	return nil
}

func checkBranch(b *parse.BranchNode) error {
	for _, n := range []parse.Node{b.Pipe, b.List, b.ElseList} {
		if l, ok := n.(*parse.ListNode); ok && l == nil {
			continue
		}
		if err := checkTmplNode(n); err != nil {
			return err
		}
	}
	return nil
}

// addEscaper appends "| _esc" to every action that prints.
func addEscaper(n parse.Node) {
	switch n := n.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			addEscaper(c)
		}
	case *parse.ActionNode:
		if len(n.Pipe.Decl) > 0 {
			return
		}
		id := parse.NewIdentifier("_esc").SetPos(n.Pos)
		n.Pipe.Cmds = append(n.Pipe.Cmds, &parse.CommandNode{NodeType: parse.NodeCommand, Pos: n.Pos, Args: []parse.Node{id}})
	case *parse.IfNode:
		addEscaper(n.List)
		addEscaper(n.ElseList)
	case *parse.WithNode:
		addEscaper(n.List)
		addEscaper(n.ElseList)
	}
}

// capWriter fails once more than max bytes are written, which stops the
// template's execution.
type capWriter struct {
	b   bytes.Buffer
	max int
}

var errTmplTooLong = fmt.Errorf("output longer than %d bytes", tmplMaxOut)

func (w *capWriter) Write(p []byte) (int, error) {
	if w.b.Len()+len(p) > w.max {
		return 0, errTmplTooLong
	}
	return w.b.Write(p)
}

// notifyTemplateData is what a template sees: the event's documented
// fields as plain values (no methods, nothing of the server).
func notifyTemplateData(e event) map[string]any {
	sev := []string{"info", "info", "warning", "error", "critical"}[e.severity()]
	project, env, name := e.Project, "", e.Name
	if parts := strings.Split(e.Name, app.Sep); len(parts) == 3 {
		project, env, name = parts[0], parts[1], parts[2]
	}
	text := e.builtinText()
	title, _, _ := strings.Cut(text, "\n")
	icon, _, _ := strings.Cut(title, " ")
	link := e.AckURL
	if link == "" {
		link = e.link
	}
	ts := ""
	if !e.Time.IsZero() {
		ts = e.Time.UTC().Format(time.RFC3339)
	}
	return map[string]any{"Kind": e.Event, "Severity": sev, "Project": project, "Environment": env,
		"App": strings.ReplaceAll(e.Name, app.Sep, "/"), "Name": name, "Message": e.Detail,
		"Title": title, "Text": text, "Link": link, "Time": ts, "Resolved": e.Resolved, "Rule": e.Rule, "Icon": icon,
		"Runbook": absoluteRunbook(e.Runbook)}
}

// renderNotifyTemplate renders src for the event in the channel kind's
// format, under the time budget and output cap.
func renderNotifyTemplate(src, kind string, e event) (string, error) {
	t, err := parseNotifyTemplate(src, kind)
	if err != nil {
		return "", err
	}
	data := notifyTemplateData(e)
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- result{err: errors.New("template failed")}
			}
		}()
		w := &capWriter{max: tmplMaxOut}
		err := t.Execute(w, data)
		done <- result{w.b.String(), err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(tmplBudget):
		return "", errors.New("took too long")
	}
	if r.err != nil {
		if errors.Is(r.err, errTmplTooLong) {
			return "", errTmplTooLong
		}
		return "", tmplErr(r.err)
	}
	out := cleanTmplOutput(r.out)
	if out == "" {
		return "", errors.New("the output is empty")
	}
	return out, nil
}

// cleanTmplOutput drops control characters except newline and tab (no
// header or terminal tricks), and blank space around.
func cleanTmplOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// templateFor is the channel's template for an event: its kind's, else
// "default". Digests and cost reports keep their own text.
func templateFor(c *store.Channel, ev string) string {
	if len(c.Templates) == 0 || ev == "digest" {
		return ""
	}
	if t := c.Templates[ev]; t != "" {
		return t
	}
	return c.Templates["default"]
}

// applyTemplate sets the event's text from the channel's template, or
// leaves the built-in text when there is none or it fails.
func applyTemplate(c *store.Channel, e event) event {
	src := templateFor(c, e.Event)
	if src == "" {
		return e
	}
	out, err := renderNotifyTemplate(src, c.Kind, e)
	if err != nil {
		slog.Warn("notify: template failed, sent the built-in text", "channel", c.Name, "event", e.Event, "err", err)
		return e
	}
	e.custom = out
	return e
}

// tmplSample is the sample event a template is checked and previewed with.
func tmplSample(ev string) event {
	now := time.Now().UTC().Truncate(time.Second)
	e := event{Event: ev, Name: "shop" + app.Sep + "production" + app.Sep + "web", Project: "shop", Time: now,
		Detail: "web: health check failing for 2 minutes (exit code 1)", link: "https://flotila.example.com/#/events?project=shop"}
	switch {
	case ev == "default" || ev == "":
		e.Event = "deploy_failed"
	case ev == "test":
		e.Name, e.Project, e.Detail = "", "", "sent by admin; this channel works"
	case slices.Contains(alertEvents, ev):
		e.Rule, e.Detail, e.Runbook = ev, "2 of 3 instances running for 5 minutes", defaultRunbook(ev)
		e.AckURL = "https://flotila.example.com/ack/0123456789abcdef"
	case strings.HasPrefix(ev, "db_"):
		e.Name = "shop" + app.Sep + "production" + app.Sep + "pg"
	case strings.HasPrefix(ev, "auth_") || strings.HasPrefix(ev, "token_") || ev == "user_invited" || ev == "invite_accepted" || ev == "node_maintenance" || ev == "health_check_failed" || ev == "flotila_update_available":
		e.Name, e.Project = "", ""
	}
	return e
}

// checkTemplates validates a channel's templates: known keys, the count
// and size caps, and a render of each against sample data (catches
// unknown fields and functions).
func checkTemplates(c *store.Channel) error {
	if len(c.Templates) > tmplMaxCount {
		return fmt.Errorf("templates: at most %d", tmplMaxCount)
	}
	keys := make([]string, 0, len(c.Templates))
	for k := range c.Templates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !slices.Contains(tmplKeys(), k) {
			return fmt.Errorf("templates: %q is not an event (use default or one of the events)", truncRunes(k, 40))
		}
		src := c.Templates[k]
		if strings.TrimSpace(src) == "" {
			delete(c.Templates, k)
			continue
		}
		samples := []event{tmplSample(k)}
		if k == "default" { // also as an alert and a resolution
			a := tmplSample("service_down")
			b := a
			b.Resolved, b.AckURL = true, ""
			samples = append(samples, a, b)
		}
		for _, e := range samples {
			if _, err := renderNotifyTemplate(src, c.Kind, e); err != nil {
				return fmt.Errorf("templates.%s: %w", k, err)
			}
		}
	}
	if len(c.Templates) == 0 {
		c.Templates = nil
	}
	// The channel is one Nomad variable (at most 64 KiB) and json.Marshal
	// writes <, > and & as 6 bytes each: cap the encoded size, not the
	// source's.
	if b, _ := json.Marshal(c.Templates); len(b) > tmplMaxTotal {
		return fmt.Errorf("templates: together longer than %d KiB encoded (%d bytes)", tmplMaxTotal>>10, len(b))
	}
	return nil
}

// eventLink is a link to the event log of the event's project in the UI
// (FLOTILA_PUBLIC_URL or the on-call public URL), "" without one.
func (s *Server) eventLink(e event) string {
	b := s.ackBase()
	if b == "" {
		return ""
	}
	if e.Project == "" {
		return b + "/#/events"
	}
	return b + "/#/events?project=" + url.QueryEscape(e.Project)
}

// ---------- preview (admin) ----------

type previewReq struct {
	Kind     string  `json:"kind"`     // the channel's kind; for a channel not saved yet
	Event    string  `json:"event"`    // default "default"
	Template *string `json:"template"` // unsaved text; omitted = the stored one
	Send     bool    `json:"send"`     // also send the result to the channel
}

// previewSends limits preview sends per channel (per replica).
var previewSends = struct {
	sync.Mutex
	last map[string]time.Time
}{last: map[string]time.Time{}}

// previewTemplate renders a template with sample data for an event kind:
// the stored one or the request's (unsaved). It never sends unless
// "send" is true, which needs the channel saved and is limited to one
// per channel every 10 seconds; the message goes out as a test event.
func (s *Server) previewTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !chanNameRe.MatchString(name) {
		httpErr(w, 404, errors.New("no such channel"))
		return
	}
	var req previewReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 3*tmplMaxBytes)).Decode(&req); err != nil {
		httpErr(w, 400, errors.New("body: JSON with kind, event, template, send"))
		return
	}
	c, err := s.store.GetChannel(name)
	if errors.Is(err, store.ErrNotFound) {
		if req.Send {
			httpErr(w, 404, errors.New("save the channel before sending to it"))
			return
		}
		c = &store.Channel{Name: name, Kind: req.Kind}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	} else if req.Kind != "" && req.Kind != c.Kind && !req.Send {
		// Only the format changes (the form of a channel being made).
		c = &store.Channel{Name: name, Kind: req.Kind, Templates: c.Templates}
	}
	if !slices.Contains(channelKinds, c.Kind) {
		httpErr(w, 422, fmt.Errorf("kind: one of %s", strings.Join(channelKinds, ", ")))
		return
	}
	key := req.Event
	if key == "" {
		key = "default"
	}
	if !slices.Contains(tmplKeys(), key) {
		httpErr(w, 422, fmt.Errorf("event %q: default or one of the events", truncRunes(key, 40)))
		return
	}
	src := templateFor(c, key)
	if req.Template != nil {
		src = *req.Template
	}
	if len(src) > tmplMaxBytes {
		httpErr(w, 422, fmt.Errorf("template: longer than %d bytes", tmplMaxBytes))
		return
	}
	e := tmplSample(key)
	if b := s.ackBase(); b != "" {
		e.link = s.eventLink(e)
		if e.AckURL != "" {
			e.AckURL = b + "/ack/0123456789abcdef"
		}
	}
	out := map[string]any{"event": e.Event, "kind": c.Kind, "templated": false}
	if strings.TrimSpace(src) != "" {
		if txt, err := renderNotifyTemplate(src, c.Kind, e); err != nil {
			out["error"] = err.Error()
		} else {
			e.custom, out["templated"] = txt, true
		}
	}
	text := e.text()
	title, detail, _ := strings.Cut(text, "\n")
	out["text"], out["title"], out["body"] = text, title, detail
	if req.Send {
		previewSends.Lock()
		last := previewSends.last[name]
		ok := time.Since(last) >= tmplSendPeriod
		if ok {
			previewSends.last[name] = time.Now()
		}
		previewSends.Unlock()
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int((tmplSendPeriod-time.Since(last)).Seconds())+1))
			httpErr(w, 429, errors.New("one preview send per channel every 10 seconds"))
			return
		}
		// Sent as a test (PagerDuty resolves it, Opsgenie closes it), with
		// the rendered text and the channel's own destination.
		send := e
		send.Event = "test"
		if send.custom == "" {
			send.custom = text
		}
		if err := deliver(c, send); err != nil {
			httpErr(w, 502, fmt.Errorf("delivery failed: %w", err))
			return
		}
		out["sent"] = true
	}
	writeJSON(w, out)
}

// channelKinds are the kinds putChannel accepts.
var channelKinds = []string{"slack", "discord", "telegram", "webhook", "email", "ntfy", "teams", "pagerduty", "mattermost", "googlechat", "gotify", "pushover", "matrix", "opsgenie"}
