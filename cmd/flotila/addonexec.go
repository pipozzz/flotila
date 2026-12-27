package main

import (
	"flag"
	"net/url"
	"os"
	"slices"

	"golang.org/x/term"
)

// addonExec: flotila addon exec DB [-i INSTANCE] [-reason R] [-- CMD...], a
// shell or a command in an add-on's primary instance (admins).
func addonExec(args []string) error {
	fs := flag.NewFlagSet("addon exec", flag.ContinueOnError)
	inst := fs.String("i", "", "instance (default: the primary)")
	sf := addSessionFlags(fs)
	var cmd []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, cmd = args[:i], runCommand(args[i+1:])
	}
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	switch {
	case len(pos) == 0:
		return errArgs
	case len(pos) > 1:
		return usagef("addon exec: want DB [-- CMD]; the command goes after --")
	}
	id := dashID(pos[0])
	c, err := newClient()
	if err != nil {
		return err
	}
	if err := c.sessionReady("addons", id, sf); err != nil {
		return err
	}
	q, kind := execQuery(*inst, cmd)
	return c.terminal("/api/addons/"+url.PathEscape(id)+"/exec?"+q.Encode(), kind)
}

// execQuery is exec's query for a command (none: a shell) in an instance.
func execQuery(alloc string, cmd []string) (url.Values, sessionKind) {
	q, kind := url.Values{}, shellSession
	if alloc != "" {
		q.Set("alloc", alloc)
	}
	if len(cmd) > 0 {
		q["cmd"], kind = cmd, commandTTY
		// In a pipe or a script: the output as it is, stderr apart.
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
			q.Set("tty", "false")
			kind = commandPipe
		}
	}
	return q, kind
}
