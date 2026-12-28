package main

// flotila ui: the terminal UI (internal/tui) on the CLI's client, log
// stream, terminal and deploy progress.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/tui"
)

// cmdUI: flotila ui [-p project] [-e env].
func cmdUI(args []string) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	project := fs.String("p", "", "start with this project")
	env := fs.String("e", "", "start with this environment (with -p)")
	if err := parseNoArgs(fs, args); err != nil {
		return err
	}
	if *env != "" && *project == "" {
		return usagef("ui: -e goes with -p PROJECT")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
		return usagef("ui needs a terminal (stdin and stdout); in scripts use flotila status, top -once or -json")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	server := c.base
	if u, err := url.Parse(c.base); err == nil && u.Host != "" {
		server = u.Host
	}
	err = tui.Run(context.Background(), uiClient{c}, server, *project, *env)
	if errors.Is(err, tui.ErrTerminated) {
		return exitCode(143)
	}
	return err
}

// uiClient is the CLI's client as the UI needs it.
type uiClient struct{ c *client }

// with is a client for one call: requests run at the same time, and end
// with ctx.
func (u uiClient) with(ctx context.Context, reason string) *client {
	c := *u.c
	c.ctx, c.reason = ctx, reason
	return &c
}

// send makes a request; a refusal is the server's own message.
func send(c *client, method, path string, body, v any) error {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	out, code, err := c.do(method, path, b)
	var held approvalError
	switch {
	case errors.As(err, &held):
		return &tui.Error{Code: code, Msg: held.msg}
	case code == 401:
		return &tui.Error{Code: code, Msg: apiError(out) + " (sign in with flotila login)"}
	case code >= 300:
		msg := apiError(out)
		if msg == "" {
			msg = fmt.Sprintf("the server answered HTTP %d", code)
		}
		return &tui.Error{Code: code, Msg: msg}
	case err != nil:
		return err
	case v == nil:
		return nil
	}
	return json.Unmarshal(out, v)
}

func (u uiClient) get(ctx context.Context, path string, v any) error {
	return send(u.with(ctx, ""), "GET", path, nil, v)
}

func (u uiClient) Me(ctx context.Context) (me tui.User, err error) {
	return me, u.get(ctx, "/api/me", &me)
}

func (u uiClient) Projects(ctx context.Context) ([]tui.Project, error) {
	var ps []struct {
		Name         string         `json:"name"`
		Environments []string       `json:"environments"`
		Apps         map[string]int `json:"apps"`
		Addons       map[string]int `json:"addons"`
	}
	if err := u.get(ctx, "/api/projects?archived=false", &ps); err != nil {
		return nil, err
	}
	out := []tui.Project{}
	for _, p := range ps {
		n := map[string]int{}
		for _, e := range p.Environments {
			n[e] = p.Apps[e] + p.Addons[e]
		}
		out = append(out, tui.Project{Name: p.Name, Environments: p.Environments, Count: n})
	}
	return out, nil
}

func (u uiClient) Usage(ctx context.Context, project, env string) (tui.Usage, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if env != "" {
		q.Set("environment", env)
	}
	var l topList
	if err := u.get(ctx, "/api/usage?"+q.Encode(), &l); err != nil {
		return tui.Usage{}, err
	}
	out := tui.Usage{MetricsError: l.MetricsError}
	for _, r := range l.Rows {
		out.Rows = append(out.Rows, tui.UsageRow{Kind: r.Kind, ID: r.ID, Project: r.Project, Environment: r.Environment, Name: r.Name,
			Service: r.Service, AddonKind: r.DBKind, Status: r.Status, Running: r.Running, Desired: r.Desired,
			CPU: r.CPU, MemoryMB: r.MemoryMB, CPUReserved: r.CPUReserved, MemoryReservedMB: r.MemoryReservedMB, Restarts: r.Restarts})
	}
	return out, nil
}

func (u uiClient) Alerts(ctx context.Context) ([]tui.Alert, error) {
	var l cliAlerts
	if err := u.get(ctx, "/api/alerts", &l); err != nil {
		return nil, err
	}
	var out []tui.Alert
	for _, a := range l.Firing {
		rule := a.Rule
		if rule == "" {
			rule = a.Kind
		}
		out = append(out, tui.Alert{Key: a.Key, Rule: rule, Name: a.Name, Detail: a.Detail, Since: a.Since, Silenced: a.Silenced})
	}
	return out, nil
}

