package main

// flotila top: live resource usage of apps' services and databases,
// redrawn in the terminal (GET /api/usage, one request per refresh).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"
)

type topRow struct {
	Kind             string `json:"kind"`
	ID               string `json:"id"`
	Project          string `json:"project"`
	Environment      string `json:"environment"`
	Name             string `json:"name"`
	Service          string `json:"service,omitempty"`
	DBKind           string `json:"addon_kind,omitempty"`
	Status           string `json:"status"`
	Running          int    `json:"running"`
	Desired          int    `json:"desired"`
	CPU              *int   `json:"cpu,omitempty"`
	CPUReserved      int    `json:"cpu_reserved"`
	MemoryMB         *int   `json:"memory_mb,omitempty"`
	MemoryReservedMB int    `json:"memory_reserved_mb"`
	MemoryMaxMB      int    `json:"memory_max_mb,omitempty"`
	Restarts         int    `json:"restarts"`
}

type topList struct {
	At           time.Time `json:"at"`
	Rows         []topRow  `json:"rows"`
	MetricsError string    `json:"metrics_error,omitempty"`
}

var topSorts = []string{"cpu", "mem", "restarts", "name"}

// cmdTop: flotila top [-p project] [-e env] [-sort cpu|mem|restarts|name]
// [-n interval] [-once] [-json].
func cmdTop(args []string) error {
	fs := flag.NewFlagSet("top", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	project := fs.String("p", "", "only this project")
	env := fs.String("e", "", "only this environment")
	sortBy := fs.String("sort", "cpu", "order: cpu, mem, restarts or name")
	interval := fs.String("n", "2s", "refresh interval (a duration, or seconds)")
	once := fs.Bool("once", false, "print one table and exit")
	asJSON := fs.Bool("json", false, "print the rows as JSON and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("top: no arguments (-p PROJECT, -e ENV)")
	}
	if !strings.Contains(" "+strings.Join(topSorts, " ")+" ", " "+*sortBy+" ") {
		return fmt.Errorf("top: -sort is one of %s", strings.Join(topSorts, ", "))
	}
	every, err := parseInterval(*interval)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	q := url.Values{}
	if *project != "" {
		q.Set("project", *project)
	}
	if *env != "" {
		q.Set("environment", *env)
	}
	path := "/api/usage"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	fetch := func() (*topList, error) {
		var l topList
		return &l, c.getJSON(path, &l)
	}
	if *asJSON {
		l, err := fetch()
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(l)
	}
	tty := term.IsTerminal(int(os.Stdout.Fd()))
	width := func() int {
		if !tty {
			return 0 // no limit
		}
		if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
			return w
		}
		return 120
	}
	if *once || !tty {
		l, err := fetch()
		if err != nil {
			return err
		}
		formatTop(os.Stdout, l, *sortBy, width(), false)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Print("\x1b[?25l")       // hide the cursor
	defer fmt.Print("\x1b[?25h") // and show it again (Ctrl-C ends the loop)
	for {
		var buf bytes.Buffer
		buf.WriteString("\x1b[H\x1b[2J") // home, clear
		if l, err := fetch(); err != nil {
			fmt.Fprintf(&buf, "flotila top: %v (retrying every %s)\n", err, every)
		} else {
			formatTop(&buf, l, *sortBy, width(), true)
		}
		os.Stdout.Write(buf.Bytes())
		select {
		case <-ctx.Done():
			fmt.Println()
			return nil
		case <-time.After(every):
		}
	}
}

// parseInterval: a duration (2s, 500ms) or whole seconds (5), at least
// 500ms.
func parseInterval(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		n, nerr := strconv.Atoi(s)
		if nerr != nil {
			return 0, fmt.Errorf("top: -n %q: a duration like 2s or seconds", s)
		}
		d = time.Duration(n) * time.Second
	}
	if d < 500*time.Millisecond {
		return 0, errors.New("top: -n is at least 500ms")
	}
	return d, nil
}

