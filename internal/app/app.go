// Package app defines the platform's App model.
package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var nameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}[a-z0-9]$`)
var repoRe = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~%+-]+)+/?$`)
var refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
var pathRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`)

// App is the desired state of one deployed application.
type App struct {
	Name string `json:"name"`
	// Image is either set by the user, or, for apps with Source, set by the
	// platform to the last successful build.
	Image  string     `json:"image"`
	Source *GitSource `json:"source,omitempty"`
	// Build is the last build the reconciler acted on. A rollback changes
	// Image but not Build, so the reconciler does not undo it.
	Build    string   `json:"build,omitempty"`
	Port     int      `json:"port"`              // container port serving HTTP
	Domains  []string `json:"domains,omitempty"` // public hostnames routed by the edge
	Count    int      `json:"count,omitempty"`   // instances; default 2 (HA)
	CPU      int      `json:"cpu,omitempty"`     // MHz
	MemoryMB int      `json:"memory_mb,omitempty"`
	Health   string   `json:"health_path,omitempty"`
	// Env is stored in the Nomad variable nomad/jobs/<name>, never in the job spec.
	Env        map[string]string `json:"env,omitempty"`
	EnvVersion uint64            `json:"-"` // modify index of the env variable
	Backup     *Backup           `json:"backup,omitempty"`
	// Databases are injected as connection URLs (env) into every instance.
	Databases []DBLink `json:"databases,omitempty"`
	// Volumes are persistent directories. They pin the app to one node and
	// to a single instance (one writer), like a database.
	Volumes []Volume `json:"volumes,omitempty"`
	// Project groups apps and databases; users can be limited to projects.
	Project string `json:"project,omitempty"`
}

// GitSource builds the app's image from a git repository with BuildKit.
type GitSource struct {
	Repo       string `json:"repo"`                 // https URL
	Ref        string `json:"ref,omitempty"`        // branch, tag or commit; default "main"
	Dockerfile string `json:"dockerfile,omitempty"` // path in the context; default "Dockerfile"
	Context    string `json:"context,omitempty"`    // subdirectory; default repo root
	// Token for private repos. Write-only: stored in the build job's variable.
	Token string `json:"token,omitempty"`
}

// BuildContext is the BuildKit git context: <repo>#<ref>[:<subdir>].
func (g *GitSource) BuildContext(ref string) string {
	// BuildKit only treats the context as git when the URL ends in .git;
	// otherwise it downloads the URL as a plain HTTP context.
	repo := strings.TrimSuffix(g.Repo, "/")
	if !strings.HasSuffix(repo, ".git") {
		repo += ".git"
	}
	c := repo + "#" + ref
	if g.Context != "" && g.Context != "." {
		c += ":" + strings.Trim(g.Context, "/")
	}
	return c
}

// Volume is a persistent directory mounted into the app's container.
type Volume struct {
	Name string `json:"name"`          // lowercase, unique per app
	Path string `json:"path"`          // absolute path in the container
	UID  int    `json:"uid,omitempty"` // owner of the directory (default root); for images running as non-root
}

var volNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// VolumeName is the dynamic host volume behind an app volume. "." cannot
// appear in app names, so two apps never share a volume name.
func (a *App) VolumeName(vol string) string { return a.Name + "." + vol + "-data" }

// HostPathRe keeps a volume source a plain path: it ends up in a docker
// volume spec, where ":" would add mount options.
var HostPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)

// Backup configures a periodic backup job for the app.
type Backup struct {
	Kind      string `json:"kind"`                 // "postgres" | "volume" (mysql: v1)
	Schedule  string `json:"schedule"`             // cron, e.g. "0 3 * * *"
	Source    string `json:"source"`               // DSN for databases, host path for volume
	KeepDaily int    `json:"keep_daily,omitempty"` // restic retention
}

// Defaults fills unset fields with HA-friendly defaults.
func (a *App) Defaults() {
	if a.Count == 0 {
		a.Count = 2
		if len(a.Volumes) > 0 {
			a.Count = 1
		}
	}
	if a.CPU == 0 {
		a.CPU = 200
	}
	if a.MemoryMB == 0 {
		a.MemoryMB = 256
	}
	if a.Health == "" {
		a.Health = "/"
	}
	if g := a.Source; g != nil {
		if g.Ref == "" {
			g.Ref = "main"
		}
		if g.Dockerfile == "" {
			g.Dockerfile = "Dockerfile"
		}
	}
	if a.Backup != nil && a.Backup.KeepDaily == 0 {
		a.Backup.KeepDaily = 14
	}
}

// Validate checks the app is deployable.
func (a *App) Validate() error {
	var errs []error
	if err := ValidName(a.Name); err != nil {
		errs = append(errs, err)
	}
	seen := map[string]bool{}
	for _, l := range a.Databases {
		if !ValidEnvName(l.Env) {
			errs = append(errs, fmt.Errorf("invalid env name %q for database %q", l.Env, l.DB))
		}
		if seen[l.Env] {
			errs = append(errs, fmt.Errorf("env %q linked twice", l.Env))
		}
		if _, ok := a.Env[l.Env]; ok {
			errs = append(errs, fmt.Errorf("env %q is both set and linked to database %q", l.Env, l.DB))
		}
		seen[l.Env] = true
	}
	if a.Image == "" && a.Source == nil {
		errs = append(errs, errors.New("image or source is required"))
	}
	if g := a.Source; g != nil {
		if !repoRe.MatchString(g.Repo) {
			errs = append(errs, errors.New("source.repo must be a plain https git URL (no credentials; use token)"))
		}
		if !refRe.MatchString(g.Ref) || strings.Contains(g.Ref, "..") {
			errs = append(errs, fmt.Errorf("invalid source.ref %q", g.Ref))
		}
		for _, p := range []string{g.Dockerfile, g.Context} {
			if p != "" && (!pathRe.MatchString(p) || strings.Contains(p, "..")) {
				errs = append(errs, fmt.Errorf("invalid path %q", p))
			}
		}
	}
	if a.Port < 1 || a.Port > 65535 {
		errs = append(errs, errors.New("port must be 1-65535"))
	}
	for _, d := range a.Domains {
		if !domainRe.MatchString(d) {
			errs = append(errs, fmt.Errorf("invalid domain %q", d))
		}
	}
	if a.Count < 1 {
		errs = append(errs, errors.New("count must be >= 1"))
	}
	seenVol := map[string]bool{}
	for _, v := range a.Volumes {
		switch {
		case !volNameRe.MatchString(v.Name):
			errs = append(errs, fmt.Errorf("volume name %q: lowercase letters, digits and dashes", v.Name))
		case !HostPathRe.MatchString(v.Path):
			errs = append(errs, fmt.Errorf("volume %s: path must be absolute, e.g. /data", v.Name))
		case seenVol[v.Name] || seenVol[v.Path]:
			errs = append(errs, fmt.Errorf("volume %s: duplicate name or path", v.Name))
		case v.UID < 0 || v.UID > 65535:
			errs = append(errs, fmt.Errorf("volume %s: uid must be 0-65535", v.Name))
		}
		seenVol[v.Name], seenVol[v.Path] = true, true
	}
	if len(a.Volumes) > 0 && a.Count != 1 {
		errs = append(errs, errors.New("an app with volumes runs as one instance (the data lives on one node, one writer): set instances to 1"))
	}
	if b := a.Backup; b != nil {
		switch b.Kind {
		case "postgres", "volume":
		default:
			errs = append(errs, fmt.Errorf("backup kind %q unsupported", b.Kind))
		}
		if b.Schedule == "" || b.Source == "" {
			errs = append(errs, errors.New("backup needs schedule and source"))
		}
		if b.Kind == "volume" && !HostPathRe.MatchString(b.Source) {
			errs = append(errs, errors.New("backup source must be an absolute host path (letters, digits, . _ - /)"))
		}
	}
	return errors.Join(errs...)
}
