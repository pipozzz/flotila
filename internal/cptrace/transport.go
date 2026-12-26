package cptrace

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Transport records a client span for each request made while a trace is
// current (Tracer.Current), named by Name; without one it only passes the
// request on.
type Transport struct {
	Base   http.RoundTripper
	Tracer *Tracer
	// Name gives the span's name and attributes for a request.
	Name func(*http.Request) (string, []Attr)
}

// Attr is a span attribute for a Transport's Name.
type Attr struct {
	Key   string
	Value any
}

func (rt *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr := rt.Tracer.Current(req.Context())
	if tr == nil {
		return rt.Base.RoundTrip(req)
	}
	name, attrs := rt.Name(req)
	c := tr.Child(name, KindClient)
	for _, a := range attrs {
		c.Set(a.Key, a.Value)
	}
	resp, err := rt.Base.RoundTrip(req)
	switch {
	case err != nil:
		c.End(true, "request failed") // never the error's text: it quotes the URL
	default:
		c.Set("http.response.status_code", resp.StatusCode)
		c.End(resp.StatusCode >= 500, statusMsg(resp.StatusCode))
	}
	return resp, err
}

func statusMsg(code int) string {
	if code >= 500 {
		return "HTTP " + strconv.Itoa(code)
	}
	return ""
}

// Outbound wraps an outbound transport: spans named by method and host
// only (no path, no query).
func (t *Tracer) Outbound(base http.RoundTripper) http.RoundTripper {
	return &Transport{Base: base, Tracer: t, Name: func(r *http.Request) (string, []Attr) {
		host := r.URL.Hostname()
		return r.Method + " " + host, []Attr{{"http.request.method", r.Method}, {"server.address", host}}
	}}
}

var wordRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// nomadWords are the fixed segments of Nomad API paths after the
// resource: kept in a route; anything else (IDs, names) becomes {id}.
var nomadWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`allocations allocation evaluations evaluation deployments deployment versions version
		summary scale plan dispatch periodic force evaluate revert stable deregister drain eligibility purge
		stats fs logs ls cat stat readat stream exec restart stop signal job jobs latest-deployment promote fail
		pause allocation-health services service meta raft configuration peer scheduler autopilot health
		snapshot leader peers members self metrics csi plugins plugin volumes volume dynamic host info submission
		action actions namespace namespaces nodes node event events search fuzzy client gc keyring operator acl
		token tokens policy policies role roles auth-method auth-methods binding-rules login status regions
		agent servers unblock variables vars var quota quotas sentinel license config schedulers pools node-pools
		node-pool upgrade-check identity bootstrap rotate checks claims monitor pprof profile heap goroutine
		trace cmdline host-volume host-volumes create register delete list`) {
		nomadWords[w] = true
	}
}

// NomadRoute is a Nomad API path as a template: the resource and the
// fixed words kept, IDs and names as {id}; a variable's path keeps its
// first two segments under flotila/ and nomad/ (flotila/apps,
// nomad/jobs), the rest is {path}.
func NomadRoute(p string) string {
	seg := strings.Split(strings.Trim(p, "/"), "/")
	if len(seg) < 2 || seg[0] != "v1" || !wordRe.MatchString(seg[1]) {
		return "/{other}"
	}
	var b strings.Builder
	b.WriteString("/v1/")
	b.WriteString(seg[1])
	rest := seg[2:]
	if seg[1] == "var" {
		keep := 0
		if len(rest) > 0 && (rest[0] == "flotila" || rest[0] == "nomad") {
			keep = 2
		}
		for i, s := range rest {
			if i >= keep || !wordRe.MatchString(s) {
				b.WriteString("/{path}")
				break
			}
			b.WriteString("/" + s)
		}
		return b.String()
	}
	for _, s := range rest {
		if nomadWords[s] {
			b.WriteString("/" + s)
		} else {
			b.WriteString("/{id}")
		}
	}
	return b.String()
}