func (u uiClient) App(ctx context.Context, id string) (tui.App, error) {
	var res struct {
		App app.App `json:"app"`
	}
	if err := u.get(ctx, appPath(id), &res); err != nil {
		return tui.App{}, err
	}
	a := &res.App
	out := tui.App{Image: a.Image, Paused: a.IsPaused(), Domain: siteURL(a)}
	if a.Source != nil {
		// As the web UI's Deploy: an app that follows another one's builds
		// has none of its own.
		out.Build, out.Repo, out.Ref = a.Source.FromApp == "", a.Source.Repo, a.Source.Ref
	}
	return out, nil
}

// recordKind is the API's path of a target's kind.
func recordKind(t tui.Target) string {
	if t.Kind == tui.KindAddon {
		return "addons"
	}
	return "apps"
}

func (u uiClient) Detail(ctx context.Context, t tui.Target) (d tui.Detail, err error) {
	c := u.with(ctx, "")
	ins, err := c.instancesOf(recordKind(t), t.ID, "")
	if err != nil {
		return d, err
	}
	for _, in := range ins {
		h := ""
		if in.Healthy != nil {
			h = map[bool]string{true: "healthy", false: "unhealthy"}[*in.Healthy]
		}
		d.Instances = append(d.Instances, tui.Instance{ID: in.ID, Service: in.Service, Status: in.Status, Health: h, Node: in.Node, Version: in.Version})
	}
	if t.Kind != tui.KindApp {
		return d, nil
	}
	if d.App, err = u.App(ctx, t.ID); err != nil {
		return d, err
	}
	var ds []cliDeploy
	if err := u.get(ctx, appPath(t.ID, "/deploys"), &ds); err != nil {
		return d, err
	}
	for _, x := range ds {
		d.Deploys = append(d.Deploys, tui.Deploy{Seq: x.Seq, Time: x.Time, By: x.By, Image: x.Image, Commit: x.Commit, Build: x.Build, Current: x.Current})
	}
	return d, nil
}

// uiLogStreams: how many instances' logs are followed at once.
const uiLogStreams = 10

func (u uiClient) Logs(ctx context.Context, t tui.Target, inst string, each func(string)) error {
	c := u.with(ctx, "")
	ins, err := c.instancesOf(recordKind(t), t.ID, "")
	if err != nil {
		return err
	}
	var pick, running []instance
	for _, in := range ins {
		if in.ID == inst {
			pick = append(pick, in)
		}
		if in.Status == "running" {
			running = append(running, in)
		}
	}
	if inst == "" {
		if pick = running; len(pick) == 0 {
			pick = ins // what a crashed app wrote last
		}
	}
	if len(pick) == 0 {
		return errors.New("no running instance")
	}
	if n := len(pick); n > uiLogStreams {
		pick = pick[:uiLogStreams]
		each(fmt.Sprintf("(the first %d of %d instances; the details page opens one instance's logs)", uiLogStreams, n))
	}
	return c.instanceLogs(ctx, recordKind(t), t.ID, pick, "", 16<<10, true, func(in instance, line string) {
		each(logPrefix(in, len(pick)) + line)
	}, func(in instance, err error) {
		if len(pick) > 1 && ctx.Err() == nil { // the others go on
			each(logPrefix(in, len(pick)) + "no logs: " + err.Error())
		}
	})
}

func (u uiClient) Deploy(ctx context.Context, id string, build bool, reason string, say func(string)) (string, error) {
	if build {
		return u.follow(ctx, id, reason, say, "POST", appPath(id, "/build"), map[string]string{"ref": ""})
	}
	return u.follow(ctx, id, reason, say, "PATCH", appPath(id), map[string]string{"restarted": time.Now().UTC().Format(time.RFC3339Nano)})
}

func (u uiClient) RollbackTarget(ctx context.Context, id string) (tui.RollbackTo, error) {
	return u.with(ctx, "").rollbackTarget(id, "")
}

