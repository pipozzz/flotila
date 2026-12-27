package store

// Cost anomalies (server/costanomalies.go): the cost reports loop's hourly
// samples kept per UTC day, each app's and database's monthly cost rate and
// instances per hour, for the last CostSeriesDays days; and the findings
// of the loop's last run, which the alert loop reads.
//
//	flotila/cost-series/<project>/<YYYY-MM-DD>   item "day": CostDay
//	flotila/cost-anomalies                       item "state": CostAnomalyState

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const (
	costSeriesPrefix = "flotila/cost-series/"
	costAnomalyPath  = "flotila/cost-anomalies"
	// CostSeriesDays: days kept (the baseline, the last 24 h and a day
	// more, since those cross UTC days).
	CostSeriesDays = app.CostAnomalyDays + 2
)

// CostDay is one project's UTC day: the hours sampled and per app or
// database its values at each of them (aligned with Hours; 0: absent).
type CostDay struct {
	Day   string                  `json:"day"`
	Hours []int                   `json:"h"`
	Items map[string]*CostDayItem `json:"items"`
}

// CostDayItem is an app or database in a day. Short keys: a day has one
// per app.
type CostDayItem struct {
	Kind string    `json:"k"`
	Env  string    `json:"e"`
	Cost []float64 `json:"c"` // monthly rate
	N    []float64 `json:"n"` // instances
}

// CostSample is an app or database in an hourly sample.
type CostSample struct {
	ID, Kind, Env   string
	Cost, Instances float64
}

func costDayPath(project string, t time.Time) string {
	return costSeriesPrefix + project + "/" + t.UTC().Format("2006-01-02")
}

func (s *Store) getCostDay(project string, t time.Time, q *api.QueryOptions) (*CostDay, error) {
	v, _, err := s.c.Variables().Peek(costDayPath(project, t), q)
	if err != nil || v == nil {
		return nil, err
	}
	d := &CostDay{}
	if err := json.Unmarshal([]byte(v.Items["day"]), d); err != nil {
		return nil, err
	}
	for _, it := range d.Items {
		it.Kind = app.AddonKind(it.Kind)
	}
	return d, nil
}

// AddCostHour records a sample at its hour (a second sample in the same
// hour replaces the first).
func (s *Store) AddCostHour(project string, at time.Time, samples []CostSample) error {
	at = at.UTC()
	d, err := s.getCostDay(project, at, nil)
	if err != nil {
		return err
	}
	if d == nil {
		d = &CostDay{Day: at.Format("2006-01-02")}
	}
	if d.Items == nil {
		d.Items = map[string]*CostDayItem{}
	}
	i := slices.Index(d.Hours, at.Hour())
	if i < 0 {
		d.Hours = append(d.Hours, at.Hour())
		i = len(d.Hours) - 1
		for _, it := range d.Items {
			it.Cost, it.N = append(it.Cost, 0), append(it.N, 0)
		}
	} else {
		for _, it := range d.Items {
			it.Cost[i], it.N[i] = 0, 0
		}
	}
	for _, sm := range samples {
		it := d.Items[sm.ID]
		if it == nil {
			it = &CostDayItem{Cost: make([]float64, len(d.Hours)), N: make([]float64, len(d.Hours))}
			d.Items[sm.ID] = it
		}
		it.Kind, it.Env = sm.Kind, sm.Env
		it.Cost[i], it.N[i] = math.Round(sm.Cost*100)/100, sm.Instances
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if len(b) > CostRecordMax {
		return fmt.Errorf("the cost series of %s for %s takes %d KiB, more than a variable holds (%d apps and databases)", project, d.Day, len(b)>>10, len(d.Items))
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: costDayPath(project, at), Items: api.VariableItems{"day": string(b)}}, nil)
	return err
}

// CostHours reads a project's samples of the last CostSeriesDays days up
// to now, with each item's kind and environment (q: Stale for the API).
func (s *Store) CostHours(project string, now time.Time, q *api.QueryOptions) (hours []app.CostHour, kinds, envs map[string]string, err error) {
	kinds, envs = map[string]string{}, map[string]string{}
	now = now.UTC()
	for back := CostSeriesDays - 1; back >= 0; back-- {
		t := now.AddDate(0, 0, -back)
		d, err := s.getCostDay(project, t, q)
		if err != nil {
			return nil, nil, nil, err
		}
		if d == nil {
			continue
		}
		start, _ := time.Parse("2006-01-02", d.Day)
		for i, h := range d.Hours {
			ch := app.CostHour{At: start.Add(time.Duration(h) * time.Hour), Items: map[string]app.CostHourItem{}}
			for id, it := range d.Items {
				if i < len(it.Cost) && i < len(it.N) && (it.Cost[i] != 0 || it.N[i] != 0) {
					ch.Items[id] = app.CostHourItem{Cost: it.Cost[i], Instances: it.N[i]}
				}
			}
			hours = append(hours, ch)
		}
		for id, it := range d.Items {
			kinds[id], envs[id] = it.Kind, it.Env
		}
	}
	return hours, kinds, envs, nil
}

// PruneCostSeries removes days older than CostSeriesDays (of deleted
// projects too).
func (s *Store) PruneCostSeries(now time.Time) error {
	metas, _, err := s.c.Variables().PrefixList(costSeriesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return err
	}
	cutoff := now.UTC().AddDate(0, 0, -CostSeriesDays).Format("2006-01-02")
	for _, m := range metas {
		i := strings.LastIndex(m.Path, "/")
		if day := m.Path[i+1:]; day <= cutoff {
			_, _ = s.c.Variables().Delete(m.Path, nil)
		}
	}
	return nil
}

// CostAnomalyState is the loop's last run: the findings per project.
type CostAnomalyState struct {
	At       time.Time                    `json:"at"`
	Currency string                       `json:"currency,omitempty"`
	Projects map[string][]app.CostAnomaly `json:"projects,omitempty"`
}

// GetCostAnomalies reads the last run's findings (none: empty).
func (s *Store) GetCostAnomalies() (*CostAnomalyState, error) {
	v, _, err := s.c.Variables().Peek(costAnomalyPath, Stale)
	if err != nil {
		return nil, err
	}
	st := &CostAnomalyState{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), st)
	}
	for _, as := range st.Projects {
		for i := range as {
			as[i].Kind = app.AddonKind(as[i].Kind)
		}
	}
	return st, nil
}

// PutCostAnomalies writes the findings (the cost reports loop only).
func (s *Store) PutCostAnomalies(st *CostAnomalyState) error {
	b, _ := json.Marshal(st)
	if len(b) > CostRecordMax {
		return fmt.Errorf("the cost anomalies of %d projects take %d KiB, more than a variable holds", len(st.Projects), len(b)>>10)
	}
	_, _, err := s.c.Variables().Create(&api.Variable{Path: costAnomalyPath, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}
