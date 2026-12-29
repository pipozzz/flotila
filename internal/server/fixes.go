package server

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// Quick fixes: a change that Diagnose and the to-do list offer as one
// button. The caller sends it to the app's own route (PATCH or undo), so
// roles, approvals, freezes, quotas and policies apply like to any save.

// quickFix is one offered change of App.
type quickFix struct {
	App    string         `json:"app"`
	Label  string         `json:"label"`           // the button: "Raise memory to 384 MB"
	Action string         `json:"action"`          // patch | undo
	Patch  map[string]any `json:"patch,omitempty"` // PATCH /api/apps/{app}
}

func servicesFix(a *app.App, label string, svcs map[string]any) *quickFix {
	return &quickFix{App: a.ID, Label: label, Action: "patch", Patch: map[string]any{"services": svcs}}
}

// stepUp is half as much again, rounded up to a multiple of step.
func stepUp(v, step int) int { return (v*3/2 + step - 1) / step * step }

// raiseBounds adds to a service's patch the auto_size bounds that its new
// cpu and memory_mb pass.
func raiseBounds(z *app.AutoSize, patch map[string]any) map[string]any {
	if z == nil {
		return patch
	}
	up := map[string]any{}
	if v, _ := patch["memory_mb"].(int); z.MaxMemoryMB > 0 && v > z.MaxMemoryMB {
		up["max_memory_mb"] = v
	}
	if v, _ := patch["cpu"].(int); z.MaxCPU > 0 && v > z.MaxCPU {
		up["max_cpu"] = v
	}
	if len(up) > 0 {
		patch["auto_size"] = up
	}
	return patch
}

// memoryFix raises the memory of the named services by half: the limit of
// a service that bursts, else the reservation. nil when there is nothing
// to raise.
func memoryFix(a *app.App, names []string) *quickFix {
	svcs, what := map[string]any{}, []string{}
	for _, g := range names {
		sv := a.Service(g)
		if sv == nil {
			continue
		}
		key, have := "memory_mb", cmp.Or(sv.MemoryMB, app.DefaultMemoryMB)
		if sv.Bursts() {
			key, have = "memory_max_mb", sv.MemoryMaxMB
		}
		to := min(stepUp(have, 64), app.MemoryMaxLimitMB)
		if to <= have {
			continue
		}
		svcs[g] = raiseBounds(sv.AutoSize, map[string]any{key: to})
		what = append(what, fmt.Sprintf("%s to %d MB", g, to))
	}
	if len(svcs) == 0 {
		return nil
	}
	return servicesFix(a, "Raise the memory of "+strings.Join(what, ", "), svcs)
}

// cpuFix raises the CPU of the named services by half.
func cpuFix(a *app.App, names []string) *quickFix {
	svcs, what := map[string]any{}, []string{}
	for _, g := range names {
		sv := a.Service(g)
		if sv == nil {
			continue
		}
		to := stepUp(cmp.Or(sv.CPU, app.DefaultCPU), 50)
		svcs[g] = raiseBounds(sv.AutoSize, map[string]any{"cpu": to})
		what = append(what, fmt.Sprintf("%s to %d MHz", g, to))
	}
	if len(svcs) == 0 {
		return nil
	}
	return servicesFix(a, "Raise the CPU of "+strings.Join(what, ", "), svcs)
}

// portFix: the image exposes exactly one TCP port and the service, whose
// health check fails, uses another.
func portFix(a *app.App, service string, exposed []string) *quickFix {
	sv := a.Service(service)
	if sv == nil || sv.Port <= 0 {
		return nil
	}
	port := 0
	for _, p := range exposed {
		n, proto, _ := strings.Cut(p, "/")
		if proto != "" && proto != "tcp" {
			continue
		}
		v, err := strconv.Atoi(n)
		if err != nil || port != 0 { // more than one: no guess
			return nil
		}
		port = v
	}
	if port == 0 || port == sv.Port {
		return nil
	}
	return servicesFix(a, fmt.Sprintf("Set the port of %s to %d (the image listens there)", service, port), map[string]any{service: map[string]any{"port": port}})
}

// imagePortFix reads the image of an unhealthy service for portFix.
func (e *diagEnv) imagePortFix(ctx context.Context, service string) *quickFix {
	sv := e.a.Service(service)
	if sv == nil || sv.Port <= 0 {
		return nil
	}
	if e.a.Image == "" {
		return nil
	}
	cfg, err := e.s.inspectImage(ctx, e.a.Image)
	if err != nil {
		return nil
	}
	return portFix(e.a, service, cfg.ExposedPorts)
}

// undoFix: the last change can be undone.
func (e *diagEnv) undoFix() *quickFix {
	if _, p, ok := e.s.loadUndo(httptest.NewRecorder(), e.a.ID); !ok || !p.Available {
		return nil
	}
	return &quickFix{App: e.a.ID, Label: "Undo the last change", Action: "undo"}
}

// overUse: the services at or above limit, sorted.
func overUse(m map[string]float64, limit float64) []string {
	var out []string
	for _, g := range slices.Sorted(maps.Keys(m)) {
		if m[g] >= limit {
			out = append(out, g)
		}
	}
	return out
}
