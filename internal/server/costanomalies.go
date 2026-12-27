package server

// Cost anomalies: the cost reports loop (costreports.go) also keeps each
// hourly sample per app and database for 16 days (store/costseries.go);
// once an hour it compares, per project and per app or database, the cost
// of the last 24 hours with the median of the 14 days of 24 hours before
// (app.DetectCostAnomalies) and keeps the findings in
// flotila/cost-anomalies, which the alert loop turns into cost_anomaly
// alerts (resolved once a run no longer finds them).

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// costAnomalyMax bounds the findings kept per project (the biggest
// increases; all projects' share one variable).
const costAnomalyMax = 5

// recordCostHour keeps a sample's apps and databases for the anomalies.
func (s *Server) recordCostHour(project string, rep *costReport, now time.Time) error {
	var samples []store.CostSample
	for _, it := range rep.Items {
		if it.Cost == nil {
			continue
		}
		samples = append(samples, store.CostSample{ID: it.ID, Kind: it.Kind, Env: it.Environment, Cost: it.Cost.Total, Instances: float64(it.Instances)})
	}
	return s.store.AddCostHour(project, now, samples)
}

// costAnomaliesOf judges a project's samples.
func (s *Server) costAnomaliesOf(p *app.Project, now time.Time, cur string, q *api.QueryOptions) (app.CostAnomalyReport, error) {
	hours, kinds, envs, err := s.store.CostHours(p.Name, now, q)
	if err != nil {
		return app.CostAnomalyReport{}, err
	}
	_, minDaily := p.CostAnomalySettings()
	rep := app.DetectCostAnomalies(hours, kinds, envs, minDaily, cur)
	if now.Sub(rep.At) > 3*costSampleEvery { // no samples lately (no prices): nothing to judge
		rep.Ready, rep.Anomalies = false, []app.CostAnomaly{}
	}
	return rep, nil
}

// costAnomaliesOnce judges every project, at most hourly (the cost
// reports loop, under its lease).
func (s *Server) costAnomaliesOnce(projects []*app.Project, now time.Time) {
	st, err := s.store.GetCostAnomalies()
	if err != nil || now.Sub(st.At) < costSampleEvery-5*time.Minute {
		return
	}
	cur := ""
	if pr, err := s.store.GetPricing(); err == nil {
		cur = pr.Currency
	}
	next := &store.CostAnomalyState{At: now, Currency: cur, Projects: map[string][]app.CostAnomaly{}}
	for _, p := range projects {
		if on, _ := p.CostAnomalySettings(); !on || p.IsArchived() {
			continue
		}
		rep, err := s.costAnomaliesOf(p, now, cur, nil)
		if err != nil {
			slog.Warn("cost anomalies", "project", p.Name, "err", err)
			if old, ok := st.Projects[p.Name]; ok {
				next.Projects[p.Name] = old // unknown this time: kept
			}
			continue
		}
		if len(rep.Anomalies) > 0 {
			next.Projects[p.Name] = rep.Anomalies[:min(costAnomalyMax, len(rep.Anomalies))]
		}
	}
	if err := s.store.PutCostAnomalies(next); err != nil {
		slog.Warn("cost anomalies", "err", err)
	}
	if err := s.store.PruneCostSeries(now); err != nil {
		slog.Warn("cost anomalies: prune", "err", err)
	}
}

// costAnomalyObservations are the last run's findings.
func (s *Server) costAnomalyObservations(now time.Time) ([]observation, error) {
	st, err := s.store.GetCostAnomalies()
	if err != nil {
		return nil, err
	}
	if !st.At.IsZero() && now.Sub(st.At) > 3*costSampleEvery {
		return nil, errors.New("cost anomalies: not judged for hours") // kept as they are, not resolved
	}
	var out []observation
	for project, as := range st.Projects {
		for _, a := range as {
			o := observation{kind: "cost_anomaly", target: "project:" + project, name: "project " + project, project: project, value: a.Factor}
			if a.ID != "" {
				parts := strings.Split(a.ID, app.Sep)
				o.target, o.env, o.ws = project+"/"+a.ID, a.Environment, parts[len(parts)-1]
				o.name = kindNoun(a.Kind) + " " + strings.Join(parts, "/")
			}
			d := "the cost of " + o.name + " in the last 24 hours is unusual: " + a.Detail
			o.detail = func(float64) string { return d }
			out = append(out, o)
		}
	}
	return out, nil
}

// GET /api/projects/{project}/cost-anomalies: the project's last 24 hours
// against the 14 days before, judged now from the stored samples.
func (s *Server) getCostAnomalies(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	cur := ""
	if pr, err := s.store.GetPricing(); err == nil {
		cur = pr.Currency
	}
	rep, err := s.costAnomaliesOf(p, time.Now().UTC(), cur, store.Stale)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	on, minDaily := p.CostAnomalySettings()
	if !on {
		rep.Anomalies = []app.CostAnomaly{}
	}
	writeJSON(w, map[string]any{"enabled": on, "min_daily": minDaily, "factor": app.CostAnomalyFactor, "baseline_days": app.CostAnomalyDays,
		"min_days": app.CostAnomalyMinDays, "currency": cur, "report": rep})
}
