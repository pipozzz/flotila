package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/term"
)

// Read-only overviews (#906): deploys, domains, alerts, incidents (with
// ack and resolve), costs and metrics. Each prints what an existing
// endpoint answers as a table, or as JSON with -json.

// ansiColor is a colour sequence, as apps print them in their logs.
var ansiColor = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// plain makes text from users, logs or other systems safe to print on one
// line: no control characters (escape sequences) or invisible formatting
// characters (text direction), line breaks as spaces.
func plain(s string) string {
	s = ansiColor.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
}

// cell is plain text for a table, "-" when empty.
func cell(s string) string {
	if s = strings.TrimSpace(plain(s)); s == "" {
		return "-"
	}
	return s
}

// slashed shows an ID (shop--prod--web) as the CLI takes it.
func slashed(id string) string { return strings.ReplaceAll(id, app.Sep, "/") }

func newTable(w io.Writer) *tabwriter.Writer { return tabwriter.NewWriter(w, 0, 4, 2, ' ', 0) }

// parseNoArgs parses flags of a command without positional arguments.
func parseNoArgs(fs *flag.FlagSet, args []string) error {
	pos, err := parseInterleaved(fs, args)
	if err == nil && len(pos) > 0 {
		err = usagef("%s: unexpected argument %q", fs.Name(), pos[0])
	}
	return err
}

// ---------- deploys ----------

type cliDeploy struct {
	Seq     int         `json:"seq"`
	Time    time.Time   `json:"time"`
	Image   string      `json:"image"`
	Build   string      `json:"build"`
	Commit  string      `json:"commit"`
	By      string      `json:"by"`
	Current bool        `json:"current"`
	Failed  bool        `json:"failed"`
	Changes []cliChange `json:"changes"`
}

// cmdDeploys: flotila deploys [-a APP] [-json], the app's deploy history.
func cmdDeploys(args []string) error {
	a := newAppFlags("deploys", false)
	asJSON := jsonFlag(a.fs)
	if err := parseNoArgs(a.fs, args); err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := appPath(id, "/deploys")
	if *asJSON {
		return printJSONAt(c, path)
	}
	var ds []cliDeploy
	if err := c.getJSON(path, &ds); err != nil {
		return err
	}
	return printDeploys(os.Stdout, ds, time.Local)
}

func printDeploys(w io.Writer, ds []cliDeploy, loc *time.Location) error {
	if len(ds) == 0 {
		fmt.Fprintln(w, "(no deploys recorded)")
		return nil
	}
	tw := newTable(w)
	fmt.Fprintln(tw, "DEPLOY\tTIME\tBY\tIMAGE\tCOMMIT\tCHANGED")
	for _, d := range ds {
		seq := fmt.Sprintf("#%d", d.Seq)
		if d.Current {
			seq += " (current)"
		} else if d.Failed {
			seq += " (failed)"
		}
		var paths []string
		for i, ch := range d.Changes {
			if i == 3 {
				paths = append(paths, fmt.Sprintf("and %d more", len(d.Changes)-i))
				break
			}
			paths = append(paths, ch.Path)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", seq, d.Time.In(loc).Format("2006-01-02 15:04"), cell(d.By),
			cell(d.Image), cell(d.Commit[:min(len(d.Commit), 7)]), cell(strings.Join(paths, ", ")))
	}
	return tw.Flush()
}

// ---------- domains ----------

type domainRow struct {
	Domain string `json:"domain"`
	App    string `json:"app,omitempty"` // empty: a redirect or a status page
	// Certificate is the entry of GET /api/edge/certificates (admin).
	Certificate json.RawMessage `json:"certificate,omitempty"`
	cert        cliCert
}

type cliCert struct {
	Domain    string    `json:"domain"`
	Status    string    `json:"status"`
	Source    string    `json:"source"`
	NotAfter  time.Time `json:"not_after"`
	DaysLeft  int       `json:"days_left"`
	Error     string    `json:"error"`
	ACMEError string    `json:"acme_error"`
}

type domainOverview struct {
	Domains []domainRow `json:"domains"`
	// CertificatesError: why the certificates are unknown.
	CertificatesError string `json:"certificates_error,omitempty"`
}

