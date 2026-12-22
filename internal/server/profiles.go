package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Continuous profiling: Pyroscope (deploy/jobs/profiles.nomad.hcl) keeps
// the profiles the apps' SDKs and agents push to it; while it runs,
// deployApp gives every service PYROSCOPE_SERVER_ADDRESS and its
// application name (render.ProfilingEnv: <app id>--<service>, the
// service_name label). The UI reads flame graphs through the control
// plane: the routes are under an app, so need() checks the caller's
// project, and the label selector is built here from the app's ID and one
// of its services; nothing of the query text comes from the request.
// Pyroscope itself is reached only over the cluster's private network
// (a Nomad service, never in the Consul catalog the edge routes from).
// An app can push profiles under another app's name (it cannot read any),
// as with traces.

// ProfilesJob is Pyroscope's job; ProfilesService its Nomad service.
const (
	ProfilesJob     = "flotila-profiles"
	ProfilesService = "flotila-profiles"
)

// ProfilesAddr (host:port, FLOTILA_PROFILES) is a Pyroscope the control
// plane queries instead of the one found as the Nomad service.
var ProfilesAddr string

// Limits of the calls to Pyroscope (variables for the tests).
var (
	profileTimeout        = 30 * time.Second
	profileMaxBytes int64 = 32 << 20 // a merged flame graph of 16384 nodes is a few MB
)

const profileMaxSpan = 31 * 24 * time.Hour

// profileClient: the context's deadline (profileTimeout) bounds each call;
// Pyroscope never redirects a query, so a redirect is not followed.
var profileClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// profileStore is the address (host:port) the control plane queries.
func (s *Server) profileStore() (string, error) {
	if ProfilesAddr != "" {
		return ProfilesAddr, nil
	}
	regs, _, err := s.nomad.Services().Get(ProfilesService, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		return "", err
	}
	if len(regs) == 0 {
		return "", errors.New("continuous profiling is not running (job flotila-profiles; install it on the Components page)")
	}
	return net.JoinHostPort(regs[0].Address, strconv.Itoa(regs[0].Port)), nil
}

// profilingAddr is the address deploys give the apps (http://host:port):
// Pyroscope's job exists, is not stopped and its service is registered;
// "" otherwise. The job listens on a static port, so the address holds
// while the allocation stays on its node (a sticky disk keeps it there).
func (s *Server) profilingAddr() string {
	q := &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true}
	job, _, err := s.nomad.Jobs().Info(ProfilesJob, q)
	if err != nil || job == nil || (job.Stop != nil && *job.Stop) {
		return ""
	}
	regs, _, err := s.nomad.Services().Get(ProfilesService, q)
	if err != nil || len(regs) == 0 || net.ParseIP(regs[0].Address) == nil || regs[0].Port <= 0 {
		return ""
	}
	return "http://" + net.JoinHostPort(regs[0].Address, strconv.Itoa(regs[0].Port))
}

