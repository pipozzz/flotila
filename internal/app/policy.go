package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Guardrail policies: rules that app and database saves must pass, per
// project (Project.Policies) or for every project (the global list,
// server/policies.go). A deny policy refuses a save that breaks it; a warn
// policy lets it through and says so in the response.
type Policy struct {
	Name string `json:"name"`
	// Environments it applies to; empty: all.
	Environments []string `json:"environments,omitempty"`
	// Mode: deny (default) or warn.
	Mode string `json:"mode,omitempty"`

	// Registries: an app's image must start with one of these
	// ("ghcr.io/acme/", "registry.example.com/"). Images flotila builds
	// (git apps) come from its own registry and are not checked.
	Registries []string `json:"registries,omitempty"`
	// NoLatest: an image tag must be given and not be "latest".
	NoLatest bool `json:"no_latest,omitempty"`
	// Digest: images pinned by digest (name@sha256:...).
	Digest bool `json:"digest,omitempty"`
	// MinInstances: services with a port run at least this many instances
	// (autoscaled: the minimum).
	MinInstances int `json:"min_instances,omitempty"`
	// Verify: services with domains verify their deploys (Service.Verify).
	Verify bool `json:"verify,omitempty"`
	// MaxCPU (MHz) and MaxMemoryMB per instance, for apps and databases.
	MaxCPU      int `json:"max_cpu,omitempty"`
	MaxMemoryMB int `json:"max_memory_mb,omitempty"`
	// MaxMemoryMaxMB caps what an app's instance may use: its
	// memory_max_mb, or memory_mb when it has none (MaxMemoryMB caps the
	// reservation alone).
	MaxMemoryMaxMB int `json:"max_memory_max_mb,omitempty"`
	// Backups: databases (that can be backed up) and apps with volumes
	// have a backup schedule.
	Backups bool `json:"backups,omitempty"`
	// Licenses: allowed or denied licenses of the packages in an app's
	// images, from the image scans' SBOMs (license.go). Checked when an
	// image is new to the app (server/licenses.go), not on every save.
	Licenses *LicensePolicy `json:"licenses,omitempty"`
}

const (
	PolicyDeny = "deny"
	PolicyWarn = "warn"
)

var policyNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// Warns: the policy only warns.
func (p *Policy) Warns() bool { return p.Mode == PolicyWarn }

// AppliesTo: the policy covers environment env.
func (p *Policy) AppliesTo(env string) bool {
	return len(p.Environments) == 0 || slices.Contains(p.Environments, env)
}

// Validate checks a policy; envs are the project's environments (nil for
// the global list: any environment name).
func (p *Policy) Validate(envs []string) error {
	var errs []error
	pre := "policy " + p.Name + ": "
	if !policyNameRe.MatchString(p.Name) {
		errs = append(errs, fmt.Errorf("policy %q: name of lowercase letters, digits and dashes, at most 40", p.Name))
	}
	if p.Mode != "" && p.Mode != PolicyDeny && p.Mode != PolicyWarn {
		errs = append(errs, errors.New(pre+"mode: deny or warn"))
	}
	for _, e := range p.Environments {
		if envs != nil && !slices.Contains(envs, e) {
			errs = append(errs, fmt.Errorf(pre+"no environment %q", e))
		} else if err := ValidSegment("environment", e); err != nil {
			errs = append(errs, errors.New(pre+err.Error()))
		}
	}
	for _, r := range p.Registries {
		if r == "" || strings.ContainsAny(r, " \t@") {
			errs = append(errs, fmt.Errorf(pre+"registry %q: an image prefix like ghcr.io/acme/", r))
		}
	}
	if p.MinInstances < 0 || p.MinInstances > 100 {
		errs = append(errs, errors.New(pre+"min_instances: 0-100"))
	}
	if p.MaxCPU < 0 || p.MaxMemoryMB < 0 || p.MaxMemoryMaxMB < 0 {
		errs = append(errs, errors.New(pre+"max_cpu, max_memory_mb and max_memory_max_mb: positive or 0 (no limit)"))
	}
	if p.Licenses != nil {
		if err := p.Licenses.Validate(pre); err != nil {
			errs = append(errs, err)
		}
	}
	if len(p.Registries) == 0 && !p.NoLatest && !p.Digest && p.MinInstances == 0 && !p.Verify && p.MaxCPU == 0 && p.MaxMemoryMB == 0 && p.MaxMemoryMaxMB == 0 && !p.Backups && p.Licenses == nil {
		errs = append(errs, errors.New(pre+"no rule: set at least one"))
	}
	return errors.Join(errs...)
}

// ValidatePolicies checks a list: each policy, and names once.
func ValidatePolicies(ps []Policy, envs []string) error {
	var errs []error
	for i := range ps {
		if err := ps[i].Validate(envs); err != nil {
			errs = append(errs, err)
		}
		for _, o := range ps[:i] {
			if o.Name == ps[i].Name {
				errs = append(errs, fmt.Errorf("policy %q twice", o.Name))
			}
		}
	}
	return errors.Join(errs...)
}

