package app

import (
	"fmt"
	"slices"
)

// Suspicious activity detectors (server/anomalies.go): built-in checks over
// the event log, each on or off with a threshold and a window. The policy
// (flotila/anomaly-policy) stores every detector after Normalize.

// AnomalyDetector describes a built-in detector and its defaults.
type AnomalyDetector struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Threshold: how many matching events within the window make a
	// finding (0: the detector has no threshold, one event is enough).
	Threshold int `json:"threshold"`
	// Window in minutes.
	Window int `json:"window_min"`
	// Unit: what the threshold counts.
	Unit string `json:"unit,omitempty"`
}

// AnomalyDetectors are the built-in detectors, in display order.
var AnomalyDetectors = []AnomalyDetector{
	{"mass_delete", "Many deletes", "One credential deleted this many apps, databases, projects, environments, users or teams (trash purges too) within the window. GitOps prunes are left out.", 5, 10, "deletes"},
	{"secret_reads", "Mass secret reads", "One credential read this many secrets within the window: database credentials, dumps and their download links, temporary database credentials, file copies out of containers, apps saved as templates.", 10, 10, "reads"},
	{"token_new_address", "Fresh token from a new network", "An API token used from another network (/24, /48) than the one it was created from, within the window after its creation.", 0, 24 * 60, ""},
	{"root_token", "Root token outside break glass", "The root token (FLOTILA_TOKEN) made a change without a break-glass reason while admin users exist. One finding per window.", 0, 60, ""},
	{"role_escalation", "Role escalation", "A user changed their own role, bindings or team, or an account created within the window changed users, teams, invites or other users' tokens.", 0, 24 * 60, ""},
	{"signin_addresses", "Sign-ins from many addresses", "One user signed in from this many different addresses within the window.", 4, 60, "addresses"},
	{"rate_limit_storm", "Rate-limit storm", "One credential hit the API rate limits in this many different minutes within the window.", 5, 10, "minutes"},
}

// AnomalyDetectorOf returns the built-in detector of a name.
func AnomalyDetectorOf(name string) (AnomalyDetector, bool) {
	i := slices.IndexFunc(AnomalyDetectors, func(d AnomalyDetector) bool { return d.Name == name })
	if i < 0 {
		return AnomalyDetector{}, false
	}
	return AnomalyDetectors[i], true
}

// AnomalySetting is one detector's setting.
type AnomalySetting struct {
	Enabled   bool `json:"enabled"`
	Threshold int  `json:"threshold,omitempty"`
	Window    int  `json:"window_min,omitempty"`
}

// AnomalyPolicy: the detectors' settings by name.
type AnomalyPolicy struct {
	Detectors map[string]AnomalySetting `json:"detectors"`
}

// DefaultAnomalyPolicy has every detector on with its defaults.
func DefaultAnomalyPolicy() AnomalyPolicy {
	p := AnomalyPolicy{Detectors: map[string]AnomalySetting{}}
	for _, d := range AnomalyDetectors {
		p.Detectors[d.Name] = AnomalySetting{Enabled: true, Threshold: d.Threshold, Window: d.Window}
	}
	return p
}

// Normalize fills detectors the policy does not name with their defaults
// (a detector added in a later version starts on) and zero thresholds and
// windows with the defaults.
func (p *AnomalyPolicy) Normalize() {
	if p.Detectors == nil {
		p.Detectors = map[string]AnomalySetting{}
	}
	for _, d := range AnomalyDetectors {
		s, ok := p.Detectors[d.Name]
		if !ok {
			s.Enabled = true
		}
		if d.Threshold == 0 {
			s.Threshold = 0
		} else if s.Threshold == 0 {
			s.Threshold = d.Threshold
		}
		if s.Window == 0 {
			s.Window = d.Window
		}
		p.Detectors[d.Name] = s
	}
}

// Validate checks a policy (after Normalize).
func (p *AnomalyPolicy) Validate() error {
	for name, s := range p.Detectors {
		d, ok := AnomalyDetectorOf(name)
		if !ok {
			return fmt.Errorf("detectors: unknown detector %q", name)
		}
		if d.Threshold > 0 && (s.Threshold < 2 || s.Threshold > 1000) {
			return fmt.Errorf("detectors.%s.threshold: 2-1000", name)
		}
		if d.Threshold == 0 && s.Threshold != 0 {
			return fmt.Errorf("detectors.%s.threshold: this detector has none", name)
		}
		if s.Window < 1 || s.Window > 7*24*60 {
			return fmt.Errorf("detectors.%s.window_min: 1-10080 (a week)", name)
		}
	}
	return nil
}

// On reports whether a detector is enabled, with its setting.
func (p *AnomalyPolicy) On(name string) (AnomalySetting, bool) {
	s, ok := p.Detectors[name]
	return s, ok && s.Enabled
}
