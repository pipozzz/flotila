package main

// flotila dev: run a local command against the app's linked databases.
// For each linked database that has temporary credentials (postgres,
// mysql, mariadb) it makes one, tunnels the database to a free local port
// like flotila proxy and runs the command with the link's variables
// (DATABASE_URL, env_parts...) pointing at the tunnel with that user. The
// app's own env values are never fetched (the API does not return them);
// -env-file adds local ones. On exit the tunnels close and the
// credentials are revoked.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/dotenv"
)

// devCredKinds are the kinds with temporary credentials (server's
// tempCredKinds).
var devCredKinds = []string{"postgres", "mysql", "mariadb"}

// devConn is a temporary credential reached through a local tunnel.
type devConn struct {
	Kind     string
	User     string
	Password string
	Database string
	Local    string // host:port of the tunnel
}

// devLinkEnv is what one link sets: its URL variable and its env_parts,
// all pointing at the tunnel with the temporary user.
func devLinkEnv(l app.DBLink, c devConn) (map[string]string, error) {
	host, port, err := net.SplitHostPort(c.Local)
	if err != nil {
		return nil, err
	}
	k, ok := app.Kinds[c.Kind]
	if !ok || k.Scheme == "" {
		return nil, fmt.Errorf("database %s: no URL for kind %q", l.DB, c.Kind)
	}
	// As the app's link renders it (render.linkExprs), at the tunnel.
	u := &url.URL{Scheme: k.Scheme, User: url.UserPassword(c.User, c.Password), Host: c.Local, Path: "/" + c.Database,
		RawQuery: strings.TrimPrefix(k.URLQuery, "?")}
	out := map[string]string{}
	env := l.Env
	if env == "" && len(l.EnvParts) == 0 {
		env = app.Kinds[l.Kind].EnvVar
	}
	if env != "" {
		out[env] = u.String()
	}
	parts := map[string]string{"host": host, "port": port, "hostport": c.Local, "user": c.User, "password": c.Password, "database": c.Database}
	for part, name := range l.EnvParts {
		if v, ok := parts[part]; ok {
			out[name] = v
		}
	}
	return out, nil
}

// devEnv assembles the command's environment: the local one, then the
// env file's values, then the links' (which win; clashes are reported).
func devEnv(base []string, file map[string]string, links map[string]string) (env []string, clashes []string) {
	m := map[string]string{}
	var order []string
	set := func(k, v string) {
		if _, ok := m[k]; !ok {
			order = append(order, k)
		}
		m[k] = v
	}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			set(k, v)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(file)) {
		set(k, file[k])
	}
	for _, k := range slices.Sorted(maps.Keys(links)) {
		if _, ok := file[k]; ok {
			clashes = append(clashes, k)
		}
		set(k, links[k])
	}
	for _, k := range order {
		env = append(env, k+"="+m[k])
	}
	return env, clashes
}

