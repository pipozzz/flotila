package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Project dashboards (server/dashboards.go): a grid of panels, each a view
// the project already has (an app's or database's metrics history, a saved
// chart of an app's own metrics, node metrics, an uptime check, a
// service's SLO, a count of log lines, live usage). A panel names what it
// shows by environment and name inside the dashboard's project, never by a
// query: the server builds every query from the names, the same way the
// feature's own endpoint does.

// Dashboard limits.
const (
	DashboardsMax    = 20 // per project
	DashboardPanels  = 50 // per dashboard
	DashboardSpecMax = 64 << 10
	DashboardCols    = 12 // grid columns
	DashboardRowsMax = 400
	DashboardPanelH  = 12 // tallest panel, in rows
)

// DashboardRanges are the time ranges a dashboard shows (the metrics
// history's).
var DashboardRanges = []string{"1h", "6h", "24h", "7d", "15d"}

// Panel kinds.
const (
	PanelAppMetric    = "app_metric"    // Chart of an app's metrics history (Service: its series only)
	PanelDBMetric     = "db_metric"     // Chart of a database's metrics history
	PanelCustomMetric = "custom_metric" // saved chart (Chart = its ID) of an app's own metrics
	PanelNodeMetric   = "node_metric"   // Chart of the cluster's metrics (admins only)
	PanelCheck        = "check"         // uptime check Check of the project
	PanelSLO          = "slo"           // a web service's objectives
	PanelLogCount     = "log_count"     // lines of a shared saved search or of Log's filters over time
	PanelUsage        = "usage"         // live usage of the project (Environment: of one)
)

// PanelKinds in the order the UI offers them.
var PanelKinds = []string{PanelAppMetric, PanelDBMetric, PanelCustomMetric, PanelNodeMetric, PanelCheck, PanelSLO, PanelLogCount, PanelUsage}

// Chart keys per kind (server/history.go's chart keys).
var (
	AppMetricCharts  = []string{"cpu", "memory", "instances", "restarts", "requests", "errors", "latency", "traffic_out", "traffic_in"}
	DBMetricCharts   = []string{"cpu", "memory", "restarts"}
	NodeMetricCharts = []string{"node_cpu", "node_memory", "node_disk", "edge_requests", "edge_traffic"}
)

// Dashboard is one project dashboard.
type Dashboard struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Range       string  `json:"range,omitempty"` // default time range; "" = 1h
	Panels      []Panel `json:"panels"`
}

