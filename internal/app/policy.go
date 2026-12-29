package app

import (
	"errors"
	"fmt"
	"path"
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
	// Projects it applies to, global policies only; empty: all. An entry
	// "!name" leaves that project out.
	Projects []string `json:"projects,omitempty"`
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
	// Replicas: databases of a kind that can have replicas have them, so
	// losing one node does not stop them.
	Replicas bool `json:"replicas,omitempty"`
	// Licenses: allowed or denied licenses of the packages in an app's
	// images, from the image scans' SBOMs (license.go). Checked when an
	// image is new to the app (server/licenses.go), not on every save.
	Licenses *LicensePolicy `json:"licenses,omitempty"`
	// NodePools: the node pools an app's services, one-off jobs and a
	// database may run in (names or globs with * and ?,
	// "{project}" for the project's name). "default" is Nomad's default
	// pool, where everything without a placement runs: list it to allow
	// that.
	NodePools []string `json:"node_pools,omitempty"`
	// Container: hardening rules for every service's app task and sidecar.
	Container *ContainerPolicy `json:"container,omitempty"`
	// Capacity: a save whose instances do not fit the free resources of
	// their pools' ready nodes is refused (deny) or warned about (warn),
	// unless an autoscaling group of the pool adds nodes (capacity.go,
	// server/capacity.go). Without the rule it is always a warning.
	Capacity bool `json:"capacity,omitempty"`
	// SecretScan: git apps scan their builds for credentials at least in
	// this mode (warn or block; source.secret_scan, app/secretscan.go).
	SecretScan string `json:"secret_scan,omitempty"`
	// Sizes: every service's and database's CPU and memory match one of
	// these size presets by name (sizepresets.go; a service's
	// memory_max_mb at most the preset's).
	Sizes []string `json:"sizes,omitempty"`
	// SizeDefs: the presets the project has (filled by the server before a
	// check; nil = DefaultSizePresets). Not stored.
	SizeDefs []SizePreset `json:"-"`
}

// ContainerPolicy: container hardening a policy asks of each service and
// sidecar (Container's options).
type ContainerPolicy struct {
	// NonRoot: the process does not run as root: container.user is set
	// (never root), or the image's config names a user other than root.
	// The image is read from its registry (server/policyimages.go); an
	// image that cannot be read only warns.
	NonRoot bool `json:"non_root,omitempty"`
	// ReadOnly: container.read_only.
	ReadOnly bool `json:"read_only,omitempty"`
	// NoNewPrivileges: container.no_new_privileges.
	NoNewPrivileges bool `json:"no_new_privileges,omitempty"`
	// CapDropAll: container.cap_drop is ["ALL"].
	CapDropAll bool `json:"cap_drop_all,omitempty"`
}

func (c *ContainerPolicy) empty() bool {
	return c == nil || !c.NonRoot && !c.ReadOnly && !c.NoNewPrivileges && !c.CapDropAll
}

// NonRoot: the policy has the non_root rule.
func (p *Policy) NonRoot() bool { return p.Container != nil && p.Container.NonRoot }

const (
	PolicyDeny = "deny"
	PolicyWarn = "warn"
)

var policyNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// Warns: the policy only warns.
func (p *Policy) Warns() bool { return p.Mode == PolicyWarn }

// projectPlaceholder in a node pool pattern stands for the project's name.
const projectPlaceholder = "{project}"

var poolPatternRe = regexp.MustCompile(`^[a-zA-Z0-9_*?-]*$`)

// validPoolPattern: a pool name or glob (* and ?), optionally with
// {project}; nothing path.Match could fail on.
func validPoolPattern(s string) bool {
	return s != "" && len(s) <= 128 && poolPatternRe.MatchString(strings.ReplaceAll(s, projectPlaceholder, ""))
}

// allowsPool: pool matches one of the policy's node pool patterns
// ("{project}" already replaced, ForProject).
func (p *Policy) allowsPool(pool string) bool {
	for _, n := range p.NodePools {
		if ok, _ := path.Match(n, pool); ok {
			return true
		}
	}
	return false
}

// CoversProject: a global policy's projects include project.
func (p *Policy) CoversProject(project string) bool {
	in, incl := false, false
	for _, e := range p.Projects {
		if name, ok := strings.CutPrefix(e, "!"); ok {
			if name == project {
				return false
			}
			continue
		}
		incl = true
		in = in || e == project
	}
	return in || !incl
}