// cmdDevRun: flotila dev [-a APP] [-role readonly|readwrite] [-ttl 1h]
// [-env-file FILE] [-reason R] -- CMD ARGS...
func cmdDevRun(args []string) error {
	a := newAppFlags("dev", false)
	fs := a.fs
	role := fs.String("role", "readonly", "readonly or readwrite (the project's admins)")
	ttl := fs.Duration("ttl", time.Hour, "how long the credentials last (15m-24h)")
	envFile := fs.String("env-file", "", "a .env file with local values to add (the links' variables win)")
	sf := addSessionFlags(fs)
	var cmdArgs []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, cmdArgs = args[:i], args[i+1:]
	}
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if len(cmdArgs) == 0 {
		cmdArgs = fs.Args()
	} else if fs.NArg() > 0 {
		return usagef("dev: unexpected %q before --", fs.Arg(0))
	}
	if len(cmdArgs) == 0 {
		return errArgs
	}
	if *role != "readonly" && *role != "readwrite" {
		return usagef("dev: -role readonly or readwrite")
	}
	if *ttl < 15*time.Minute || *ttl > 24*time.Hour {
		return usagef("dev: -ttl 15m to 24h")
	}
	var fileEnv map[string]string
	if *envFile != "" {
		b, err := os.ReadFile(*envFile)
		if err != nil {
			return err
		}
		r := dotenv.Parse(b)
		if err := r.Err(); err != nil {
			return fmt.Errorf("%s: %w", *envFile, err)
		}
		fileEnv = r.Env()
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var got struct {
		App app.App `json:"app"`
	}
	if err := c.doJSON("GET", appPath(id), nil, &got); err != nil {
		return err
	}
	reason := sf.apply()

	// Signals are caught from here until the credentials are revoked
	// (signal.Stop is deferred first, so it runs last): an interrupt while
	// they are made, or a second Ctrl-C during the revocation, must not
	// leave users behind. While the command runs, Ctrl-C reaches it from
	// the terminal (same process group); SIGTERM and SIGHUP are passed on.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	interrupted := func() bool {
		select {
		case <-sigs:
			return true
		default:
			return false
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type opened struct {
		base, user string
	}
	var made []opened
	defer func() {
		cancel()
		for _, o := range made {
			if _, _, err := c.do("DELETE", o.base+"/"+url.PathEscape(o.user), nil); err != nil {
				fmt.Fprintf(os.Stderr, "revoking %s: %v (it expires by itself)\n", o.user, err)
			} else {
				fmt.Fprintf(os.Stderr, "Revoked %s\n", o.user)
			}
		}
	}()
	conns := map[string]devConn{}
	linkEnv := map[string]string{}
	links := slices.Clone(got.App.Databases)
	sort.SliceStable(links, func(i, j int) bool { return links[i].DB < links[j].DB })
	for _, l := range links {
		name := strings.ReplaceAll(l.DB, app.Sep, "/")
		if !slices.Contains(devCredKinds, l.Kind) {
			fmt.Fprintf(os.Stderr, "Skipped %s (%s): no temporary credentials for %s (postgres, mysql and mariadb only)\n", name, l.Kind, l.Kind)
			continue
		}
		if l.Database != "" {
			fmt.Fprintf(os.Stderr, "Skipped %s: temporary credentials are for its main database, the link uses %s\n", name, l.Database)
			continue
		}
		conn, ok := conns[l.DB]
		if !ok {
			if interrupted() {
				return errors.New("interrupted")
			}
			// A reason or an approved grant first (protected environments),
			// so no credential waits for it or is made in vain.
			if err := c.sessionReady("addons", l.DB, sf); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			base := "/api/addons/" + url.PathEscape(l.DB) + "/temp-credentials"
			var cred struct {
				Credential struct {
					User    string    `json:"user"`
					Expires time.Time `json:"expires"`
				} `json:"credential"`
				Password   string            `json:"password"`
				Connection map[string]string `json:"connection"`
			}
			if err := c.doJSON("POST", base, map[string]any{"role": *role, "ttl_minutes": int(ttl.Minutes()), "reason": reason}, &cred); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			made = append(made, opened{base, cred.Credential.User})
			addrc := make(chan net.Addr, 1)
			errc := make(chan error, 1)
			pargs := []string{l.DB, "-p", "0", "-minutes", strconv.Itoa(*sf.minutes)}
			if *sf.noWait {
				pargs = append(pargs, "-no-wait")
			}
			go func() { errc <- serveProxy(ctx, pargs, func(a net.Addr) { addrc <- a }, true) }()
			var addr net.Addr
			select {
			case addr = <-addrc:
			case err := <-errc:
				return fmt.Errorf("%s: %w", name, err)
			case <-sigs:
				return errors.New("interrupted")
			}
			go func() { // a tunnel that fails later says so
				if err := <-errc; err != nil && ctx.Err() == nil {
					fmt.Fprintf(os.Stderr, "flotila dev: tunnel to %s closed: %v\n", name, err)
				}
			}()
			conn = devConn{Kind: l.Kind, User: cred.Credential.User, Password: cred.Password,
				Database: cred.Connection["database"], Local: addr.String()}
			conns[l.DB] = conn
			fmt.Fprintf(os.Stderr, "%s (%s): %s user %s on %s until %s\n", name, l.Kind, *role, conn.User, conn.Local,
				cred.Credential.Expires.Local().Format("15:04 Jan 2"))
		}
		if l.Pooled || l.Replica {
			fmt.Fprintf(os.Stderr, "  note: the app's link goes through the %s; the tunnel reaches the primary\n",
				map[bool]string{true: "pooler", false: "read-only replicas"}[l.Pooled])
		}
		vars, err := devLinkEnv(l, conn)
		if err != nil {
			return err
		}
		maps.Copy(linkEnv, vars)
	}
	env, clashes := devEnv(os.Environ(), fileEnv, linkEnv)
	if lines := slices.Sorted(maps.Keys(linkEnv)); len(lines) > 0 {
		fmt.Fprintf(os.Stderr, "Set: %s\n", strings.Join(lines, ", "))
	} else {
		fmt.Fprintln(os.Stderr, "No database variables set (no linked database with temporary credentials).")
	}
	if len(fileEnv) > 0 {
		fmt.Fprintf(os.Stderr, "From %s: %s\n", *envFile, strings.Join(slices.Sorted(maps.Keys(fileEnv)), ", "))
	}
	if len(clashes) > 0 {
		fmt.Fprintf(os.Stderr, "  %s from %s replaced by the link\n", strings.Join(clashes, ", "), *envFile)
	}

	cmd := exec.Command(cmdArgs[0], cmdArgs[1:]...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if interrupted() {
		return errors.New("interrupted")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				if s != os.Interrupt {
					cmd.Process.Signal(s)
				} // an interrupt from the terminal reached the command too
			case <-done:
				return
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if code := ee.ExitCode(); code > 0 {
			return exitCode(code)
		}
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return exitCode(128 + int(ws.Signal())) // as a shell reports it
		}
		return exitCode(1)
	}
	return err
}