// cmdDomains: flotila domains [-p PROJECT] [-json], the apps' domains
// (GET /api/apps) with the certificates the edge serves for them (GET
// /api/edge/certificates, cluster admins only).
func cmdDomains(args []string) error {
	fs := flag.NewFlagSet("domains", flag.ContinueOnError)
	project := fs.String("p", "", "only this project")
	asJSON := jsonFlag(fs)
	if err := parseNoArgs(fs, args); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	o, err := c.domains(*project)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(o)
	}
	return printDomains(os.Stdout, o)
}

func (c *client) domains(project string) (*domainOverview, error) {
	var apps []struct {
		ID      string   `json:"id"`
		Project string   `json:"project"`
		Domains []string `json:"domains"`
	}
	if err := c.getJSON("/api/apps", &apps); err != nil {
		return nil, err
	}
	o := &domainOverview{Domains: []domainRow{}}
	for _, a := range apps {
		if project != "" && a.Project != project {
			continue
		}
		for _, d := range a.Domains {
			o.Domains = append(o.Domains, domainRow{Domain: d, App: a.ID})
		}
	}
	if len(o.Domains) == 0 && project != "" {
		return o, nil // nothing to check
	}
	var certs struct {
		Certificates []json.RawMessage `json:"certificates"`
		Error        string            `json:"error"`
	}
	b, code, err := c.do("GET", "/api/edge/certificates", nil)
	if err == nil {
		err = json.Unmarshal(b, &certs)
	}
	switch {
	case code == http.StatusForbidden:
		o.CertificatesError = "only cluster admins see them: " + err.Error()
	case err != nil:
		o.CertificatesError = err.Error()
	default:
		o.CertificatesError = certs.Error
	}
	for _, raw := range certs.Certificates {
		var ct cliCert
		if json.Unmarshal(raw, &ct) != nil {
			continue
		}
		found := false
		for i := range o.Domains {
			if d := &o.Domains[i]; d.Domain == ct.Domain {
				d.Certificate, d.cert, found = raw, ct, true
			}
		}
		if !found && project == "" {
			o.Domains = append(o.Domains, domainRow{Domain: ct.Domain, Certificate: raw, cert: ct})
		}
	}
	slices.SortStableFunc(o.Domains, func(a, b domainRow) int { return strings.Compare(a.Domain, b.Domain) })
	return o, nil
}

