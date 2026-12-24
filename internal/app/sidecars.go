package app

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Sidecar is an extra task in a service's task group (Nomad lifecycle
// hooks): a helper running next to the app (a proxy, a log shipper, a
// metrics exporter), an init task that must finish before the app starts
// (migrations, fetching a file into /alloc), or a task run after the app
// stops. Every task of an instance shares its network namespace (localhost)
// and the alloc directory /alloc.
type Sidecar struct {
	// Name is the task's name in the group: lowercase letters, digits and
	// single dashes, at most 20 characters; not "app" (the main task) or
	// "depends-on" (the depends_on waiter) or "flotila-seed" (fills volumes).
	Name string `json:"name"`
	// Image is the task's image; empty: the app's image (App.ImageRef:
	// the verified digest when signatures pin it), pulled with the same
	// registry credentials as the app task (#674).
	Image string `json:"image,omitempty"`
	// Command replaces the image's CMD (the entrypoint stays), like a
	// service's command. Empty: the image's own.
	Command []string `json:"command,omitempty"`
	// Entrypoint replaces the image's ENTRYPOINT (and drops its CMD);
	// nil = the image's.
	Entrypoint []string `json:"entrypoint,omitempty"`
	// Lifecycle: sidecar (default; starts before the app and runs next to
	// it), init (runs to completion before the app starts; must exit 0) or
	// post_stop (runs after the app stopped).
	Lifecycle string `json:"lifecycle,omitempty"`
	// Env is the task's own env, stored in the app record like the rest of
	// the spec (not a secret). With InheritEnv the task also gets the
	// service's env (the app's env, env groups and database links); a key
	// set in both takes the inherited value. Unset: true for a task in the
	// app's image (no Image), false otherwise (InheritsEnv).
	Env        map[string]string `json:"env,omitempty"`
	InheritEnv *bool             `json:"inherit_env,omitempty"`
	CPU        int               `json:"cpu,omitempty"`
	MemoryMB   int               `json:"memory_mb,omitempty"`
	// Container: the task's Docker options, like a service's (container.go).
	Container *Container `json:"container,omitempty"`
}

// Sidecar lifecycles.
const (
	LifecycleSidecar  = "sidecar"
	LifecycleInit     = "init"
	LifecyclePostStop = "post_stop"
)

// Lifecycles lists the valid lifecycles.
var Lifecycles = []string{LifecycleSidecar, LifecycleInit, LifecyclePostStop}

// Limits and defaults of sidecars.
const (
	MaxSidecars             = 5
	MaxSidecarNameLen       = 20
	MaxSidecarEnv           = 50
	DefaultSidecarCPU       = 100 // MHz
	DefaultSidecarMemoryMB  = 128
	maxVariablePathLen      = 128 // Nomad variable paths
	sidecarEnvValueMaxBytes = 4096
)

// MainTask is the task running the app's image in each service's group.
const MainTask = "app"

// ReservedTaskNames are task names flotila uses in a service's group (the
// main task, the depends_on waiter of render/depends.go).
var ReservedTaskNames = []string{MainTask, "depends-on", SeedTask}