// ForProject are the policies a project's saves are checked against: the
// global ones that cover it, then its own, with "{project}" in node pool
// patterns replaced by its name. Each one is checked on its own, so a
// project's policy only narrows what the global ones allow.
func ForProject(global []Policy, project string, own []Policy) []Policy {
	var out []Policy
	for _, ps := range [][]Policy{global, own} {
		for _, p := range ps {
			if !p.CoversProject(project) {
				continue
			}
			if len(p.NodePools) > 0 {
				np := make([]string, len(p.NodePools))
				for i, n := range p.NodePools {
					np[i] = strings.ReplaceAll(n, projectPlaceholder, project)
				}
				p.NodePools = np
			}
			out = append(out, p)
		}
	}
	return out
}

// AppliesTo: the policy covers environment env.
func (p *Policy) AppliesTo(env string) bool {
	return len(p.Environments) == 0 || slices.Contains(p.Environments, env)
}

// Validate checks a policy; envs are the project's environments (nil for
// the global list: any environment name).
func (p *Policy) Validate(envs []string) error { return p.validate(envs, false) }

func (p *Policy) validate(envs []string, global bool) error {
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
	if len(p.Projects) > 0 && !global {
		errs = append(errs, errors.New(pre+"projects: only in global policies (a project's own cover that project)"))
	}
	if len(p.Projects) > 100 {
		errs = append(errs, errors.New(pre+"projects: at most 100"))
	}
	for _, e := range p.Projects {
		if err := ValidSegment("project", strings.TrimPrefix(e, "!")); err != nil {
			errs = append(errs, errors.New(pre+"projects: "+err.Error()))
		}
	}
	if len(p.NodePools) > 100 {
		errs = append(errs, errors.New(pre+"node_pools: at most 100"))
	}
	for _, n := range p.NodePools {
		if !validPoolPattern(n) {
			errs = append(errs, fmt.Errorf(pre+"node_pools %q: a pool name or glob of letters, digits, -, _, * and ?, or {project}", n))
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
	if p.SecretScan != "" && p.SecretScan != SecretScanWarn && p.SecretScan != SecretScanBlock {
		errs = append(errs, errors.New(pre+"secret_scan: warn or block"))
	}
	if len(p.Sizes) > MaxSizePresets {
		errs = append(errs, fmt.Errorf(pre+"sizes: at most %d", MaxSizePresets))
	}
	for i, n := range p.Sizes {
		p.Sizes[i] = strings.ToLower(strings.TrimSpace(n))
		if !ValidPresetName(p.Sizes[i]) {
			errs = append(errs, fmt.Errorf(pre+"sizes %q: a size preset's name", n))
		}
	}
	if p.Licenses != nil {
		if err := p.Licenses.Validate(pre); err != nil {
			errs = append(errs, err)
		}
	}
	if len(p.Registries) == 0 && !p.NoLatest && !p.Digest && p.MinInstances == 0 && !p.Verify && p.MaxCPU == 0 && p.MaxMemoryMB == 0 && p.MaxMemoryMaxMB == 0 && !p.Backups && !p.Replicas && p.Licenses == nil && len(p.NodePools) == 0 && p.Container.empty() && !p.Capacity && p.SecretScan == "" && len(p.Sizes) == 0 {
		errs = append(errs, errors.New(pre+"no rule: set at least one"))
	}
	return errors.Join(errs...)
}

// ValidatePolicies checks a project's list: each policy, and names once.
func ValidatePolicies(ps []Policy, envs []string) error { return validatePolicies(ps, envs, false) }

// ValidateGlobalPolicies checks the global list, where a policy may name
// the projects it covers.
func ValidateGlobalPolicies(ps []Policy) error { return validatePolicies(ps, nil, true) }

func validatePolicies(ps []Policy, envs []string, global bool) error {
	var errs []error
	for i := range ps {
		if err := ps[i].validate(envs, global); err != nil {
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
	var out, svPools []string
	if a.Source == nil && a.Image != "" {
		out = append(out, p.checkImage("", a.Image)...)
	}
	if p.SecretScan != "" && a.Source != nil && a.Source.FromApp == "" {
		if m := a.Source.SecretScanMode(); secretScanRank(m) < secretScanRank(p.SecretScan) {
			out = append(out, fmt.Sprintf("source.secret_scan is %s, at least %s", m, p.SecretScan))
		}
	}
	for _, sv := range a.Services {
		pre := "service " + sv.Name + ": "
		out = append(out, p.checkContainer(pre, sv.Container)...)
		for _, sc := range sv.Sidecars {
			out = append(out, p.checkContainer(pre+"sidecar "+sc.Name+": ", sc.Container)...)
			if sc.Image == "" {
				continue // the app's image, checked above
			}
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
		out = append(out, p.checkSizes(pre, sv.CPU, sv.MemoryMB, sv.MemoryMaxMB)...)
		if lim := sv.MemoryLimit(); p.MaxMemoryMaxMB > 0 && lim > p.MaxMemoryMaxMB {
			out = append(out, fmt.Sprintf(pre+"may use %d MB memory (memory_max_mb), at most %d", lim, p.MaxMemoryMaxMB))
		}
		if p.Backups && len(sv.Volumes) > 0 && a.Backup == nil {
			out = append(out, pre+"has volumes: set a backup schedule")
		}
		if len(p.NodePools) > 0 {
			for _, pool := range sv.Placement.pools() {
				svPools = append(svPools, pool)
				if !p.allowsPool(pool) {
					out = append(out, fmt.Sprintf(pre+"runs in node pool %s, allowed: %s", pool, strings.Join(p.NodePools, ", ")))
				}
			}
		}
	}
	if len(p.NodePools) > 0 && len(a.Services) > 0 {
		// Reported once: a pool a service runs in is named above.
		if pool := a.BatchPool(); !slices.Contains(svPools, pool) && !p.allowsPool(pool) {
			out = append(out, fmt.Sprintf("cron jobs, release command and one-off runs run in node pool %s (they follow the services only when all require the same pool), allowed: %s", pool, strings.Join(p.NodePools, ", ")))
		}
	}
	return out
}

// checkContainer: the container rules that need no image (non_root is
// checked with the image's config, NonRootTargets).
func (p *Policy) checkContainer(pre string, c *Container) []string {
	cp := p.Container
	if cp == nil {
		return nil
	}
	var out []string
	if cp.ReadOnly && (c == nil || !c.ReadOnly) {
		out = append(out, pre+"set container.read_only (a read-only root filesystem)")
	}
	if cp.NoNewPrivileges && !c.NNP() {
		out = append(out, pre+"set container.no_new_privileges")
	}
	if cp.CapDropAll && (c == nil || !slices.ContainsFunc(c.CapDrop, func(k string) bool { return strings.EqualFold(k, "ALL") })) {
		out = append(out, pre+`set container.cap_drop to ["ALL"]`)
	}
	return out
}

// NonRootTarget is one container a non_root rule looks at: the services'
// app tasks and the sidecars, each with its image ("" for an app that has
// none yet) and its container.user.
type NonRootTarget struct {
	Where string // "service web: " or "service web: sidecar log: "
	Image string
	User  string
}

// NonRootTargets lists a's containers that need their image's user to
// pass a non_root rule: those without a container.user.
func NonRootTargets(a *App) []NonRootTarget {
	var out []NonRootTarget
	for _, sv := range a.Services {
		pre := "service " + sv.Name + ": "
		if sv.Container == nil || sv.Container.User == "" {
			out = append(out, NonRootTarget{Where: pre, Image: a.Image})
		}
		for _, sc := range sv.Sidecars {
			if sc.Container != nil && sc.Container.User != "" {
				continue
			}
			img := sc.Image
			if img == "" {
				img = a.Image
			}
			out = append(out, NonRootTarget{Where: pre + "sidecar " + sc.Name + ": ", Image: img})
		}
	}
	return out
}

// RootUser: an image config's User means root ("" is Docker's default,
// root; "0", "root", "0:…", "root:…").
func RootUser(user string) bool {
	u, _, _ := strings.Cut(strings.TrimSpace(user), ":")
	return u == "" || u == "root" || u == "0"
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
	out = append(out, p.checkSizes("", d.CPU, d.MemoryMB, 0)...)
	if p.Backups && d.Backup == nil && !Kinds[d.Kind].NoBackup {
		out = append(out, "set a backup schedule")
	}
	if p.Replicas && !d.HA() && slices.Contains(ReplicaKinds, d.Kind) {
		out = append(out, "runs as one server: make it highly available (replicas)")
	}
	if len(p.NodePools) > 0 {
		for _, pool := range d.Placement.pools() {
			if !p.allowsPool(pool) {
				out = append(out, fmt.Sprintf("runs in node pool %s, allowed: %s", pool, strings.Join(p.NodePools, ", ")))
			}
		}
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
