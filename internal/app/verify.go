package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Deploy verification: after a deploy of a service with Verify turns
// healthy, the control plane requests Path on every new instance each
// Every, for For. Failures consecutive failed rounds fail the deploy and
// (OnFailure "rollback", the default) put the app's previous config back
// (server/verify.go).
//
// Alerts watches the app's alerts for a window after the deployment is
// healthy: one about the app that starts firing inside it rolls back (or
// notifies) the same way. A Verify with only Alerts makes no requests.
type Verify struct {
	Path string `json:"path,omitempty"`
	// Status the response must have; 0: any 2xx or 3xx.
	Status int `json:"status,omitempty"`
	// Body the response must contain (in its first 64 KiB).
	Body string `json:"body,omitempty"`
	// For: the verification window ("2m"; 10s-30m, default 1m).
	For string `json:"for,omitempty"`
	// Every: time between rounds ("10s"; 2s-5m, default 10s).
	Every string `json:"every,omitempty"`
	// Failures: consecutive failed rounds that fail the deploy (1-20,
	// default 3).
	Failures int `json:"failures,omitempty"`
	// OnFailure: rollback (default) or notify.
	OnFailure string `json:"on_failure,omitempty"`
	// Alerts: roll back when the app's alerts fire after the deploy.
	Alerts *VerifyAlerts `json:"alerts,omitempty"`
}

// VerifyAlerts: alerts about the app (or this service) of Kinds whose
// condition starts within Window after the deployment turned healthy fail
// the deploy (one pending or firing before that is not counted).
type VerifyAlerts struct {
	// Window: how long to watch ("10m"; 1m-2h, default 10m).
	Window string `json:"window,omitempty"`
	// Kinds: alert kinds or rule names (default error_rate, latency_high,
	// crash_loop, service_down).
	Kinds []string `json:"kinds,omitempty"`
	// Action: rollback (default) or notify.
	Action string `json:"action,omitempty"`
}

// VerifyAlertKinds are the kinds watched without Kinds.
var VerifyAlertKinds = []string{"error_rate", "latency_high", "crash_loop", "service_down"}

// VerifyAlertsDefaultWindow is the window without Window.
const VerifyAlertsDefaultWindow = 10 * time.Minute

// Watch is the alert window.
func (va *VerifyAlerts) Watch() time.Duration { return durOr(va.Window, VerifyAlertsDefaultWindow) }

// Watches: the alert kinds watched.
func (va *VerifyAlerts) Watches() []string {
	if len(va.Kinds) > 0 {
		return va.Kinds
	}
	return VerifyAlertKinds
}

// Matches: an alert of kind fired by rule is one of the watched.
func (va *VerifyAlerts) Matches(kind, rule string) bool {
	for _, k := range va.Watches() {
		if k == kind || (rule != "" && k == rule) {
			return true
		}
	}
	return false
}

// RollsBack: a firing alert puts the previous config back.
func (va *VerifyAlerts) RollsBack() bool { return va.Action != VerifyNotify }

// Requests: the verification makes HTTP requests (a path is set).
func (v *Verify) Requests() bool { return v.Path != "" }

// Defaults and bounds.
const (
	VerifyDefaultFor      = time.Minute
	VerifyDefaultEvery    = 10 * time.Second
	VerifyDefaultFailures = 3
	VerifyRollback        = "rollback"
	VerifyNotify          = "notify"
)

// Window is the verification window.
func (v *Verify) Window() time.Duration { return durOr(v.For, VerifyDefaultFor) }

// Interval is the time between rounds.
func (v *Verify) Interval() time.Duration { return durOr(v.Every, VerifyDefaultEvery) }

// MaxFailures is how many consecutive failed rounds fail the deploy.
func (v *Verify) MaxFailures() int {
	if v.Failures > 0 {
		return v.Failures
	}
	return VerifyDefaultFailures
}

// RollsBack: a failed verification puts the previous config back.
func (v *Verify) RollsBack() bool { return v.OnFailure != VerifyNotify }