// sortTop orders rows by the busiest first (cpu, mem, restarts) or by
// name; ties by name.
func sortTop(rows []topRow, by string) {
	name := func(r topRow) string { return r.Project + "/" + r.Environment + "/" + r.Name + "/" + r.Service }
	val := func(r topRow) int {
		switch by {
		case "cpu":
			if r.CPU != nil {
				return *r.CPU
			}
		case "mem":
			if r.MemoryMB != nil {
				return *r.MemoryMB
			}
		case "restarts":
			return r.Restarts
		}
		return 0
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if a, b := val(rows[i]), val(rows[j]); a != b {
			return a > b
		}
		return name(rows[i]) < name(rows[j])
	})
}

// formatTop writes the table: a summary line, then one line per row cut
// to width (0: no limit). live adds the hint to quit.
func formatTop(w io.Writer, l *topList, by string, width int, live bool) {
	rows := append([]topRow(nil), l.Rows...)
	sortTop(rows, by)
	var cpu, cpuRes, mem, memRes, run, want, restarts int
	for _, r := range rows {
		if r.CPU != nil {
			cpu += *r.CPU
		}
		if r.MemoryMB != nil {
			mem += *r.MemoryMB
		}
		cpuRes, memRes, run, want, restarts = cpuRes+r.CPUReserved, memRes+r.MemoryReservedMB, run+r.Running, want+r.Desired, restarts+r.Restarts
	}
	cpuP, memP := &cpu, &mem
	if l.MetricsError != "" {
		cpuP, memP = nil, nil
	}
	head := fmt.Sprintf("flotila top  %s  instances %d/%d  cpu %s  mem %s  restarts %d",
		l.At.Local().Format("15:04:05"), run, want, usedOf(cpuP, cpuRes, "MHz"), usedOf(memP, memRes, "MB"), restarts)
	if live {
		head += "  (sort " + by + ", Ctrl-C quits)"
	}
	var lines []string
	lines = append(lines, head)
	if l.MetricsError != "" {
		lines = append(lines, "no live CPU/memory: "+l.MetricsError)
	}
	lines = append(lines, "")
	var tb bytes.Buffer
	tw := tabwriter.NewWriter(&tb, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSERVICE\tSTATUS\tINST\tCPU MHz\tCPU%\tMEM MB\tMEM%\tRESTARTS")
	for _, r := range rows {
		svc := r.Service
		if r.Kind == "addon" {
			svc = "(" + r.DBKind + ")"
		}
		var cpuV, memV *int
		if l.MetricsError == "" {
			cpuV, memV = r.CPU, r.MemoryMB
		}
		memRes := strconv.Itoa(r.MemoryReservedMB)
		if r.MemoryMaxMB > 0 {
			memRes += "+" + strconv.Itoa(r.MemoryMaxMB-r.MemoryReservedMB)
		}
		fmt.Fprintf(tw, "%s/%s/%s\t%s\t%s\t%d/%d\t%s/%d\t%s\t%s/%s\t%s\t%d\n", r.Project, r.Environment, r.Name, svc, r.Status,
			r.Running, r.Desired, intOr(cpuV), r.CPUReserved, pct(cpuV, r.CPUReserved), intOr(memV), memRes, pct(memV, r.MemoryReservedMB), r.Restarts)
	}
	tw.Flush()
	lines = append(lines, strings.Split(strings.TrimRight(tb.String(), "\n"), "\n")...)
	if len(rows) == 0 {
		lines = append(lines, "(nothing to show)")
	}
	for _, ln := range lines {
		if width > 0 {
			if rs := []rune(ln); len(rs) > width {
				ln = string(rs[:width])
			}
		}
		fmt.Fprintln(w, ln)
	}
}

func intOr(v *int) string {
	if v == nil {
		return "-"
	}
	return strconv.Itoa(*v)
}

// pct: used of reserved in percent ("-" without either).
func pct(used *int, reserved int) string {
	if used == nil || reserved <= 0 {
		return "-"
	}
	return strconv.Itoa(int(float64(*used)*100/float64(reserved)+0.5)) + "%"
}

func usedOf(used *int, reserved int, unit string) string {
	return fmt.Sprintf("%s/%d %s", intOr(used), reserved, unit)
}
