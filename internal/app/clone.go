package app

import "slices"

// Cloning an app (server/appclone.go) copies its spec into another
// environment or project. Domains are names one app owns, so a clone
// starts without them unless new ones are given; the settings that only
// mean something with a domain go with them.

// DropDomainSettings clears what a service without domains cannot keep
// (each of these is refused by Validate without a domain) and returns
// the names of the settings it removed. A TCP service keeps allow_ips.
func (sv *Service) DropDomainSettings() []string {
	var out []string
	drop := func(name string, set bool) bool {
		if set {
			out = append(out, name)
		}
		return set
	}
	if drop("path", sv.Path != "") {
		sv.Path, sv.StripPrefix = "", false
	}
	if drop("sleep_after", sv.SleepAfter != "") {
		sv.SleepAfter = ""
	}
	if drop("redirect_from", len(sv.RedirectFrom) > 0) {
		sv.RedirectFrom = nil
	}
	if drop("basic_auth", len(sv.BasicAuth) > 0) {
		sv.BasicAuth = nil
	}
	if drop("allow_ips", len(sv.AllowIPs) > 0 && !sv.Layer4()) {
		sv.AllowIPs = nil
	}
	if drop("maintenance", sv.Maintenance != nil) {
		sv.Maintenance = nil
	}
	if drop("error_pages", len(sv.ErrorPages) > 0) {
		sv.ErrorPages = nil
	}
	if drop("slo", sv.SLO != nil) {
		sv.SLO = nil
	}
	if drop("sign_in", sv.SignIn != nil) {
		sv.SignIn = nil
	}
	if drop("cors", sv.CORS != nil) {
		sv.CORS = nil
	}
	if drop("redirects", len(sv.Redirects) > 0) {
		sv.Redirects = nil
	}
	if drop("rewrites", len(sv.Rewrites) > 0) {
		sv.Rewrites = nil
	}
	if drop("rate_limit", sv.RateLimit != nil) {
		sv.RateLimit = nil
	}
	if drop("waf", sv.WAF != nil) {
		sv.WAF = nil
	}
	if drop("headers", sv.Headers != nil) {
		sv.Headers = nil
	}
	if drop("limits", sv.Limits != nil) {
		sv.Limits = nil
	}
	if drop("cache", sv.Cache != nil) {
		sv.Cache = nil
	}
	if drop("client_auth", sv.ClientAuth != nil) {
		sv.ClientAuth = nil
	}
	if as := sv.Autoscale; as != nil && as.RPS > 0 {
		c := *as
		c.RPS = 0
		if c.CPU == 0 && c.Memory == 0 && c.Metric == nil { // no target left
			out = append(out, "autoscale")
			sv.Count = max(sv.Count, as.Min)
			sv.Autoscale = nil
		} else {
			out = append(out, "autoscale.requests_per_second")
			sv.Autoscale = &c
		}
	}
	return out
}

// SecretFiles lists the paths of the service's secret config files.
func (sv *Service) SecretFiles() []string {
	var out []string
	for _, f := range sv.Files {
		if f.Secret {
			out = append(out, f.Path)
		}
	}
	return out
}

// DropSecretFiles removes the service's secret config files.
func (sv *Service) DropSecretFiles() {
	sv.Files = slices.DeleteFunc(slices.Clone(sv.Files), func(f File) bool { return f.Secret })
	if len(sv.Files) == 0 {
		sv.Files = nil
	}
}
