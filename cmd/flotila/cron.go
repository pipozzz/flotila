package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// cronRunOut is a run as the API answers it.
type cronRunOut struct {
	ID       string    `json:"id"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Status   string    `json:"status"`
	ExitCode *int      `json:"exit_code"`
	Error    string    `json:"error"`
	Log      string    `json:"log"`
	After    *struct {
		Entry string `json:"entry"`
		Run   string `json:"run"`
	} `json:"after"`
}

func (r cronRunOut) took() string {
	if r.Finished.IsZero() {
		if r.Status == "running" {
			return time.Since(r.Started).Round(time.Second).String() + "…"
		}
		return "-"
	}
	return r.Finished.Sub(r.Started).Round(time.Second).String()
}

// cmdCron: flotila cron -a APP [runs NAME | run NAME]: an app's cron
// entries, the history of one (30 days) or a run started now.
func cmdCron(args []string) error {
	a := newAppFlags("cron", false)
	n := a.fs.Int("n", 20, "runs: how many (at most 150)")
	status := a.fs.String("status", "", "runs: only running, succeeded, failed or lost")
	asJSON := a.fs.Bool("json", false, "runs: the API's answer as JSON")
	withLog := a.fs.Bool("log", false, "runs: the last lines of each run's output")
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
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
	switch {
	case len(pos) == 0:
		var list []struct {
			Name        string `json:"name"`
			Schedule    string `json:"schedule"`
			TimeZone    string `json:"time_zone"`
			Suspended   bool   `json:"suspended"`
			MaxDuration string `json:"max_duration"`
			Grace       string `json:"grace"`
			After       []struct {
				Entry string `json:"entry"`
				On    string `json:"on"`
			} `json:"after"`
			Next time.Time    `json:"next"`
			Runs []cronRunOut `json:"runs"`
		}
		if err := c.getJSON(appPath(id, "/cron"), &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("no cron entries")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSCHEDULE\tNEXT\tLAST RUN\tALERTS")
		for _, e := range list {
			sched := e.Schedule
			if e.TimeZone != "" {
				sched += " " + e.TimeZone
			}
			if len(e.After) > 0 { // a cron chain
				var af []string
				for _, x := range e.After {
					af = append(af, x.Entry+" ("+x.On+")")
				}
				if sched != "" {
					sched += ", "
				}
				sched += "after " + strings.Join(af, ", ")
			}
			next := "suspended"
			switch {
			case !e.Suspended && !e.Next.IsZero():
				next = e.Next.Local().Format("2006-01-02 15:04")
			case !e.Suspended:
				next = "-"
			}
			last := "-"
			if len(e.Runs) > 0 {
				r := e.Runs[0]
				last = fmt.Sprintf("%s %s (%s)", r.Started.Local().Format("01-02 15:04"), r.Status, r.took())
			}
			var al []string
			if e.MaxDuration != "" {
				al = append(al, "max "+e.MaxDuration)
			}
			if e.Grace != "" {
				al = append(al, "grace "+e.Grace)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", e.Name, sched, next, last, strings.Join(al, ", "))
		}
		return tw.Flush()
	case len(pos) == 2 && pos[0] == "runs":
		q := url.Values{"limit": {fmt.Sprint(*n)}}
		if *status != "" {
			q.Set("status", *status)
		}
		path := appPath(id, "/cron/", url.PathEscape(pos[1]), "/runs?", q.Encode())
		if *asJSON {
			b, _, err := c.do("GET", path, nil)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(append(b, '\n'))
			return err
		}
		var out struct {
			Since time.Time `json:"since"`
			Stats struct {
				Runs      int     `json:"runs"`
				Succeeded int     `json:"succeeded"`
				Failed    int     `json:"failed"`
				Slow      int     `json:"slow"`
				AvgSecs   float64 `json:"avg_seconds"`
			} `json:"stats"`
			Runs []cronRunOut `json:"runs"`
		}
		if err := c.getJSON(path, &out); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "STARTED\tSTATUS\tEXIT\tTOOK\tERROR")
		for _, r := range out.Runs {
			code := "-"
			if r.ExitCode != nil {
				code = fmt.Sprint(*r.ExitCode)
			}
			errText := r.Error
			if r.After != nil {
				errText = strings.TrimSpace("after " + r.After.Entry + " " + errText)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Started.Local().Format("2006-01-02 15:04:05"), r.Status, code, r.took(), errText)
			if *withLog && r.Log != "" {
				tw.Flush()
				for _, l := range strings.Split(r.Log, "\n") {
					fmt.Println("    " + l)
				}
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		st := out.Stats
		fmt.Printf("\n%d runs: %d succeeded, %d failed", st.Runs, st.Succeeded, st.Failed)
		if st.Slow > 0 {
			fmt.Printf(", %d over max_duration", st.Slow)
		}
		if st.AvgSecs > 0 {
			fmt.Printf("; %s on average", (time.Duration(st.AvgSecs * float64(time.Second))).Round(time.Second))
		}
		fmt.Println()
		return nil
	case len(pos) == 2 && pos[0] == "run":
		var out map[string]string
		if err := c.doJSON("POST", appPath(id, "/cron/", url.PathEscape(pos[1]), "/run"), nil, &out); err != nil {
			return err
		}
		fmt.Printf("started %s (evaluation %s); flotila cron -a %s runs %s\n", pos[1], out["eval_id"], *a.app, pos[1])
		return nil
	}
	return errors.New("usage: flotila cron -a APP [runs NAME [-n N] [-status S] [-log] [-json] | run NAME]")
}