var (
	// profileNameRe: the service_name values flotila selects (an app ID and
	// a service, lowercase words joined by one or two dashes).
	profileNameRe = regexp.MustCompile(`^[a-z0-9]+(--?[a-z0-9]+)*$`)
	// profileTypeRe: Pyroscope's profile type IDs,
	// name:sample_type:sample_unit:period_type:period_unit.
	profileTypeRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}(:[A-Za-z0-9_.-]{0,64}){4}$`)
)

// profileSelector is the label selector of one service of an app.
func profileSelector(a *app.App, service string) (string, error) {
	name := render.ProfileName(a.ID, service)
	if !profileNameRe.MatchString(name) || len(name) > 200 {
		return "", fmt.Errorf("%q is not a profile name flotila selects", name)
	}
	return `{service_name="` + name + `"}`, nil
}

// profileTarget reads the app and the service a profile request names
// (service: the only one, else required).
func (s *Server) profileTarget(w http.ResponseWriter, r *http.Request) (*app.App, string, bool) {
	a, err := s.store.Get(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return nil, "", false
	}
	service := r.URL.Query().Get("service")
	if service == "" && len(a.Services) == 1 {
		service = a.Services[0].Name
	}
	if service == "" {
		httpErr(w, 422, errors.New("service: name one of the app's services"))
		return nil, "", false
	}
	if !slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.Name == service }) {
		httpErr(w, 404, fmt.Errorf("no service %q in this app", service))
		return nil, "", false
	}
	return a, service, true
}

var profileRanges = map[string]time.Duration{
	"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour,
}

// profileWindow reads a time window: <prefix>from and <prefix>to (RFC
// 3339), or range (15m to 7d) ending now.
func profileWindow(q url.Values, prefix string, now time.Time) (time.Time, time.Time, error) {
	f, t := q.Get(prefix+"from"), q.Get(prefix+"to")
	if f == "" && t == "" {
		rg := cmp.Or(q.Get("range"), "1h")
		d, ok := profileRanges[rg]
		if !ok {
			return time.Time{}, time.Time{}, errors.New("range: 15m, 1h, 6h, 24h or 7d")
		}
		return now.Add(-d), now, nil
	}
	from, err := time.Parse(time.RFC3339Nano, f)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("%sfrom: an RFC 3339 time", prefix)
	}
	to := now
	if t != "" {
		if to, err = time.Parse(time.RFC3339Nano, t); err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%sto: an RFC 3339 time", prefix)
		}
	}
	switch {
	case !from.Before(to):
		return time.Time{}, time.Time{}, fmt.Errorf("%sfrom must be before %sto", prefix, prefix)
	case to.Sub(from) > profileMaxSpan:
		return time.Time{}, time.Time{}, fmt.Errorf("%sfrom–%sto: at most 31 days", prefix, prefix)
	case to.After(now.Add(time.Hour)):
		return time.Time{}, time.Time{}, fmt.Errorf("%sto: not in the future", prefix)
	}
	return from, to, nil
}

func profileMaxNodes(q url.Values) (int, error) {
	v := q.Get("max_nodes")
	if v == "" {
		return 8192, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 100 || n > 16384 {
		return 0, errors.New("max_nodes: 100 to 16384")
	}
	return n, nil
}

// pyroscope calls one method of Pyroscope's querier (the Connect protocol
// with JSON) and decodes the answer, at most profileMaxBytes.
func (s *Server) pyroscope(ctx context.Context, method string, in, out any) error {
	addr, err := s.profileStore()
	if err != nil {
		return errUnavailable{err}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, profileTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/querier.v1.QuerierService/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := profileClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("Pyroscope did not answer within %s: try a shorter range", profileTimeout)
		}
		return fmt.Errorf("Pyroscope: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Pyroscope: %s %s", resp.Status, readSome(resp))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, profileMaxBytes+1))
	if err != nil {
		return fmt.Errorf("Pyroscope: %w", err)
	}
	if int64(len(b)) > profileMaxBytes {
		return fmt.Errorf("the answer is larger than %d MB: try a shorter range or fewer nodes (max_nodes)", profileMaxBytes>>20)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("Pyroscope: unexpected answer: %w", err)
	}
	return nil
}

// i64 is an int64 Connect's JSON sends as a string (or a number).
type i64 int64

func (n *i64) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(b, `"`)
	if len(b) == 0 || string(b) == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.ParseInt(string(b), 10, 64)
	*n = i64(v)
	return err
}

// pyroFlamegraph is Pyroscope's flame graph (querier.v1.FlameGraph and
// FlameGraphDiff): names, and per level the nodes as runs of values, 4 per
// node ([x offset from the previous node's end, total, self, name index])
// or 7 in a diff ([left offset, left total, left self, right offset,
// right total, right self, name index]).
type pyroFlamegraph struct {
	Names  []string `json:"names"`
	Levels []struct {
		Values []i64 `json:"values"`
	} `json:"levels"`
	Total      i64 `json:"total"`
	MaxSelf    i64 `json:"maxSelf"`
	LeftTicks  i64 `json:"leftTicks"`
	RightTicks i64 `json:"rightTicks"`
}

