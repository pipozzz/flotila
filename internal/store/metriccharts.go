package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Saved charts of an app's own metrics (server/appmetrics.go):
//
//	flotila/metric-charts/<app>   item "charts": []MetricChart
const metricChartsPrefix = "flotila/metric-charts/"

// MetricChartsMax is how many charts an app keeps.
const MetricChartsMax = 20

// MetricChart is one saved chart: a title and the query it draws.
type MetricChart struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Unit for the values: one of the history charts' units, or "".
	Unit  string          `json:"unit,omitempty"`
	Query app.MetricQuery `json:"query"`
	// Saved: when and by whom the list was last saved.
	Saved time.Time `json:"saved,omitzero"`
	By    string    `json:"by,omitempty"`
}

// MetricCharts returns an app's saved charts (none: an empty list).
func (s *Store) MetricCharts(appID string) ([]MetricChart, error) {
	v, _, err := s.c.Variables().Peek(metricChartsPrefix+appID, nil)
	if err != nil {
		return nil, err
	}
	out := []MetricChart{}
	if v == nil {
		return out, nil
	}
	if err := json.Unmarshal([]byte(v.Items["charts"]), &out); err != nil {
		return nil, fmt.Errorf("decode metric charts of %s: %w", appID, err)
	}
	return out, nil
}

// PutMetricCharts replaces an app's saved charts; none removes the record.
func (s *Store) PutMetricCharts(appID string, charts []MetricChart) error {
	if len(charts) == 0 {
		_, err := s.c.Variables().Delete(metricChartsPrefix+appID, nil)
		return err
	}
	b, err := json.Marshal(charts)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: metricChartsPrefix + appID, Items: api.VariableItems{"charts": string(b)}}, nil)
	return err
}
