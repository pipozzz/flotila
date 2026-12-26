package server

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/store"
)

// Security checklist per app (#678): GET /api/apps/{id}/security runs
// app.Security over the record with what the control plane knows about
// the image (its config's user, read with the stored credentials and
// cached, the last scan). The server only reports; the UI's one-click
// fixes are ordinary PATCHes, so approvals, freezes and policies apply.

// securityFacts gathers what the checks need beyond the record.
func (s *Server) securityFacts(ctx context.Context, a *app.App, set *store.ScanSettings) app.SecurityFacts {
	f := app.SecurityFacts{ScanEnabled: set != nil && set.Enabled}
	f.Output = &app.OutputFacts{Masking: true}
	if a.Project != "" {
		if p, err := s.store.GetProject(a.Project); err == nil {
			f.Output.Masking = p.Logs.MasksSecrets()
		}
	}
	if leaks, err := s.store.SecretLeaks(a.ID); err == nil {
		f.Output.Leaks = leaks
	}
	// a.Env and the services' env as read by store.Get (values stay here)
	f.EnvRead = true
	f.Credentials = a.UnnamedCredentials(s.secretNames(a.Project), app.FlatEnv(a.Env, a.ServiceEnv()))
	f.SecretScan = s.secretScanFacts(a)
	if a.Image == "" {
		return f
	}
	f.Provenance = s.provenanceFacts(a)
	if res, err := s.store.ScanResult(a.Image); err == nil && res != nil {
		f.Scan = &app.ScanFacts{Critical: res.Counts["CRITICAL"], High: res.Counts["HIGH"], Error: res.Error}
	}
	// The image's user matters only for a service without its own.
	need := false
	for _, sv := range a.Services {
		if sv.Container == nil || sv.Container.User == "" {
			need = true
		}
	}
	if !need {
		return f
	}
	cfg, err := s.inspectImage(ctx, a.ImageRef())
	switch {
	case errors.Is(err, registry.ErrNotFound):
		f.ImageError = "image not found in its registry"
	case err != nil:
		msg := err.Error()
		if len(msg) > 160 {
			msg = msg[:160] + "…"
		}
		f.ImageError = msg
	default:
		f.ImageRead, f.ImageUser = true, cfg.User
	}
	return f
}

func (s *Server) getAppSecurity(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	set, _ := s.store.ScanSettings()
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	writeJSON(w, app.Security(a, s.securityFacts(ctx, a, set)))
}

// securityRow is an app in the project summary.
type securityRow struct {
	App         string `json:"app"`
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Score       int    `json:"score"`
	Grade       string `json:"grade"`
	Pass        int    `json:"pass"`
	Warn        int    `json:"warn"`
	Fail        int    `json:"fail"`
	Fixes       int    `json:"fixes"`
	// Failing: titles of the failed checks (each once).
	Failing []string `json:"failing"`
}

func securityRowOf(sec app.AppSecurity) securityRow {
	row := securityRow{App: sec.App, Name: sec.Name, Environment: sec.Environment, Score: sec.Score, Grade: sec.Grade,
		Pass: sec.Pass, Warn: sec.Warn, Fail: sec.Fail, Fixes: sec.Fixes, Failing: []string{}}
	add := func(cs []app.SecurityCheck) {
		for _, c := range cs {
			if c.Status == app.SecFail && !slices.Contains(row.Failing, c.Title) {
				row.Failing = append(row.Failing, c.Title)
			}
		}
	}
	add(sec.Checks)
	for _, ss := range sec.Services {
		add(ss.Checks)
	}
	return row
}

// sortSecurityRows: the lowest score first, then by environment and name.
func sortSecurityRows(rows []securityRow) {
	slices.SortFunc(rows, func(a, b securityRow) int {
		return cmp.Or(cmp.Compare(a.Score, b.Score), cmp.Compare(a.Environment, b.Environment), cmp.Compare(a.Name, b.Name))
	})
}

// GET /api/projects/{project}/security[?environment=]: the project's apps
// sorted by score (lowest first) with the average.
func (s *Server) getProjectSecurity(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	apps, err := s.projectApps(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps = slices.DeleteFunc(apps, func(a *app.App) bool { return env != "" && a.Environment != env })
	set, _ := s.store.ScanSettings()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	rows := make([]securityRow, len(apps))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, a := range apps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rows[i] = securityRowOf(app.Security(a, s.securityFacts(ctx, a, set)))
		}()
	}
	wg.Wait()
	sortSecurityRows(rows)
	out := map[string]any{"project": project, "apps": rows}
	if env != "" {
		out["environment"] = env
	}
	if len(rows) > 0 {
		sum := 0
		for _, row := range rows {
			sum += row.Score
		}
		avg := (sum + len(rows)/2) / len(rows)
		out["score"], out["grade"] = avg, app.SecurityGrade(avg)
	}
	writeJSON(w, out)
}
