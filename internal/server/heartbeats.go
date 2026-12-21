package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Heartbeat checks (type heartbeat): instead of flotila making a request,
// a job pings /ping/<token> when it ran (cron jobs, backups outside
// flotila, CI). /ping/<token>/start marks the start of a run (the success
// ping then records its duration), /ping/<token>/fail a failed run. The
// lease holder of the uptime loop records a failure when no ping came
// within the interval plus the grace time, and one more every interval
// while none comes; check_down and status pages treat them like any check.

const (
	pingPathPrefix     = "/ping/"
	heartbeatGraceMax  = 7 * 86400
	heartbeatEveryMax  = 35 * 86400 // monthly jobs
	heartbeatGraceDflt = 300
	pingBodyMax        = 200
)

func validHeartbeat(c *store.Check) error {
	c.Target = strings.TrimSpace(c.Target)
	if c.Target != "" || c.Expect != "" || c.Keyword != "" || len(c.JSON) > 0 || c.DNS != nil {
		return errors.New("a heartbeat check has no target, expect_status or keyword: it is pinged")
	}
	if c.Interval == 0 {
		c.Interval = 86400
	}
	if c.Grace == 0 {
		c.Grace = min(heartbeatGraceDflt, c.Interval)
	}
	c.Timeout = 0
	if c.Interval < checkIntervalMin || c.Interval > heartbeatEveryMax {
		return fmt.Errorf("interval_seconds: %d to %d for a heartbeat (the expected time between pings)", checkIntervalMin, heartbeatEveryMax)
	}
	if c.Grace < 1 || c.Grace > heartbeatGraceMax {
		return fmt.Errorf("grace_seconds: 1 to %d", heartbeatGraceMax)
	}
	return nil
}

func newPingToken() string {
	b := make([]byte, 18)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// checkOut is the API view of a check: the token never leaves the server
// except as the ping path, for those who may change the check.
func checkOut(r *http.Request, c *store.Check, ls map[string]*store.CheckState, now time.Time, detail bool) any {
	cp := *c
	cp.Token = ""
	cp.Steps = redactSteps(c.Steps)
	v := newCheckView(&cp, ls, now, detail)
	if c.Type != "heartbeat" {
		return v
	}
	st := ls[locControlPlane]
	if st == nil {
		st = &store.CheckState{}
	}
	out := struct {
		*checkView
		PingPath string    `json:"ping_path,omitempty"`
		Started  time.Time `json:"started,omitzero"`
		Due      time.Time `json:"due"` // the next ping is expected by then
	}{checkView: v, Started: st.Started, Due: heartbeatDeadline(c, st)}
	if c.Token != "" && who(r).roleIn(c.Project).Allows(auth.Deployer) {
		out.PingPath = pingPathPrefix + c.Token
	}
	return out
}

// heartbeatDeadline is when a missing ping becomes a failure: the
// interval plus the grace after the last ping (or the creation), or one
// interval after the last missed one.
func heartbeatDeadline(c *store.Check, st *store.CheckState) time.Time {
	if l := st.Last; l != nil && l.Ping == "missed" {
		return l.Time.Add(time.Duration(c.Interval) * time.Second)
	}
	base := c.Created
	if st.Last != nil && st.Last.Time.After(base) {
		base = st.Last.Time
	}
	return base.Add(time.Duration(c.Interval+c.Grace) * time.Second)
}

// heartbeatDue records a missed ping when the deadline has passed.
func (s *Server) heartbeatDue(c *store.Check, now time.Time) {
	err := s.store.UpdateCheckState(c.ID, func(st *store.CheckState) error {
		due := heartbeatDeadline(c, st)
		if now.Before(due) {
			return errNoChange
		}
		msg := "no ping since " + c.Created.Format(time.RFC3339)
		if st.Last != nil {
			msg = "no ping since " + lastPing(st).Format(time.RFC3339)
		}
		if !st.Started.IsZero() && (st.Last == nil || st.Started.After(st.Last.Time)) {
			msg = "started at " + st.Started.Format(time.RFC3339) + " but did not finish"
		}
		st.Add(store.CheckResult{Time: now, Error: msg, Ping: "missed"})
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		slog.Warn("heartbeat: record a missed ping", "check", c.ID, "err", err)
	}
}

var errNoChange = errors.New("no change")

// lastPing is the time of the newest result that came from a ping.
func lastPing(st *store.CheckState) time.Time {
	for i := len(st.Recent) - 1; i >= 0; i-- {
		if st.Recent[i].Ping != "missed" {
			return st.Recent[i].Time
		}
	}
	if st.Last != nil && st.Last.Ping != "missed" {
		return st.Last.Time
	}
	return time.Time{}
}

// ping: GET|POST|HEAD /ping/{token}[/start|/fail], no sign-in (the token
// is the secret). A fail ping's body (its first 200 bytes) is the error.
func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	if err := s.writable(); err != nil {
		w.Header().Set("Retry-After", "30")
		httpErr(w, http.StatusServiceUnavailable, err)
		return
	}
	token, kind := r.PathValue("token"), r.PathValue("kind")
	if kind != "" && kind != "start" && kind != "fail" {
		httpErr(w, 404, errors.New("ping: /ping/<token>, /start or /fail"))
		return
	}
	c, err := s.checkByToken(token)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if c == nil {
		httpErr(w, 404, errors.New("no check with this ping URL"))
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, pingBodyMax))
	now := time.Now().UTC()
	err = s.store.UpdateCheckState(c.ID, func(st *store.CheckState) error {
		switch kind {
		case "start":
			st.Started = now
		case "fail":
			msg := "the job reported a failure"
			if b := strings.TrimSpace(string(body)); b != "" {
				msg += ": " + strings.ToValidUTF8(b, "?")
			}
			st.Add(store.CheckResult{Time: now, Error: msg, Ping: "fail"})
		default:
			res := store.CheckResult{Time: now, OK: true, Ping: "success"}
			if !st.Started.IsZero() && (st.Last == nil || st.Started.After(st.Last.Time)) {
				res.MS = int(now.Sub(st.Started).Milliseconds())
			}
			st.Add(res)
		}
		return nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	io.WriteString(w, "OK\n")
}

// checkByToken finds the heartbeat check whose token this is.
func (s *Server) checkByToken(token string) (*store.Check, error) {
	if len(token) < 16 {
		return nil, nil
	}
	cs, err := s.store.ListChecks()
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		if c.Type == "heartbeat" && c.Token != "" && subtle.ConstantTimeCompare([]byte(c.Token), []byte(token)) == 1 {
			return c, nil
		}
	}
	return nil, nil
}
