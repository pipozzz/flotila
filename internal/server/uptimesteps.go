package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/store"
)

// Multi-step HTTP checks (type http-steps): up to 10 requests made in
// order by one client with a cookie jar. A step's captures take a value
// of its response (a JSON path of the body or a header) into a variable
// that later steps use as {{name}} in their URL, header values and body;
// nothing else is a template. Each step is judged like an http check
// (status, keyword, JSON assertions; doHTTP in uptime.go) and the result
// names the first step that failed. timeout_seconds covers all the steps.
// The edge probe (curl) cannot run them: control plane only.
//
// Secrets: header values marked secret (Authorization, Cookie and the
// like always are) and bodies marked body_secret are write-only, like a
// notification channel's token: never returned, kept when a PUT leaves
// them empty (by step position and header name).

const (
	stepsMax        = 10
	stepHeadersMax  = 20
	stepCapturesMax = 10
	stepNameMax     = 60
	stepURLMax      = 500
	stepHeaderMax   = 4096
	stepBodyMax     = 8 << 10
	stepsTimeoutMax = 60
)

var (
	stepMethods      = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	stepVarRe        = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
	stepVarNameRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,31}$`)
	stepHeaderRe     = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,100}$")
	secretHeaderName = []string{"authorization", "proxy-authorization", "cookie", "x-api-key", "x-auth-token"}
)

// sensitiveHeader: a header whose value is always kept write-only.
func sensitiveHeader(name string) bool {
	return slices.Contains(secretHeaderName, strings.ToLower(strings.TrimSpace(name)))
}

// keepStepSecrets fills the secret header values and bodies a PUT left
// empty from the stored check (the same step position, the header by
// name).
func keepStepSecrets(c, old *store.Check) {
	if old == nil || old.Type != "http-steps" || c.Type != "http-steps" {
		return
	}
	for i := range c.Steps {
		if i >= len(old.Steps) {
			break
		}
		st, os := &c.Steps[i], &old.Steps[i]
		if st.BodySecret && st.Body == "" && os.BodySecret {
			st.Body = os.Body
		}
		for j := range st.Headers {
			h := &st.Headers[j]
			if h.Value != "" || !(h.Secret || sensitiveHeader(h.Name)) {
				continue
			}
			for _, oh := range os.Headers {
				if strings.EqualFold(strings.TrimSpace(oh.Name), strings.TrimSpace(h.Name)) && (oh.Secret || sensitiveHeader(oh.Name)) {
					h.Value = oh.Value
					break
				}
			}
		}
	}
}

// redactSteps is a copy of the steps without the secret values.
func redactSteps(steps []store.CheckStep) []store.CheckStep {
	if steps == nil {
		return nil
	}
	out := make([]store.CheckStep, len(steps))
	for i, st := range steps {
		if st.BodySecret {
			st.Body = ""
		}
		hs := make([]store.CheckHeader, len(st.Headers))
		for j, h := range st.Headers {
			if h.Secret || sensitiveHeader(h.Name) {
				h.Value, h.Secret = "", true
			}
			hs[j] = h
		}
		if st.Headers == nil {
			hs = nil
		}
		st.Headers = hs
		out[i] = st
	}
	return out
}

// stepRefs checks that every {{name}} in s is a variable of an earlier
// step.
func stepRefs(s string, known map[string]bool) error {
	for _, m := range stepVarRe.FindAllStringSubmatch(s, -1) {
		if !known[m[1]] {
			return fmt.Errorf("{{%s}} is not captured by an earlier step", m[1])
		}
	}
	return nil
}

// validSteps checks and normalises an http-steps check's steps; the
// check's target becomes the first step's URL.
func validSteps(c *store.Check) error {
	if c.Expect != "" || c.Keyword != "" || len(c.JSON) > 0 {
		return errors.New("http-steps: expect_status, keyword and json go on each step")
	}
	if len(c.Steps) == 0 || len(c.Steps) > stepsMax {
		return fmt.Errorf("steps: 1 to %d", stepsMax)
	}
	known := map[string]bool{}
	for i := range c.Steps {
		st := &c.Steps[i]
		bad := func(field, format string, a ...any) error {
			return fmt.Errorf("step %d %s: %s", i+1, field, fmt.Sprintf(format, a...))
		}
		st.Name = strings.TrimSpace(st.Name)
		if len(st.Name) > stepNameMax || strings.ContainsAny(st.Name, "\r\n") {
			return bad("name", "at most %d characters on one line", stepNameMax)
		}
		st.Method = strings.ToUpper(strings.TrimSpace(st.Method))
		if st.Method == "" {
			st.Method = "GET"
		}
		if !slices.Contains(stepMethods, st.Method) {
			return bad("method", "one of %s", strings.Join(stepMethods, ", "))
		}
		st.URL = strings.TrimSpace(st.URL)
		u, err := url.Parse(stepVarRe.ReplaceAllString(st.URL, "x"))
		if len(st.URL) > stepURLMax || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return bad("url", "an http:// or https:// URL of at most %d characters", stepURLMax)
		}
		if err := stepRefs(st.URL, known); err != nil {
			return bad("url", "%v", err)
		}
		if len(st.Headers) > stepHeadersMax {
			return bad("headers", "at most %d", stepHeadersMax)
		}
		for j := range st.Headers {
			h := &st.Headers[j]
			h.Name = strings.TrimSpace(h.Name)
			if !stepHeaderRe.MatchString(h.Name) {
				return bad(fmt.Sprintf("header %d", j+1), "a header name")
			}
			if sensitiveHeader(h.Name) {
				h.Secret = true
			}
			if h.Value == "" || len(h.Value) > stepHeaderMax || strings.ContainsAny(h.Value, "\r\n\x00") {
				return bad("header "+h.Name, "a value of 1 to %d characters on one line", stepHeaderMax)
			}
			if err := stepRefs(h.Value, known); err != nil {
				return bad("header "+h.Name, "%v", err)
			}
		}
		if len(st.Body) > stepBodyMax {
			return bad("body", "at most %d bytes", stepBodyMax)
		}
		if st.Body == "" {
			st.BodySecret = false
		}
		if err := stepRefs(st.Body, known); err != nil {
			return bad("body", "%v", err)
		}
		if st.Expect == "" {
			st.Expect = defaultExpect
		}
		if _, err := parseExpect(st.Expect); err != nil {
			return bad("expect_status", "%v", strings.TrimPrefix(err.Error(), "expect_status "))
		}
		if len(st.Keyword) > checkKeywordMax {
			return bad("keyword", "at most %d characters", checkKeywordMax)
		}
		if err := validJSONAssertions(st.JSON); err != nil {
			return fmt.Errorf("step %d %v", i+1, err)
		}
		if len(st.Captures) > stepCapturesMax {
			return bad("captures", "at most %d", stepCapturesMax)
		}
		for j := range st.Captures {
			cp := &st.Captures[j]
			cp.Name, cp.Path = strings.TrimSpace(cp.Name), strings.TrimSpace(cp.Path)
			if !stepVarNameRe.MatchString(cp.Name) {
				return bad(fmt.Sprintf("capture %d", j+1), "name: a letter or _, then letters, digits or _ (at most 32)")
			}
			if known[cp.Name] || slices.ContainsFunc(st.Captures[:j], func(o store.CheckCapture) bool { return o.Name == cp.Name }) {
				return bad("capture "+cp.Name, "captured twice")
			}
			switch cp.From {
			case "json":
				if len(cp.Path) > jsonPathMax || !jsonPathRe.MatchString(cp.Path) {
					return bad("capture "+cp.Name, "path: keys and array indices separated by dots, e.g. data.token")
				}
			case "header":
				if !stepHeaderRe.MatchString(cp.Path) {
					return bad("capture "+cp.Name, "path: the response header's name")
				}
			default:
				return bad("capture "+cp.Name, "from: json or header")
			}
		}
		for _, cp := range st.Captures { // usable from the next step on
			known[cp.Name] = true
		}
	}
	c.Target = c.Steps[0].URL
	return nil
}

// stepLabel names a step in a result: its name, else the method and the
// URL's path (as written, without the query).
func stepLabel(i int, st store.CheckStep) string {
	what := st.Name
	if what == "" {
		p := st.URL
		if _, rest, ok := strings.Cut(p, "://"); ok {
			p = rest
		}
		if k := strings.IndexByte(p, '/'); k >= 0 {
			p = p[k:]
		} else {
			p = "/"
		}
		if k := strings.IndexAny(p, "?#"); k >= 0 {
			p = p[:k]
		}
		what = st.Method + " " + truncate(cmp.Or(p, "/"), 60)
	}
	return fmt.Sprintf("step %d (%s)", i+1, what)
}

// expandVars puts the captured values in place of {{name}}.
func expandVars(s string, vars map[string]string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return stepVarRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := vars[stepVarRe.FindStringSubmatch(m)[1]]; ok {
			return v
		}
		return m
	})
}

// stepErr is a request's error without the URL (it may carry a captured
// value).
func stepErr(err error) string {
	var ce *certError
	if errors.As(err, &ce) {
		return ce.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

// captureValue takes a capture's value from a response: a JSON string as
// it is, other JSON values encoded.
func captureValue(cp store.CheckCapture, h http.Header, body []byte) (string, error) {
	if cp.From == "header" {
		v := h.Get(cp.Path)
		if v == "" {
			return "", fmt.Errorf("capture %s: no header %s", cp.Name, cp.Path)
		}
		return v, nil
	}
	var doc any
	if json.Unmarshal(body, &doc) != nil {
		return "", fmt.Errorf("capture %s: response is not JSON", cp.Name)
	}
	v, ok := jsonPath(doc, cp.Path)
	if !ok || v == nil {
		return "", fmt.Errorf("capture %s: json %s missing", cp.Name, cp.Path)
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, _ := json.Marshal(v)
	return string(b), nil
}

// runSteps makes the steps' requests in order with client (given a
// cookie jar here) and judges each; it fills res's OK, Code and Error.
func runSteps(ctx context.Context, c *store.Check, client *http.Client, res *store.CheckResult) {
	client.Jar, _ = cookiejar.New(nil)
	vars := map[string]string{}
	for i, st := range c.Steps {
		label := stepLabel(i, st)
		q := httpReq{method: st.Method, url: expandVars(st.URL, vars), body: expandVars(st.Body, vars),
			expect: st.Expect, keyword: st.Keyword, json: st.JSON}
		for _, h := range st.Headers {
			q.header = append(q.header, [2]string{h.Name, expandVars(h.Value, vars)})
		}
		for _, cp := range st.Captures {
			q.readBody = q.readBody || cp.From == "json"
		}
		code, hdr, body, why, err := doHTTP(ctx, client, q)
		res.Code = code
		if err != nil {
			res.Error = truncate(label+": "+stepErr(err), checkErrMax)
			return
		}
		if why != "" {
			res.Error = truncate(label+": "+why, checkErrMax)
			return
		}
		for _, cp := range st.Captures {
			v, err := captureValue(cp, hdr, body)
			if err != nil {
				res.Error = truncate(label+": "+err.Error(), checkErrMax)
				return
			}
			vars[cp.Name] = v
		}
	}
	res.OK = true
}