// imageTag is an image reference's tag ("" when none) and whether it is
// pinned by digest.
func imageTag(image string) (tag string, digest bool) {
	if i := strings.Index(image, "@"); i >= 0 {
		return "", strings.HasPrefix(image[i+1:], "sha256:")
	}
	last := image[strings.LastIndex(image, "/")+1:]
	if i := strings.LastIndex(last, ":"); i >= 0 {
		return last[i+1:], false
	}
	return "", false
}

// CheckApp lists what in a breaks the policy (a is checked as deployed:
// with defaults).
func (p *Policy) CheckApp(a *App) []string {
	var out []string
	if a.Source == nil && a.Image != "" {
		out = append(out, p.checkImage("", a.Image)...)
	}
	for _, sv := range a.Services {
		pre := "service " + sv.Name + ": "
		for _, sc := range sv.Sidecars {
			out = append(out, p.checkImage(pre+"sidecar "+sc.Name+": ", sc.Image)...)
		}
		if p.MinInstances > 0 && sv.Port > 0 {
			n := sv.Count
			if sv.Autoscale != nil {
				n = sv.Autoscale.Min
			}
			if n < p.MinInstances {
				out = append(out, fmt.Sprintf(pre+"%d instances, at least %d", n, p.MinInstances))
			}
		}
		if p.Verify && len(sv.Domains) > 0 && sv.Verify == nil {
			out = append(out, pre+"set verify (deploy verification)")
		}
		if p.MaxCPU > 0 && sv.CPU > p.MaxCPU {
			out = append(out, fmt.Sprintf(pre+"%d MHz CPU, at most %d", sv.CPU, p.MaxCPU))
		}
		if p.MaxMemoryMB > 0 && sv.MemoryMB > p.MaxMemoryMB {
			out = append(out, fmt.Sprintf(pre+"%d MB memory, at most %d", sv.MemoryMB, p.MaxMemoryMB))
		}
		if lim := sv.MemoryLimit(); p.MaxMemoryMaxMB > 0 && lim > p.MaxMemoryMaxMB {
			out = append(out, fmt.Sprintf(pre+"may use %d MB memory (memory_max_mb), at most %d", lim, p.MaxMemoryMaxMB))
		}
		if p.Backups && len(sv.Volumes) > 0 && a.Backup == nil {
			out = append(out, pre+"has volumes: set a backup schedule")
		}
	}
	return out
}

// checkImage: the registries, digest and latest rules for one image.
func (p *Policy) checkImage(pre, image string) []string {
	var out []string
	if len(p.Registries) > 0 && !slices.ContainsFunc(p.Registries, func(r string) bool { return strings.HasPrefix(image, r) }) {
		out = append(out, fmt.Sprintf(pre+"image %s is not from %s", image, strings.Join(p.Registries, ", ")))
	}
	tag, digest := imageTag(image)
	if p.Digest && !digest {
		out = append(out, fmt.Sprintf(pre+"image %s is not pinned by digest (@sha256:…)", image))
	}
	if p.NoLatest && !digest && (tag == "" || tag == "latest") {
		out = append(out, fmt.Sprintf(pre+"image %s: give a version tag, not latest", image))
	}
	return out
}

// CheckDB lists what in d breaks the policy.
func (p *Policy) CheckDB(d *Database) []string {
	var out []string
	if p.MaxCPU > 0 && d.CPU > p.MaxCPU {
		out = append(out, fmt.Sprintf("%d MHz CPU, at most %d", d.CPU, p.MaxCPU))
	}
	if p.MaxMemoryMB > 0 && d.MemoryMB > p.MaxMemoryMB {
		out = append(out, fmt.Sprintf("%d MB memory, at most %d", d.MemoryMB, p.MaxMemoryMB))
	}
	if p.Backups && d.Backup == nil && !Kinds[d.Kind].NoBackup {
		out = append(out, "set a backup schedule")
	}
	return out
}

// Violations are what a save breaks: deny refuses it, warn is reported.
type Violations struct {
	Deny []string `json:"deny,omitempty"`
	Warn []string `json:"warn,omitempty"`
}

func (v Violations) Empty() bool { return len(v.Deny) == 0 && len(v.Warn) == 0 }

// Error is the deny list as one error.
func (v Violations) Error() error {
	if len(v.Deny) == 0 {
		return nil
	}
	return errors.New("policy: " + strings.Join(v.Deny, "; "))
}

// Evaluate runs check for each policy that covers env.
func Evaluate(ps []Policy, env string, check func(*Policy) []string) Violations {
	var v Violations
	for i := range ps {
		p := &ps[i]
		if !p.AppliesTo(env) {
			continue
		}
		for _, m := range check(p) {
			m = p.Name + ": " + m
			if p.Warns() {
				v.Warn = append(v.Warn, m)
			} else {
				v.Deny = append(v.Deny, m)
			}
		}
	}
	return v
}

// CheckPolicy: p.CheckApp(a), for Evaluate.
func (a *App) CheckPolicy(p *Policy) []string { return p.CheckApp(a) }

// CheckPolicy: p.CheckDB(d), for Evaluate.
func (d *Database) CheckPolicy(p *Policy) []string { return p.CheckDB(d) }
