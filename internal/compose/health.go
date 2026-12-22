package compose

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// healthcheck converts a compose service's healthcheck. A test that GETs
// the service's own port on localhost becomes an HTTP check (health_path);
// any other test runs in the container as a command check (CMD as it is,
// CMD-SHELL and the string form through /bin/sh -c). interval, timeout,
// retries and start_period become the check's interval, timeout, failures
// and grace, clamped to flotila's bounds.
func (c *conv) healthcheck(n string, sv *app.Service, hc map[string]any) {
	if hc["disable"] == true {
		return
	}
	raw := strList(hc["test"])
	if len(raw) == 0 || raw[0] == "NONE" {
		return
	}
	var cmd []string
	switch raw[0] {
	case "CMD":
		cmd = raw[1:]
	case "CMD-SHELL":
		cmd = []string{"/bin/sh", "-c", strings.Join(raw[1:], " ")}
	default:
		if _, isList := hc["test"].([]any); isList {
			cmd = raw
		} else {
			cmd = []string{"/bin/sh", "-c", raw[0]}
		}
	}
	if len(cmd) == 0 || cmd[0] == "" {
		return
	}
	h := &app.HealthCheck{}
	if m := healthURL.FindStringSubmatch(strings.Join(cmd, " ")); m != nil && sv.Port > 0 && (m[1] == "" || m[1] == strconv.Itoa(sv.Port)) {
		sv.Health = m[2]
		if sv.Health == "" {
			sv.Health = "/"
		}
	} else {
		h.Type, h.Command = app.CheckCommand, cmd
	}

	dur := func(key string, lo, hi time.Duration) string {
		s := str(hc[key])
		if s == "" {
			return ""
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			c.warn(n, "healthcheck %s %q: not a duration, flotila's default is used", key, s)
			return ""
		}
		if d < lo || d > hi {
			d = max(lo, min(d, hi))
			c.warn(n, "healthcheck %s %s: flotila allows %s-%s, %s is used", key, s, shortDur(lo), shortDur(hi), shortDur(d))
		}
		return shortDur(d)
	}
	h.Interval = dur("interval", app.CheckMinInterval, app.CheckMaxInterval)
	h.Timeout = dur("timeout", app.CheckMinTimeout, app.CheckMaxTimeout)
	if h.Wait() >= h.Every() {
		t := h.Every() / 2
		c.warn(n, "healthcheck timeout %s: flotila's must be shorter than the interval, %s is used", h.Wait(), t)
		h.Timeout = shortDur(t)
	}
	if r := str(hc["retries"]); r != "" {
		if v, err := strconv.Atoi(r); err == nil && v > 0 {
			if v > app.CheckMaxFailures {
				c.warn(n, "healthcheck retries %d: at most %d, %d is used", v, app.CheckMaxFailures, app.CheckMaxFailures)
				v = app.CheckMaxFailures
			}
			h.Failures = v
		}
	}
	if g := dur("start_period", 0, app.CheckMaxGrace); g != "" {
		if h.Failures == 0 {
			h.Failures = 3 // Docker's default retries
		}
		h.Grace = g
	}
	if h.Failures > 0 {
		c.warn(n, "healthcheck: an instance is restarted after %d failed checks in a row (Docker only marks it unhealthy)", h.Failures)
	}
	if h.Type == "" && h.Interval == "" && h.Timeout == "" && h.Failures == 0 {
		return // the short form: health_path alone
	}
	sv.Check = h
}

// shortDur writes 1m for 1m0s and 1h for 1h0m0s.
func shortDur(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// shutdown converts stop_grace_period (the shutdown's timeout, clamped to
// flotila's bounds) and stop_signal (one of app.ShutdownSignals).
func (c *conv) shutdown(n string, sv *app.Service, s map[string]any) {
	sd := &app.Shutdown{}
	if v := str(s["stop_grace_period"]); v != "" {
		if d, err := time.ParseDuration(v); err != nil {
			c.warn(n, "stop_grace_period %q: not a duration, flotila's default (%s) is used", v, shortDur(app.DefaultShutdownTimeout))
		} else {
			if d < app.MinShutdownTimeout || d > app.MaxShutdownTimeout {
				d = max(app.MinShutdownTimeout, min(d, app.MaxShutdownTimeout))
				c.warn(n, "stop_grace_period %s: flotila allows %s-%s, %s is used", v, shortDur(app.MinShutdownTimeout), shortDur(app.MaxShutdownTimeout), shortDur(d))
			}
			sd.Timeout = shortDur(d)
		}
	}
	if v := str(s["stop_signal"]); v != "" {
		sig := strings.ToUpper(v)
		if !strings.HasPrefix(sig, "SIG") {
			sig = "SIG" + sig
		}
		if slices.Contains(app.ShutdownSignals, sig) {
			sd.Signal = sig
		} else {
			c.warn(n, "stop_signal %s dropped: flotila stops with one of %s", v, strings.Join(app.ShutdownSignals, ", "))
		}
	}
	if *sd != (app.Shutdown{}) {
		sv.Shutdown = sd
	}
}