var imageRefRe = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._/:@+-]{0,254}$`)

// LifecycleOf is the sidecar's lifecycle with the default filled in.
func (sc *Sidecar) LifecycleOf() string {
	if sc.Lifecycle == "" {
		return LifecycleSidecar
	}
	return sc.Lifecycle
}

// InheritsEnv reports whether the task gets the service's env: inherit_env
// when set, else whether it runs the app's image.
func (sc *Sidecar) InheritsEnv() bool {
	if sc.InheritEnv != nil {
		return *sc.InheritEnv
	}
	return sc.Image == ""
}

// AppImage reports whether the task runs the app's image (no own image).
func (sc *Sidecar) AppImage() bool { return sc.Image == "" }

// SidecarImage is the image the sidecar runs: its own, or the app's.
func (a *App) SidecarImage(sc *Sidecar) string {
	if sc.Image == "" {
		return a.ImageRef()
	}
	return sc.Image
}

// Sidecar returns the service's sidecar of that name.
func (sv *Service) Sidecar(name string) *Sidecar {
	for i := range sv.Sidecars {
		if sv.Sidecars[i].Name == name {
			return &sv.Sidecars[i]
		}
	}
	return nil
}

// HasTask reports whether the service's group has a task of that name the
// user can read logs of or exec into: the main task or a sidecar.
func (sv *Service) HasTask(name string) bool {
	return name == MainTask || sv.Sidecar(name) != nil
}

// TaskService is the service whose group has the task ("" when none): the
// first service for the main task.
func (a *App) TaskService(task string) string {
	for _, sv := range a.Services {
		if sv.HasTask(task) {
			return sv.Name
		}
	}
	return ""
}

func (sv *Service) defaultSidecars() {
	for i := range sv.Sidecars {
		sc := &sv.Sidecars[i]
		if sc.CPU == 0 {
			sc.CPU = DefaultSidecarCPU
		}
		if sc.MemoryMB == 0 {
			sc.MemoryMB = DefaultSidecarMemoryMB
		}
		if sc.Lifecycle == LifecycleSidecar {
			sc.Lifecycle = "" // the default
		}
	}
}

// GroupCPU and GroupMemoryMB are what one instance of the service
// reserves with its sidecars, the way Nomad sizes an allocation: running
// sidecars add to the app task, while init and post_stop tasks run before
// or after it and only count when they need more than it.
func (sv *Service) GroupCPU() int {
	return sv.groupSize(sv.CPU, func(sc *Sidecar) int { return sc.CPU })
}

// GroupMemoryMB: see GroupCPU (reservations; memory_max_mb is not reserved).
func (sv *Service) GroupMemoryMB() int {
	return sv.groupSize(sv.MemoryMB, func(sc *Sidecar) int { return sc.MemoryMB })
}

func (sv *Service) groupSize(main int, of func(*Sidecar) int) int {
	side, init, post := 0, 0, 0
	for i := range sv.Sidecars {
		sc := &sv.Sidecars[i]
		switch sc.LifecycleOf() {
		case LifecycleInit:
			init += of(sc)
		case LifecyclePostStop:
			post += of(sc)
		default:
			side += of(sc)
		}
	}
	return side + max(main, init, post)
}

func (sv *Service) validateSidecars(pre, appID string) []error {
	if len(sv.Sidecars) == 0 {
		return nil
	}
	var errs []error
	if len(sv.Sidecars) > MaxSidecars {
		errs = append(errs, fmt.Errorf(pre+"sidecars: at most %d", MaxSidecars))
	}
	seen := map[string]bool{}
	for _, sc := range sv.Sidecars {
		p := pre + "sidecar " + sc.Name + ": "
		switch {
		case !segRe.MatchString(sc.Name) || len(sc.Name) > MaxSidecarNameLen:
			errs = append(errs, fmt.Errorf(pre+"sidecar name %q: lowercase letters, digits and single dashes, at most %d characters", sc.Name, MaxSidecarNameLen))
		case slices.Contains(ReservedTaskNames, sc.Name):
			errs = append(errs, fmt.Errorf(pre+"sidecar name %q is reserved (%s)", sc.Name, strings.Join(ReservedTaskNames, ", ")))
		case seen[sc.Name]:
			errs = append(errs, fmt.Errorf(pre+"sidecar %q twice", sc.Name))
		case len("nomad/jobs/"+appID+"/"+sv.Name+"/"+sc.Name) > maxVariablePathLen:
			errs = append(errs, errors.New(p+"the app's ID, the service's and the sidecar's names are too long together: shorten one"))
		}
		seen[sc.Name] = true
		if sc.Image != "" && !imageRefRe.MatchString(sc.Image) {
			errs = append(errs, errors.New(p+"image: a reference like busybox:1.37 or ghcr.io/org/tool:1.2, or empty for the app's image"))
		}
		if !slices.Contains(Lifecycles, sc.LifecycleOf()) {
			errs = append(errs, fmt.Errorf(p+"lifecycle must be one of %s", strings.Join(Lifecycles, ", ")))
		}
		if len(sc.Command) > 64 {
			errs = append(errs, errors.New(p+"command: at most 64 arguments"))
		}
		for _, c := range sc.Command {
			if strings.ContainsRune(c, 0) || len(c) > 4096 {
				errs = append(errs, errors.New(p+"invalid command"))
				break
			}
		}
		if err := validEntrypoint(sc.Entrypoint); err != nil {
			errs = append(errs, errors.New(p+err.Error()))
		}
		if len(sc.Env) > MaxSidecarEnv {
			errs = append(errs, fmt.Errorf(p+"env: at most %d variables", MaxSidecarEnv))
		}
		for _, k := range slices.Sorted(maps.Keys(sc.Env)) {
			v := sc.Env[k]
			if !ValidEnvName(k) {
				errs = append(errs, fmt.Errorf(p+"invalid env name %q", k))
			} else if strings.ContainsRune(v, 0) || len(v) > sidecarEnvValueMaxBytes {
				errs = append(errs, fmt.Errorf(p+"env %s: at most %d bytes, no NUL", k, sidecarEnvValueMaxBytes))
			}
		}
		errs = append(errs, sc.Container.validate(p)...)
		if sc.MemoryMB < 16 || sc.CPU < 10 {
			errs = append(errs, errors.New(p+"memory_mb >= 16 and cpu >= 10"))
		}
	}
	return errs
}
