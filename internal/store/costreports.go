package store

// Monthly cost reports (server/costreports.go): hourly samples of a
// project's cost estimate summed per month, one variable per project and
// month, kept 24 months.
//
//	flotila/cost-reports/<project>/<YYYY-MM>   item "report": CostRecord
//	flotila/cost-report-lease                  the sampling loop's lease

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const (
	costReportPrefix = "flotila/cost-reports/"
	costReportLease  = "flotila/cost-report-lease"
	// CostRecordMax is the most a record may take (a variable holds at
	// most 64 KiB, the path and the encoding take some).
	CostRecordMax = 60 << 10
	// CostReportMonths is how many months are kept per project.
	CostReportMonths = 24
)

// CostRecord is one project's month: sums over its samples, each sample
// the estimate of that moment (what is reserved and used, at the prices
// then). Averages are the sums divided by the samples.
type CostRecord struct {
	Project string    `json:"project"`
	Month   string    `json:"month"` // YYYY-MM (UTC)
	First   time.Time `json:"first"` // first sample
	Last    time.Time `json:"last"`  // latest sample
	// Samples: with prices (a sample without them is not taken); Used:
	// those of them with the metrics.
	Samples int  `json:"samples"`
	Used    int  `json:"used_samples"`
	Final   bool `json:"final,omitempty"` // the month is over
	// Pricing: the latest sample's prices; PricingChanged: they changed
	// during the month (each sample was priced at its own).
	Pricing        *app.Pricing `json:"pricing,omitempty"`
	PricingChanged bool         `json:"pricing_changed,omitempty"`
	Budget         *app.Budget  `json:"budget,omitempty"` // the project's at the latest sample
	// The monthly forecast at the first sample (what the budget alerts
	// compared then): reserved, and used when the metrics were there.
	StartReserved float64  `json:"start_reserved"`
	StartUsed     *float64 `json:"start_used,omitempty"`
	// StartEnvs: the same per environment (reserved; used).
	StartEnvs map[string][2]*float64 `json:"start_envs,omitempty"`
	Items     []CostRecordItem       `json:"items"`
	Delivered bool                   `json:"delivered,omitempty"` // sent to the digest's channels
}

// CostRecordItem is one app or database: sums over the samples (absent
// from a sample: nothing added). Short keys: a record has one per app.
type CostRecordItem struct {
	ID        string   `json:"id"`
	Kind      string   `json:"k"` // app | addon
	Env       string   `json:"e"`
	Instances float64  `json:"n"`
	CPU       float64  `json:"c"` // MHz reserved
	MemoryMB  float64  `json:"m"`
	Volumes   float64  `json:"v"`
	Cost      app.Cost `json:"rc"` // monthly rates at the sample's prices
	UsedCPU   float64  `json:"uc"`
	UsedMB    float64  `json:"um"`
	UsedCost  app.Cost `json:"ur"`
}

// CostMonth is the UTC month of t as YYYY-MM.
func CostMonth(t time.Time) string { return t.UTC().Format("2006-01") }

func costReportPath(project, month string) string { return costReportPrefix + project + "/" + month }

// GetCostRecord reads a project's month (ErrNotFound: none).
func (s *Store) GetCostRecord(project, month string) (*CostRecord, error) {
	v, _, err := s.c.Variables().Peek(costReportPath(project, month), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	r := &CostRecord{}
	if err := json.Unmarshal([]byte(v.Items["report"]), r); err != nil {
		return nil, err
	}
	for i := range r.Items {
		r.Items[i].Kind = app.AddonKind(r.Items[i].Kind)
	}
	return r, nil
}

// PutCostRecord stores a project's month.
func (s *Store) PutCostRecord(r *CostRecord) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(b) > CostRecordMax {
		return fmt.Errorf("the cost report of %s for %s takes %d KiB, more than a variable holds (%d apps and databases)", r.Project, r.Month, len(b)>>10, len(r.Items))
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: costReportPath(r.Project, r.Month), Items: api.VariableItems{"report": string(b)}}, nil)
	return err
}

// DeleteCostRecord removes a project's month.
func (s *Store) DeleteCostRecord(project, month string) {
	_, _ = s.c.Variables().Delete(costReportPath(project, month), nil)
}

// ListCostMonths lists the months with a record per project, newest first.
func (s *Store) ListCostMonths() (map[string][]string, error) {
	metas, _, err := s.c.Variables().PrefixList(costReportPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, m := range metas {
		project, month, ok := strings.Cut(strings.TrimPrefix(m.Path, costReportPrefix), "/")
		if !ok || strings.Contains(month, "/") {
			continue
		}
		out[project] = append(out[project], month)
	}
	for _, ms := range out {
		sort.Sort(sort.Reverse(sort.StringSlice(ms)))
	}
	return out, nil
}

func (s *Store) TakeCostReportLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(costReportLease, holder, now, until)
}