// Accepts says whether a response passes: nil, or what was wrong.
func (v *Verify) Accepts(status int, body []byte) error {
	switch {
	case v.Status != 0 && status != v.Status:
		return fmt.Errorf("status %d, want %d", status, v.Status)
	case v.Status == 0 && (status < 200 || status > 399):
		return fmt.Errorf("status %d", status)
	case v.Body != "" && !strings.Contains(string(body), v.Body):
		return fmt.Errorf("status %d, body without %q", status, v.Body)
	}
	return nil
}

func durOr(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// Verifies: some service of the app verifies its deploys.
func (a *App) Verifies() bool {
	for _, sv := range a.Services {
		if sv.Verify != nil {
			return true
		}
	}
	return false
}

func (sv *Service) validateVerify(pre string) []error {
	v := sv.Verify
	if v == nil {
		return nil
	}
	pre += "verify: "
	var errs []error
	errs = append(errs, v.Alerts.validate(pre+"alerts: ")...)
	if v.Path == "" && v.Alerts != nil {
		// Alerts only: no requests, so no port or request settings.
		if v.Status != 0 || v.Body != "" || v.For != "" || v.Every != "" || v.Failures != 0 {
			errs = append(errs, errors.New(pre+"status, body, for, every and failures need a path"))
		}
		if v.OnFailure != "" {
			errs = append(errs, errors.New(pre+"on_failure is for the requests: alerts.action says what an alert does"))
		}
		return errs
	}
	if sv.Port == 0 {
		errs = append(errs, errors.New(pre+"the service needs a port: the checks are HTTP requests to it"))
	}
	if !strings.HasPrefix(v.Path, "/") || strings.ContainsAny(v.Path, " \t\r\n") {
		errs = append(errs, errors.New(pre+`path must start with "/", e.g. /healthz`))
	}
	if v.Status != 0 && (v.Status < 100 || v.Status > 599) {
		errs = append(errs, errors.New(pre+"status must be an HTTP status, 100-599"))
	}
	if len(v.Body) > 1024 {
		errs = append(errs, errors.New(pre+"body: at most 1024 characters"))
	}
	for _, d := range []struct {
		name, val string
		lo, hi    time.Duration
	}{{"for", v.For, 10 * time.Second, 30 * time.Minute}, {"every", v.Every, 2 * time.Second, 5 * time.Minute}} {
		if d.val == "" {
			continue
		}
		if x, err := time.ParseDuration(d.val); err != nil || x < d.lo || x > d.hi {
			errs = append(errs, fmt.Errorf(pre+"%s: a duration from %s to %s", d.name, d.lo, d.hi))
		}
	}
	if v.Failures < 0 || v.Failures > 20 {
		errs = append(errs, errors.New(pre+"failures: 1-20 (default 3)"))
	}
	if v.OnFailure != "" && v.OnFailure != VerifyRollback && v.OnFailure != VerifyNotify {
		errs = append(errs, errors.New(pre+"on_failure: rollback or notify"))
	}
	if len(errs) == 0 && v.Interval() > v.Window() {
		errs = append(errs, errors.New(pre+"every must not be longer than for"))
	}
	return errs
}

// verifyAlertName: an alert kind or rule name.
var verifyAlertName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func (va *VerifyAlerts) validate(pre string) []error {
	if va == nil {
		return nil
	}
	var errs []error
	if va.Window != "" {
		if d, err := time.ParseDuration(va.Window); err != nil || d < time.Minute || d > 2*time.Hour {
			errs = append(errs, errors.New(pre+"window: a duration from 1m to 2h"))
		}
	}
	if len(va.Kinds) > 20 {
		errs = append(errs, errors.New(pre+"kinds: at most 20"))
	}
	for _, k := range va.Kinds {
		if !verifyAlertName.MatchString(k) {
			errs = append(errs, fmt.Errorf(pre+"kinds: %q is not an alert kind or rule name", k))
			break
		}
	}
	if va.Action != "" && va.Action != VerifyRollback && va.Action != VerifyNotify {
		errs = append(errs, errors.New(pre+"action: rollback or notify"))
	}
	return errs
}