// flameGraph is what the API answers: the same layout with plain numbers.
type flameGraph struct {
	Names      []string  `json:"names"`
	Levels     [][]int64 `json:"levels"`
	Total      int64     `json:"total"`
	MaxSelf    int64     `json:"max_self"`
	LeftTicks  int64     `json:"left_ticks,omitempty"`
	RightTicks int64     `json:"right_ticks,omitempty"`
}

// convert checks the layout (every name index in range, whole nodes) and
// copies it.
func (p pyroFlamegraph) convert(per int) (flameGraph, error) {
	g := flameGraph{Names: p.Names, Levels: make([][]int64, 0, len(p.Levels)), Total: int64(p.Total), MaxSelf: int64(p.MaxSelf),
		LeftTicks: int64(p.LeftTicks), RightTicks: int64(p.RightTicks)}
	if g.Names == nil {
		g.Names = []string{}
	}
	for _, l := range p.Levels {
		if len(l.Values)%per != 0 {
			return flameGraph{}, errors.New("Pyroscope: a flame graph level with a partial node")
		}
		vs := make([]int64, len(l.Values))
		for i, v := range l.Values {
			vs[i] = int64(v)
			if i%per == per-1 && (v < 0 || int(v) >= len(g.Names)) {
				return flameGraph{}, errors.New("Pyroscope: a flame graph node without a name")
			}
		}
		g.Levels = append(g.Levels, vs)
	}
	return g, nil
}

// profileType is one profile type of a service.
type profileType struct {
	ID string `json:"id"`
	// Name: the profile (process_cpu, memory, goroutines, ...).
	Name       string `json:"name"`
	SampleType string `json:"sample_type"`
	// Unit: the sample's unit (nanoseconds, bytes, count).
	Unit       string `json:"unit"`
	PeriodType string `json:"period_type,omitempty"`
}

func parseProfileType(id string) (profileType, bool) {
	if !profileTypeRe.MatchString(id) {
		return profileType{}, false
	}
	p := strings.Split(id, ":")
	return profileType{ID: id, Name: p[0], SampleType: p[1], Unit: p[2], PeriodType: p[3]}, true
}

// profileTypeOrder: CPU first, then memory, then the rest by name.
func profileTypeOrder(a, b profileType) int {
	rank := func(t profileType) int {
		switch {
		case strings.Contains(t.Name, "cpu"):
			return 0
		case strings.Contains(t.Name, "memory"):
			return 1
		}
		return 2
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.ID, b.ID))
}