func (u uiClient) Rollback(ctx context.Context, id string, to tui.RollbackTo, reason string, say func(string)) (string, error) {
	method, path, body := rollbackRequest(id, to)
	return u.follow(ctx, id, reason, say, method, path, body)
}

// follow starts a deploy and waits for its build and rollout, as flotila
// deploy -wait does.
func (u uiClient) follow(ctx context.Context, id, reason string, say func(string), method, path string, body any) (string, error) {
	// Quitting ends the wait, not the change the user said yes to.
	w := u.with(context.WithoutCancel(ctx), reason)
	before := w.jobVersion(id)
	var r struct {
		BuildID string `json:"build_id"`
		EvalID  string `json:"eval_id"`
	}
	if err := send(w, method, path, body, &r); err != nil {
		return "", err
	}
	c := u.with(ctx, reason)
	if r.BuildID != "" && r.EvalID == "" {
		say("build " + r.BuildID + " is running")
		if err := c.pollBuild(id, r.BuildID, func() {}, func(why string) { say("build " + r.BuildID + ": " + why) }); err != nil {
			return "", err
		}
	}
	say("rolling out")
	msg, err := c.pollDeployment(id, before, func() {}, func(why string) {
		why, _, _ = strings.Cut(strings.TrimSpace(why), "\n")
		say("rolling out, but " + strings.TrimPrefix(why, "why: "))
	})
	if err != nil {
		return "", err
	}
	if v := c.verifyNote(id); v != "" {
		msg += "\n" + v
	}
	return msg, nil
}

func (u uiClient) ShellNeedsReason(ctx context.Context, t tui.Target) (bool, error) {
	info, err := u.with(ctx, "").sessionAccess(recordKind(t), t.ID)
	if err != nil {
		return false, err
	}
	ask := info.RequireReason || info.RequireApproval && info.Request == nil
	return ask && info.Grant == nil && strings.TrimSpace(os.Getenv(reasonEnv)) == "", nil
}

func (u uiClient) Shell(ctx context.Context, t tui.Target, inst, reason string) error {
	// Ctrl-C while it connects; the session itself gets it as a key.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	err := u.shell(ctx, t, inst, reason)
	if errors.Is(err, context.Canceled) {
		return errors.New("the shell was cancelled")
	}
	return err
}

func (u uiClient) shell(ctx context.Context, t tui.Target, inst, reason string) error {
	c := u.with(ctx, reason)
	kind := recordKind(t)
	info, err := c.sessionAccess(kind, t.ID)
	if err != nil {
		return err
	}
	minutes := 60
	if info.MaxMinutes > 0 {
		minutes = min(minutes, info.MaxMinutes)
	}
	if reason == "" {
		reason = strings.TrimSpace(os.Getenv(reasonEnv))
	}
	if err := c.sessionGranted(kind, t.ID, reason, minutes, false); err != nil {
		return err
	}
	if inst == "" {
		ins, err := c.instancesOf(kind, t.ID, "")
		if err != nil {
			return err
		}
		if inst = firstRunning(ins, ""); inst == "" {
			return errors.New("no running instance")
		}
	}
	fmt.Fprintf(os.Stderr, "Shell in %s, instance %s; exit returns to the list.\n", plain(t.Name), plain(inst))
	began := time.Now()
	err = c.terminal(recordPath(kind, t.ID, "/exec?"+url.Values{"alloc": {inst}}.Encode()), shellSession)
	// What a program in the session may have left on: mouse reports,
	// focus reports, keypad modes, colours, a hidden cursor.
	fmt.Print("\r\n\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1004l\x1b[?1l\x1b>\x1b[0m\x1b[?25h")
	var refused dialError
	var status exitCode
	switch {
	case errors.As(err, &refused):
		return &tui.Error{Code: refused.code, Msg: refused.msg}
	case errors.As(err, &status) && (status == 126 || status == 127) && time.Since(began) < 3*time.Second:
		return errors.New("no shell started: the image seems to have no /bin/sh")
	case errors.As(err, &status):
		return nil // of the shell's last command
	}
	return err
}

func (u uiClient) Open(t tui.Target) (string, error) {
	link := strings.TrimRight(u.c.base, "/") + "/#/" + recordKind(t) + "/" + url.PathEscape(t.ID)
	return link, openBrowser(link)
}