// Panel is one tile: what it shows and where (X, Y, W, H on a 12-column
// grid of rows).
type Panel struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`

	Environment string    `json:"environment,omitempty"`
	App         string    `json:"app,omitempty"`
	Database    string    `json:"database,omitempty"`
	Service     string    `json:"service,omitempty"`
	Chart       string    `json:"chart,omitempty"`
	Check       string    `json:"check,omitempty"`  // the check's name (its ID is <project>--<name>)
	Search      string    `json:"search,omitempty"` // a shared saved log search's ID
	Log         *PanelLog `json:"log,omitempty"`
}

// PanelLog: the lines a log_count panel counts without a saved search
// (the log search's filters, never LogsQL).
type PanelLog struct {
	Level string `json:"level,omitempty"` // error | warn | info
	Q     string `json:"q,omitempty"`     // text, any case
}

var (
	dashboardIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	panelIDRe     = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	chartIDRe     = regexp.MustCompile(`^[0-9a-f]{1,16}$`)
	searchIDRe    = regexp.MustCompile(`^[0-9a-f]{1,32}$`)
	checkNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// ValidDashboardID: lowercase letters, digits and dashes, at most 40.
func ValidDashboardID(id string) bool { return dashboardIDRe.MatchString(id) }

func plainText(s string, max int) error {
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("at most %d characters", max)
	}
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0 {
		return errors.New("no control characters")
	}
	return nil
}

// Normalize trims the texts and fills the defaults (an empty range, a
// panel's missing size).
func (d *Dashboard) Normalize() {
	d.Title = strings.TrimSpace(d.Title)
	d.Description = strings.TrimSpace(d.Description)
	if d.Range == "" {
		d.Range = "1h"
	}
	if d.Panels == nil {
		d.Panels = []Panel{}
	}
	for i := range d.Panels {
		p := &d.Panels[i]
		p.Title = strings.TrimSpace(p.Title)
		if p.W == 0 {
			p.W = 6
		}
		if p.H == 0 {
			p.H = 4
		}
		if p.Log != nil && *p.Log == (PanelLog{}) {
			p.Log = nil
		}
		if p.Log != nil {
			p.Log.Q = strings.TrimSpace(p.Log.Q)
		}
	}
}

// Validate checks the dashboard's shape: its fields, the panels' kinds,
// names and places. Whether the names exist in the project is the
// server's check.
func (d *Dashboard) Validate() error {
	if !ValidDashboardID(d.ID) {
		return errors.New("id: lowercase letters, digits and dashes, at most 40 characters")
	}
	if d.Title == "" {
		return errors.New("title: required")
	}
	if err := plainText(d.Title, 80); err != nil || strings.Contains(d.Title, "\n") {
		return errors.New("title: one line of at most 80 characters")
	}
	if err := plainText(d.Description, 500); err != nil {
		return fmt.Errorf("description: %w", err)
	}
	if !slices.Contains(DashboardRanges, d.Range) {
		return fmt.Errorf("range: one of %s", strings.Join(DashboardRanges, ", "))
	}
	if len(d.Panels) > DashboardPanels {
		return fmt.Errorf("at most %d panels", DashboardPanels)
	}
	seen := map[string]bool{}
	for i := range d.Panels {
		p := &d.Panels[i]
		if err := p.validate(); err != nil {
			return fmt.Errorf("panel %d: %w", i+1, err)
		}
		if seen[p.ID] {
			return fmt.Errorf("panel %d: id %s twice", i+1, p.ID)
		}
		seen[p.ID] = true
	}
	return nil
}

func (p *Panel) validate() error {
	if !panelIDRe.MatchString(p.ID) {
		return errors.New("id: lowercase letters and digits, at most 16")
	}
	if !slices.Contains(PanelKinds, p.Kind) {
		return fmt.Errorf("kind: one of %s", strings.Join(PanelKinds, ", "))
	}
	if err := plainText(p.Title, 80); err != nil || strings.Contains(p.Title, "\n") {
		return errors.New("title: one line of at most 80 characters")
	}
	if p.W < 2 || p.W > DashboardCols || p.H < 2 || p.H > DashboardPanelH || p.X < 0 || p.X+p.W > DashboardCols || p.Y < 0 || p.Y > DashboardRowsMax {
		return fmt.Errorf("place: x+w within %d columns (w at least 2), h 2 to %d rows, y 0 to %d", DashboardCols, DashboardPanelH, DashboardRowsMax)
	}
	// Which fields each kind takes; the others must be empty.
	need := map[string]bool{}
	switch p.Kind {
	case PanelAppMetric:
		need = map[string]bool{"environment": true, "app": true, "chart": true, "service": false}
		if !slices.Contains(AppMetricCharts, p.Chart) {
			return fmt.Errorf("chart: one of %s", strings.Join(AppMetricCharts, ", "))
		}
	case PanelDBMetric:
		need = map[string]bool{"environment": true, "database": true, "chart": true}
		if !slices.Contains(DBMetricCharts, p.Chart) {
			return fmt.Errorf("chart: one of %s", strings.Join(DBMetricCharts, ", "))
		}
	case PanelCustomMetric:
		need = map[string]bool{"environment": true, "app": true, "chart": true}
		if !chartIDRe.MatchString(p.Chart) {
			return errors.New("chart: the ID of one of the app's saved charts")
		}
	case PanelNodeMetric:
		need = map[string]bool{"chart": true}
		if !slices.Contains(NodeMetricCharts, p.Chart) {
			return fmt.Errorf("chart: one of %s", strings.Join(NodeMetricCharts, ", "))
		}
	case PanelCheck:
		need = map[string]bool{"check": true}
		if !checkNameRe.MatchString(p.Check) {
			return errors.New("check: the name of one of the project's uptime checks")
		}
	case PanelSLO:
		need = map[string]bool{"environment": true, "app": true, "service": true}
	case PanelLogCount:
		need = map[string]bool{"search": false, "log": false, "environment": false, "app": false, "service": false}
		if p.Search != "" {
			if !searchIDRe.MatchString(p.Search) {
				return errors.New("search: the ID of one of the project's shared saved searches")
			}
			if p.Log != nil || p.Environment != "" || p.App != "" || p.Service != "" {
				return errors.New("a panel of a saved search takes its filters from the search: leave log, environment, app and service out")
			}
		}
		if p.Log != nil {
			if p.Log.Level != "" && !slices.Contains([]string{"error", "warn", "info"}, p.Log.Level) {
				return errors.New("log.level: error, warn or info")
			}
			if len(p.Log.Q) > 200 {
				return errors.New("log.q: at most 200 characters")
			}
		}
		if p.App != "" && p.Environment == "" {
			return errors.New("app: needs its environment")
		}
		if p.Service != "" && p.App == "" {
			return errors.New("service: needs its app")
		}
	case PanelUsage:
		need = map[string]bool{"environment": false}
	}
	fields := map[string]string{"environment": p.Environment, "app": p.App, "database": p.Database, "service": p.Service,
		"chart": p.Chart, "check": p.Check, "search": p.Search}
	if p.Log != nil {
		fields["log"] = "set"
	} else {
		fields["log"] = ""
	}
	for _, k := range []string{"environment", "app", "database", "service", "chart", "check", "search", "log"} {
		v := fields[k]
		required, takes := need[k]
		switch {
		case !takes && v != "":
			return fmt.Errorf("%s: not for a %s panel", k, p.Kind)
		case required && v == "":
			return fmt.Errorf("%s: required for a %s panel", k, p.Kind)
		}
	}
	for _, x := range []struct{ kind, v string }{{"environment", p.Environment}, {"app", p.App}, {"database", p.Database}, {"service", p.Service}} {
		if x.v != "" {
			if err := ValidSegment(x.kind, x.v); err != nil {
				return err
			}
		}
	}
	return nil
}