// profileTypes: GET /api/apps/{name}/profiles/types?service=&range=, the
// profile types the service sent in the window.
func (s *Server) profileTypes(w http.ResponseWriter, r *http.Request) {
	a, service, ok := s.profileTarget(w, r)
	if !ok {
		return
	}
	from, to, err := profileWindow(r.URL.Query(), "", time.Now())
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	sel, err := profileSelector(a, service)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	var out struct {
		LabelsSet []struct {
			Labels []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"labels"`
		} `json:"labelsSet"`
	}
	in := map[string]any{"matchers": []string{sel}, "labelNames": []string{"__profile_type__"},
		"start": from.UnixMilli(), "end": to.UnixMilli()}
	if err := s.pyroscope(r.Context(), "Series", in, &out); err != nil {
		traceErr(w, err)
		return
	}
	types := []profileType{}
	for _, set := range out.LabelsSet {
		for _, l := range set.Labels {
			if l.Name != "__profile_type__" {
				continue
			}
			if t, ok := parseProfileType(l.Value); ok && !slices.ContainsFunc(types, func(x profileType) bool { return x.ID == t.ID }) {
				types = append(types, t)
			}
		}
	}
	slices.SortFunc(types, profileTypeOrder)
	writeJSON(w, map[string]any{"service": service, "name": render.ProfileName(a.ID, service), "types": types,
		"from": from.UTC().Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339)})
}

// mergeRequest is a SelectMergeStacktraces request (times in ms).
func mergeRequest(sel string, pt profileType, from, to time.Time, maxNodes int) map[string]any {
	return map[string]any{"profileTypeID": pt.ID, "labelSelector": sel, "start": from.UnixMilli(), "end": to.UnixMilli(), "maxNodes": maxNodes}
}

// profileTypeParam reads and checks ?type=.
func profileTypeParam(q url.Values) (profileType, error) {
	t, ok := parseProfileType(q.Get("type"))
	if !ok {
		return profileType{}, errors.New("type: a profile type ID like process_cpu:cpu:nanoseconds:cpu:nanoseconds (see …/profiles/types)")
	}
	return t, nil
}

// getProfile: GET /api/apps/{name}/profiles?service=&type=&from=&to= (or
// range=)&max_nodes=, the service's merged flame graph in the window.
func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	a, service, ok := s.profileTarget(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	pt, err := profileTypeParam(q)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	from, to, err := profileWindow(q, "", time.Now())
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	maxNodes, err := profileMaxNodes(q)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	sel, err := profileSelector(a, service)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	var out struct {
		Flamegraph pyroFlamegraph `json:"flamegraph"`
	}
	if err := s.pyroscope(r.Context(), "SelectMergeStacktraces", mergeRequest(sel, pt, from, to, maxNodes), &out); err != nil {
		traceErr(w, err)
		return
	}
	g, err := out.Flamegraph.convert(4)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"service": service, "type": pt, "from": from.UTC().Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339),
		"max_nodes": maxNodes, "flamegraph": g})
}

// diffProfile: GET /api/apps/{name}/profiles/diff?service=&type=
// &left_from=&left_to=&right_from=&right_to=&max_nodes=, two windows of
// the same service merged into one flame graph with both sides' values
// (the baseline left, the comparison right).
func (s *Server) diffProfile(w http.ResponseWriter, r *http.Request) {
	a, service, ok := s.profileTarget(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	pt, err := profileTypeParam(q)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	now := time.Now()
	if q.Get("left_from") == "" || q.Get("right_from") == "" {
		httpErr(w, 422, errors.New("left_from and right_from: the two windows to compare"))
		return
	}
	lf, lt, err := profileWindow(q, "left_", now)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	rf, rt, err := profileWindow(q, "right_", now)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	maxNodes, err := profileMaxNodes(q)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	sel, err := profileSelector(a, service)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	var out struct {
		Flamegraph pyroFlamegraph `json:"flamegraph"`
	}
	in := map[string]any{"left": mergeRequest(sel, pt, lf, lt, maxNodes), "right": mergeRequest(sel, pt, rf, rt, maxNodes)}
	if err := s.pyroscope(r.Context(), "Diff", in, &out); err != nil {
		traceErr(w, err)
		return
	}
	g, err := out.Flamegraph.convert(7)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	f := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	writeJSON(w, map[string]any{"service": service, "type": pt, "max_nodes": maxNodes,
		"left": map[string]string{"from": f(lf), "to": f(lt)}, "right": map[string]string{"from": f(rf), "to": f(rt)}, "flamegraph": g})
}

// profilesStatus: GET /api/profiles/status, whether Pyroscope runs and
// deploys give the apps the profiling env (for the UI's empty state).
func (s *Server) profilesStatus(w http.ResponseWriter, _ *http.Request) {
	_, err := s.profileStore()
	st := map[string]any{"available": err == nil, "env": s.profilingAddr() != ""}
	if err != nil {
		st["reason"] = err.Error()
	}
	writeJSON(w, st)
}
