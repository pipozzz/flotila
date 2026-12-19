package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Deploy verification: after a deploy of a service with Verify turns
// healthy, the control plane requests Path on every new instance each
// Every, for For. Failures consecutive failed rounds fail the deploy and
// (OnFailure "rollback", the default) put the app's previous config back
// (server/verify.go).
type Verify struct {
	Path string `json:"path"`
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
}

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
