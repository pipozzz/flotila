package app

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
)

// LogDrain ships a project's app logs to an outside service as one more
// sink of the log collector (Vector on every node). Environments and Apps
// narrow it down (empty: all of the project's apps); only app logs
// (namespace default) are ever sent, never the platform's own. The token
// and password are write-only.
type LogDrain struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // http | loki | datadog | betterstack | syslog
	// URL: http: the endpoint (NDJSON, one line a log event); loki: the
	// base URL (/loki/api/v1/push is appended); datadog: optional, the
	// intake URL instead of the site's; betterstack: the source's
	// ingesting host (https://in.logs.betterstack.com by default);
	// syslog: tcp://host:port, udp://host:port or tls://host:port.
	URL string `json:"url,omitempty"`
	// User: basic auth with Password (http, loki).
	User string `json:"user,omitempty"`
	// Site: datadog's site (datadoghq.com, datadoghq.eu, us3.datadoghq.com, ...).
	Site string `json:"site,omitempty"`
	// Tenant: loki's X-Scope-OrgID.
	Tenant string `json:"tenant,omitempty"`

	Environments []string `json:"environments,omitempty"`
	Apps         []string `json:"apps,omitempty"`
	// MinLevel drops lines below it ("" all; info, warn, error). Lines
	// without a recognized level count as info.
	MinLevel string `json:"min_level,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`

	// Token: bearer token (http, loki, betterstack) or API key (datadog).
	Token    string `json:"-"`
	Password string `json:"-"`
}

// Log drain kinds.
const (
	DrainHTTP        = "http"
	DrainLoki        = "loki"
	DrainDatadog     = "datadog"
	DrainBetterStack = "betterstack"
	DrainSyslog      = "syslog"
)

// DrainKinds lists the supported kinds.
var DrainKinds = []string{DrainHTTP, DrainLoki, DrainDatadog, DrainBetterStack, DrainSyslog}

// BetterStackURL is Better Stack's default ingesting host.
const BetterStackURL = "https://in.logs.betterstack.com"

var drainLevels = []string{"", "info", "warn", "error"}

// ID is the drain's name in the collector's config and its status.
func (d *LogDrain) ID() string { return "drain__" + d.Project + "__" + d.Name }

// Validate checks the drain; credentials are checked too (the caller has
// already put back the stored ones an update keeps).
func (d *LogDrain) Validate() error {
	var errs []error
	if err := ValidProject(d.Project); err != nil {
		errs = append(errs, err)
	}
	if err := ValidSegment("log drain", d.Name); err != nil {
		errs = append(errs, err)
	}
	for _, e := range d.Environments {
		if err := ValidSegment("environments", e); err != nil {
			errs = append(errs, err)
		}
	}
	for _, a := range d.Apps {
		if err := ValidSegment("apps", a); err != nil {
			errs = append(errs, err)
		}
	}
	if !slices.Contains(drainLevels, d.MinLevel) {
		errs = append(errs, errors.New("min_level: info, warn or error (empty: all lines)"))
	}
	if strings.ContainsAny(d.User+d.Tenant+d.Site, "\n\r\t ") || len(d.User) > 200 || len(d.Tenant) > 200 {
		errs = append(errs, errors.New("user, tenant, site: no spaces"))
	}
	if len(d.Token) > 4096 || len(d.Password) > 4096 || strings.ContainsAny(d.Token+d.Password, "\n\r") {
		errs = append(errs, errors.New("token, password: one line, at most 4096 characters"))
	}
	web := func(required bool) {
		if d.URL == "" && !required {
			return
		}
		u, err := url.Parse(d.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Fragment != "" {
			errs = append(errs, errors.New("url: an http(s) URL"))
		}
	}
	switch d.Kind {
	case DrainHTTP:
		web(true)
		if d.User != "" && d.Password == "" || d.User == "" && d.Password != "" {
			errs = append(errs, errors.New("user and password: both or neither (basic auth)"))
		}
		if d.User != "" && d.Token != "" {
			errs = append(errs, errors.New("token or user and password, not both"))
		}
	case DrainLoki:
		web(true)
		if d.User != "" && d.Password == "" || d.User == "" && d.Password != "" {
			errs = append(errs, errors.New("user and password: both or neither (basic auth, e.g. a Grafana Cloud user and token)"))
		}
		if d.User != "" && d.Token != "" {
			errs = append(errs, errors.New("token or user and password, not both"))
		}
	case DrainDatadog:
		web(false)
		if d.Token == "" {
			errs = append(errs, errors.New("token: the Datadog API key"))
		}
		if d.Site != "" && !strings.Contains(d.Site, ".") {
			errs = append(errs, errors.New("site: e.g. datadoghq.com or datadoghq.eu"))
		}
	case DrainBetterStack:
		web(false)
		if d.Token == "" {
			errs = append(errs, errors.New("token: the source's token"))
		}
	case DrainSyslog:
		if _, _, err := d.SyslogAddr(); err != nil {
			errs = append(errs, err)
		}
		if d.Token != "" || d.User != "" || d.Password != "" {
			errs = append(errs, errors.New("syslog: no token, user or password"))
		}
	default:
		errs = append(errs, errors.New("kind: http, loki, datadog, betterstack or syslog"))
	}
	if d.Kind != DrainLoki && d.Tenant != "" {
		errs = append(errs, errors.New("tenant: loki only"))
	}
	if d.Kind != DrainDatadog && d.Site != "" {
		errs = append(errs, errors.New("site: datadog only"))
	}
	return errors.Join(errs...)
}

// SyslogAddr splits a syslog drain's URL into its mode (tcp, udp, tls)
// and host:port.
func (d *LogDrain) SyslogAddr() (mode, addr string, err error) {
	u, perr := url.Parse(d.URL)
	if perr != nil || !slices.Contains([]string{"tcp", "udp", "tls"}, u.Scheme) || u.Path != "" || u.User != nil || u.RawQuery != "" {
		return "", "", errors.New("url: tcp://host:port, udp://host:port or tls://host:port")
	}
	if _, port, err := net.SplitHostPort(u.Host); err != nil || port == "" || u.Hostname() == "" {
		return "", "", fmt.Errorf("url: %q needs a host and a port", d.URL)
	}
	return u.Scheme, u.Host, nil
}

// Matches reports whether an app's logs go to the drain.
func (d *LogDrain) Matches(project, environment, name string) bool {
	return !d.Disabled && project == d.Project &&
		(len(d.Environments) == 0 || slices.Contains(d.Environments, environment)) &&
		(len(d.Apps) == 0 || slices.Contains(d.Apps, name))
}
