package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// cmdDBConnect: flotila addon connect DB [-rw] [-ttl MIN] [-m REASON]
// [-database NAME] [-print] makes a temporary credential, tunnels the database to a local
// port and opens psql or mysql with it; the credential is revoked when
// the client exits (-print: shows the connection and waits for Ctrl-C).
func cmdDBConnect(args []string) error {
	fs := flag.NewFlagSet("addon connect", flag.ContinueOnError)
	rw := fs.Bool("rw", false, "a readwrite user (the project's admins); default readonly")
	ttl := fs.Int("ttl", 60, "minutes the credential lasts (15-1440)")
	reason := fs.String("m", "", "why (in the event log)")
	database := fs.String("database", "", "one inside the add-on that an app has for itself; default its main one")
	printOnly := fs.Bool("print", false, "print the connection and keep the tunnel open instead of starting a client")
	keep := fs.Bool("keep", false, "do not revoke the credential on exit (it expires by itself)")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("addon connect: want DB (project/environment/name)")
	}
	id := pos[0]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	role := "readonly"
	if *rw {
		role = "readwrite"
	}
	var cred struct {
		Credential struct {
			User    string    `json:"user"`
			Expires time.Time `json:"expires"`
		} `json:"credential"`
		Password   string            `json:"password"`
		Connection map[string]string `json:"connection"`
	}
	base := "/api/addons/" + url.PathEscape(id) + "/temp-credentials"
	if *reason != "" && os.Getenv(reasonEnv) == "" {
		os.Setenv(reasonEnv, *reason) // also the session reason a lockdown asks admins for
	}
	if err := c.doJSON("POST", base, map[string]any{"role": role, "ttl_minutes": *ttl, "reason": *reason, "database": *database}, &cred); err != nil {
		return err
	}
	user, pw := cred.Credential.User, cred.Password
	fmt.Fprintf(os.Stderr, "Temporary %s user %s until %s\n", role, user, cred.Credential.Expires.Local().Format("15:04 Jan 2"))
	if !*keep {
		defer func() {
			if _, _, err := c.do("DELETE", base+"/"+url.PathEscape(user), nil); err != nil {
				fmt.Fprintf(os.Stderr, "revoking %s: %v (it expires by itself)\n", user, err)
			} else {
				fmt.Fprintf(os.Stderr, "Revoked %s\n", user)
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	addrc := make(chan net.Addr, 1)
	errc := make(chan error, 1)
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { errc <- serveProxy(pctx, []string{pos[0], "-p", "0"}, func(a net.Addr) { addrc <- a }, true) }()
	var addr net.Addr
	select {
	case addr = <-addrc:
	case err := <-errc:
		return err
	}
	host, port, _ := net.SplitHostPort(addr.String())
	dbName := cred.Connection["database"]
	kind := "postgres"
	if strings.HasPrefix(cred.Connection["url"], "mysql") || strings.HasPrefix(cred.Connection["url"], "mariadb") {
		kind = "mysql"
	}
	var cmd *exec.Cmd
	if !*printOnly {
		if cmd = dbClient(kind, host, port, user, pw, dbName); cmd == nil {
			fmt.Fprintf(os.Stderr, "%s is not installed here: use the URL below with a client of yours, or flotila addon query.\n",
				map[string]string{"postgres": "psql", "mysql": "mysql (or mariadb)"}[kind])
		}
	}
	if cmd == nil {
		scheme := map[string]string{"postgres": "postgres", "mysql": "mysql"}[kind]
		fmt.Printf("%s://%s:%s@%s/%s\n", scheme, user, pw, net.JoinHostPort(host, port), dbName)
		fmt.Fprintln(os.Stderr, "Connected through the tunnel until Ctrl-C.")
		<-ctx.Done()
		return nil
	}
	stop() // Ctrl-C belongs to the client now
	signal.Ignore(os.Interrupt)
	defer signal.Reset(os.Interrupt)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// dbClient is psql or mysql/mariadb for the tunnel, nil when none is
// installed.
func dbClient(kind, host, port, user, pw, db string) *exec.Cmd {
	if kind == "postgres" {
		if p, err := exec.LookPath("psql"); err == nil {
			cmd := exec.Command(p, "-h", host, "-p", port, "-U", user, "-d", db)
			cmd.Env = append(os.Environ(), "PGPASSWORD="+pw)
			return cmd
		}
		return nil
	}
	for _, name := range []string{"mysql", "mariadb"} {
		if p, err := exec.LookPath(name); err == nil {
			cmd := exec.Command(p, "-h", host, "-P", port, "--protocol=tcp", "-u", user, db)
			cmd.Env = append(os.Environ(), "MYSQL_PWD="+pw)
			return cmd
		}
	}
	return nil
}