func printDomains(w io.Writer, o *domainOverview) error {
	if len(o.Domains) == 0 {
		fmt.Fprintln(w, "(no domains)")
	} else {
		tw := newTable(w)
		fmt.Fprintln(tw, "DOMAIN\tAPP\tCERTIFICATE\tEXPIRES\tPROBLEM")
		for _, d := range o.Domains {
			expires := "-"
			if !d.cert.NotAfter.IsZero() {
				expires = fmt.Sprintf("%s (%dd)", d.cert.NotAfter.Format(time.DateOnly), d.cert.DaysLeft)
			}
			status := d.cert.Status
			if d.cert.Source == "uploaded" {
				status += " (uploaded)"
			}
			problem := d.cert.ACMEError
			if problem == "" {
				problem = d.cert.Error
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", cell(d.Domain), cell(slashed(d.App)), cell(status), expires, cell(problem))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if o.CertificatesError != "" {
		fmt.Fprintf(w, "no certificate states: %s\n", plain(o.CertificatesError))
	}
	return nil
}

// ---------- alerts ----------

type cliAlert struct {
	Key      string    `json:"key"`
	Rule     string    `json:"rule"`
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Detail   string    `json:"detail"`
	Since    time.Time `json:"since"`
	Silenced bool      `json:"silenced"`
}

type cliAlertRule struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Threshold   float64  `json:"threshold"`
	For         int      `json:"for_seconds"`
	Disabled    bool     `json:"disabled"`
	Project     string   `json:"project"`
	Environment string   `json:"environment"`
	App         string   `json:"app"`
	Channels    []string `json:"channels"`
	Escalation  string   `json:"escalation"`
}

type cliSilence struct {
	ID     string    `json:"id"`
	Rule   string    `json:"rule"`
	Key    string    `json:"key"`
	Until  time.Time `json:"until"`
	By     string    `json:"by"`
	Reason string    `json:"reason"`
}

type cliAlerts struct {
	Rules    []cliAlertRule `json:"rules"`
	Firing   []cliAlert     `json:"firing"`
	Pending  []cliAlert     `json:"pending"`
	Silences []cliSilence   `json:"silences"`
}

// cmdAlerts: flotila alerts [-json], the firing alerts; rules lists the
// rules; silence RULE|ALERT and unsilence ID (cluster admins).
func cmdAlerts(args []string) error {
	fs := flag.NewFlagSet("alerts", flag.ContinueOnError)
	span := fs.String("for", "1h", "silence: for how long, e.g. 30m, 2h, 7d")
	reason := fs.String("reason", "", "silence: why")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	sub := ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	if want, ok := map[string]int{"": 0, "rules": 1, "silence": 2, "unsilence": 2}[sub]; !ok || len(pos) != want {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if sub == "unsilence" {
		if _, _, err := c.do("DELETE", "/api/alerts/silences/"+url.PathEscape(pos[1]), nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("silence %s ended\n", pos[1])
		return nil
	}
	b, code, err := c.do("GET", "/api/alerts", nil)
	if code == http.StatusForbidden {
		return fmt.Errorf("only cluster admins see alerts: %w", err)
	} else if err != nil {
		return err
	}
	var l cliAlerts
	if err := json.Unmarshal(b, &l); err != nil {
		return err
	}
	switch sub {
	case "rules":
		if *asJSON {
			var all struct {
				Rules json.RawMessage `json:"rules"`
			}
			if err := json.Unmarshal(b, &all); err != nil {
				return err
			}
			return printJSON(all.Rules)
		}
		return printAlertRules(os.Stdout, l.Rules)
	case "silence":
		return silenceAlert(c, l, pos[1], *span, *reason, *asJSON)
	}
	if *asJSON {
		return printJSON(json.RawMessage(b))
	}
	return printAlerts(os.Stdout, l, time.Now())
}

// silenceAlert silences a rule by its name, or one firing or pending
// alert by what it is on (shop/production/web) or its key.
func silenceAlert(c *client, l cliAlerts, what, span, reason string, asJSON bool) error {
	d, err := spanDuration(span)
	if err != nil {
		return err
	}
	body := map[string]any{"minutes": int(d / time.Minute), "reason": reason}
	if slices.ContainsFunc(l.Rules, func(r cliAlertRule) bool { return r.Name == what }) {
		body["rule"] = what
	} else {
		var keys []string
		for _, a := range append(l.Firing, l.Pending...) {
			name := slashed(a.Name) // "app shop/production/web", "node n1"
			if a.Key == what || name != "" && (name == slashed(what) || strings.HasSuffix(name, " "+slashed(what))) {
				keys = append(keys, a.Key)
			}
		}
		switch len(keys) {
		case 0:
			return fmt.Errorf("%q is neither a rule nor a firing alert (flotila alerts, flotila alerts rules)", what)
		case 1:
			body["key"] = keys[0]
		default:
			return fmt.Errorf("%d alerts are on %s, give one: %s", len(keys), what, strings.Join(keys, ", "))
		}
	}
	var s cliSilence
	if err := c.doJSON("POST", "/api/alerts/silences", body, &s); err != nil {
		return err
	}
	if asJSON {
		return c.printAnswer()
	}
	fmt.Printf("%s silenced until %s (flotila alerts unsilence %s)\n", what, s.Until.Local().Format("2006-01-02 15:04"), s.ID)
	return nil
}

// spanDuration is time.ParseDuration with whole days (7d).
func spanDuration(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if days, err := strconv.Atoi(n); err == nil && days > 0 && days <= 30 {
			return time.Duration(days) * 24 * time.Hour, nil
		}
	} else if d, err := time.ParseDuration(s); err == nil && d >= time.Minute && d <= 30*24*time.Hour {
		return d, nil
	}
	return 0, usagef("-for %q: 1m to 30d, e.g. 30m, 2h, 7d", s)
}

func printAlertRules(w io.Writer, rules []cliAlertRule) error {
	tw := newTable(w)
	fmt.Fprintln(tw, "RULE\tKIND\tTHRESHOLD\tFOR\tON\tSENT TO")
	for _, r := range rules {
		name, on, to := r.Name, "everything", "subscribed channels"
		if r.Disabled {
			name += " (off)"
		}
		if scope := slices.DeleteFunc([]string{r.Project, r.Environment, r.App}, func(s string) bool { return s == "" }); len(scope) > 0 {
			on = strings.Join(scope, "/")
		}
		if len(r.Channels) > 0 {
			to = strings.Join(r.Channels, ", ")
		}
		if r.Escalation != "" {
			to += ", pages " + slashed(r.Escalation)
		}
		threshold := "-"
		if r.Threshold != 0 {
			threshold = strconv.FormatFloat(r.Threshold, 'f', -1, 64)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", cell(name), r.Kind, threshold, time.Duration(r.For)*time.Second, cell(on), cell(to))
	}
	return tw.Flush()
}

func printAlerts(w io.Writer, l cliAlerts, now time.Time) error {
	if len(l.Firing) == 0 {
		fmt.Fprintln(w, "No alerts firing.")
	} else {
		tw := newTable(w)
		fmt.Fprintln(tw, "ALERT\tON\tSINCE\tDETAIL")
		for _, a := range l.Firing {
			rule, name := a.Rule, a.Name
			if rule == "" {
				rule = a.Kind
			}
			if name == "" {
				name = a.Key
			}
			if a.Silenced {
				rule += " (silenced)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", cell(rule), cell(slashed(name)), ago(a.Since, now), cell(a.Detail))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if n := len(l.Pending); n > 0 {
		fmt.Fprintf(w, "%d pending (over the threshold, not long enough to fire)\n", n)
	}
	for _, m := range l.Silences {
		what := m.Rule
		if what == "" {
			what = m.Key
		}
		fmt.Fprintf(w, "silenced until %s: %s by %s (%s)", m.Until.Local().Format("2006-01-02 15:04"), cell(what), cell(m.By), m.ID)
		if m.Reason != "" {
			fmt.Fprintf(w, ": %s", cell(m.Reason))
		}
		fmt.Fprintln(w)
	}
	return nil
}

// ---------- incidents ----------

type cliIncident struct {
	ID       string    `json:"id"`
	Event    string    `json:"event"`
	Name     string    `json:"name"`
	Detail   string    `json:"detail"`
	Started  time.Time `json:"started"`
	Acked    time.Time `json:"acked"`
	AckedBy  string    `json:"acked_by"`
	Resolved time.Time `json:"resolved"`
}

func (in cliIncident) state() string {
	switch {
	case !in.Resolved.IsZero():
		return "resolved"
	case in.Acked.IsZero():
		return "unacknowledged"
	case in.AckedBy != "":
		return "acknowledged by " + in.AckedBy
	}
	return "acknowledged"
}

// cmdIncidents: flotila incidents lists the open on-call incidents; ack
// and resolve change one (deployer).
func cmdIncidents(args []string) error {
	fs := flag.NewFlagSet("incidents", flag.ContinueOnError)
	project := fs.String("p", "", "only this project")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 && (len(pos) != 2 || (pos[0] != "ack" && pos[0] != "resolve") || *project != "") {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	if len(pos) == 2 {
		b, _, err := c.do("POST", "/api/oncall/incidents/"+url.PathEscape(pos[1])+"/"+pos[0], nil)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(json.RawMessage(b))
		}
		var in cliIncident
		if err := json.Unmarshal(b, &in); err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", plain(in.ID), plain(in.state()))
		return nil
	}
	path := "/api/oncall/incidents"
	if *project != "" {
		path += "?" + url.Values{"project": {*project}}.Encode()
	}
	if *asJSON {
		return printJSONAt(c, path)
	}
	var ins []cliIncident
	if err := c.getJSON(path, &ins); err != nil {
		return err
	}
	return printIncidents(os.Stdout, ins, time.Now())
}

func printIncidents(w io.Writer, ins []cliIncident, now time.Time) error {
	if len(ins) == 0 {
		fmt.Fprintln(w, "No open incidents.")
		return nil
	}
	tw := newTable(w)
	fmt.Fprintln(tw, "ID\tSTARTED\tSTATE\tALERT\tON\tDETAIL")
	for _, in := range ins {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", cell(in.ID), ago(in.Started, now), cell(in.state()),
			cell(in.Event), cell(slashed(in.Name)), cell(in.Detail))
	}
	return tw.Flush()
}

// ---------- costs ----------

type costUse struct {
	Reserved struct {
		CPU      int `json:"cpu"`
		MemoryMB int `json:"memory_mb"`
	} `json:"reserved"`
	Running *struct {
		CPU      int `json:"cpu"`
		MemoryMB int `json:"memory_mb"`
	} `json:"running"`
	Cost        *costTotal `json:"cost"`
	RunningCost *costTotal `json:"running_cost"`
}

type costTotal struct {
	Total float64 `json:"total"`
}

func (c *costTotal) String() string {
	if c == nil {
		return "-"
	}
	return fmt.Sprintf("%.2f", c.Total)
}

type cliCosts struct {
	Project string `json:"project"`
	Pricing *struct {
		Currency string `json:"currency"`
	} `json:"pricing"`
	Items []struct {
		ID        string `json:"id"`
		Kind      string `json:"kind"`
		Instances int    `json:"instances"`
		costUse
	} `json:"items"`
	Total        costUse `json:"total"`
	RunningError string  `json:"running_error"`
}

// cmdCosts: flotila costs [-p PROJECT] [-json], what a project's apps and
// add-ons reserve and use, and what that costs a month.
func cmdCosts(args []string) error {
	fs := flag.NewFlagSet("costs", flag.ContinueOnError)
	project := projectFlag(fs)
	asJSON := jsonFlag(fs)
	if err := parseNoArgs(fs, args); err != nil {
		return err
	}
	if *project == "" {
		id, _ := implicitApp()
		*project, _, _ = strings.Cut(id, app.Sep)
	}
	if *project == "" {
		return usagef("costs: which project? (-p PROJECT)")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/projects/" + url.PathEscape(*project) + "/costs"
	if *asJSON {
		return printJSONAt(c, path)
	}
	var v cliCosts
	if err := c.getJSON(path, &v); err != nil {
		return err
	}
	return printCosts(os.Stdout, v)
}

func printCosts(w io.Writer, v cliCosts) error {
	unit := ""
	if v.Pricing != nil {
		unit = " (" + plain(v.Pricing.Currency) + "/month)"
	}
	fmt.Fprintf(w, "Project %s%s\n", plain(v.Project), unit)
	if len(v.Items) == 0 {
		fmt.Fprintln(w, "(no apps or add-ons)")
		return nil
	}
	tw := newTable(w)
	fmt.Fprintln(tw, "NAME\tKIND\tINSTANCES\tCPU MHz\tMEM MB\tRESERVED COST\tUSED COST")
	row := func(name, kind, inst string, u costUse) {
		cpu, mem := "-", "-"
		if u.Running != nil {
			cpu, mem = fmt.Sprint(u.Running.CPU), fmt.Sprint(u.Running.MemoryMB)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s/%d\t%s/%d\t%s\t%s\n", name, kind, inst, cpu, u.Reserved.CPU, mem, u.Reserved.MemoryMB, u.Cost, u.RunningCost)
	}
	for _, it := range v.Items {
		row(cell(slashed(it.ID)), cell(it.Kind), fmt.Sprint(it.Instances), it.costUse)
	}
	row("total", "", "", v.Total)
	if err := tw.Flush(); err != nil {
		return err
	}
	if v.Pricing == nil {
		fmt.Fprintln(w, "no costs: an admin has not set the cluster's prices")
	}
	if v.RunningError != "" {
		fmt.Fprintf(w, "no usage: %s\n", plain(v.RunningError))
	}
	return nil
}

// ---------- metrics ----------

type cliHistory struct {
	Range  string `json:"range"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Step   int64  `json:"step"`
	Charts []struct {
		Key    string `json:"key"`
		Title  string `json:"title"`
		Unit   string `json:"unit"`
		Series []struct {
			Name   string       `json:"name"`
			Points [][2]float64 `json:"points"`
		} `json:"series"`
		Error string `json:"error"`
	} `json:"charts"`
}

// cmdMetrics: flotila metrics [-a APP] [-range 1h] [-json], the app's
// metrics history per service: now, average, maximum and, on a terminal,
// a sparkline.
func cmdMetrics(args []string) error {
	a := newAppFlags("metrics", false)
	rng := a.fs.String("range", "1h", "1h, 6h, 24h, 7d or 15d")
	asJSON := jsonFlag(a.fs)
	if err := parseNoArgs(a.fs, args); err != nil {
		return err
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := appPath(id, "/metrics/history?"+url.Values{"range": {*rng}}.Encode())
	if *asJSON {
		return printJSONAt(c, path)
	}
	var h cliHistory
	if err := c.getJSON(path, &h); err != nil {
		return err // without Prometheus the server says what is missing
	}
	return printMetrics(os.Stdout, h, term.IsTerminal(int(os.Stdout.Fd())))
}

var metricsShown = []string{"cpu", "memory", "requests", "errors", "latency"}

func printMetrics(w io.Writer, h cliHistory, sparks bool) error {
	tw := newTable(w)
	head := "METRIC\tSERVICE\tNOW\tAVG\tMAX"
	if sparks {
		head += "\tLAST " + strings.ToUpper(plain(h.Range))
	}
	rows := 0
	var errs []string
	for _, c := range h.Charts {
		if !slices.Contains(metricsShown, c.Key) {
			continue
		}
		if c.Error != "" && !slices.Contains(errs, c.Error) {
			errs = append(errs, c.Error)
		}
		for _, s := range c.Series {
			if len(s.Points) == 0 {
				continue
			}
			if rows == 0 {
				fmt.Fprintln(tw, head)
			}
			rows++
			var sum, top float64
			for _, p := range s.Points {
				sum += p[1]
				top = math.Max(top, p[1])
			}
			now := "-" // no recent sample: stopped, or no requests
			if last := s.Points[len(s.Points)-1]; int64(last[0]) >= h.End-2*max(h.Step, 60) {
				now = metricValue(c.Unit, last[1])
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s", cell(c.Title), cell(s.Name), now,
				metricValue(c.Unit, sum/float64(len(s.Points))), metricValue(c.Unit, top))
			if sparks {
				fmt.Fprintf(tw, "\t%s", sparkline(s.Points, h.Start, h.End))
			}
			fmt.Fprintln(tw)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if rows == 0 && len(errs) == 0 {
		fmt.Fprintf(w, "(no samples in the last %s)\n", plain(h.Range))
	}
	for _, e := range errs {
		fmt.Fprintf(w, "metrics missing: %s\n", plain(e))
	}
	return nil
}

func metricValue(unit string, v float64) string {
	switch unit {
	case "percent":
		return fmt.Sprintf("%.0f%%", v)
	case "bytes":
		return fmt.Sprintf("%.0f MB", v/(1<<20))
	case "per_second":
		return fmt.Sprintf("%.2f/s", v)
	case "seconds":
		return fmt.Sprintf("%.0f ms", v*1000)
	}
	return fmt.Sprintf("%.2f", v)
}

// sparkline draws the points as 24 blocks over start..end, each the
// average of its part (blank: no samples, or 0).
func sparkline(points [][2]float64, start, end int64) string {
	const n = 24
	var sum, count [n]float64
	for _, p := range points {
		i := int((p[0] - float64(start)) * n / float64(max(end-start, 1)))
		i = min(max(i, 0), n-1)
		sum[i] += p[1]
		count[i]++
	}
	top := 0.0
	for i := range sum {
		if count[i] > 0 {
			sum[i] /= count[i]
		}
		top = math.Max(top, sum[i])
	}
	vs := make([]int64, n)
	if top > 0 {
		for i, v := range sum {
			vs[i] = int64(math.Ceil(v * 1000 / top))
		}
	}
	return spark(vs)
}
