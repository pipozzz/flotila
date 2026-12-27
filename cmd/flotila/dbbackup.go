package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// cmdDBBackup: flotila addon backup DB [-pin] [-note TEXT] runs the backup
// now (pinned: retention keeps its snapshots); flotila addon pin|unpin DB
// SNAPSHOT pins or unpins a snapshot that exists.
func cmdDBBackup(sub string, args []string) error {
	fs := flag.NewFlagSet("addon "+sub, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	pin := fs.Bool("pin", false, "pin the backup's snapshots (retention keeps them)")
	note := fs.String("note", "", "why it is pinned")
	cp := fs.Bool("copy", false, "the snapshot in the second repository")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	want := 1
	if sub != "backup" {
		want = 2
	}
	if len(pos) != want {
		if sub == "backup" {
			return usagef("addon backup: want DB [-pin] [-note TEXT]")
		}
		return usagef("db %s: want DB SNAPSHOT [-copy]", sub)
	}
	id := pos[0]
	if strings.Count(id, "/") == 2 {
		id = strings.ReplaceAll(id, "/", "--")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(id) + "/backups"
	repo := ""
	if *cp {
		repo = "copy"
	}
	switch sub {
	case "backup":
		var out struct {
			Job string `json:"job"`
		}
		if err := c.doJSON("POST", base, map[string]any{"pin": *pin, "note": *note}, &out); err != nil {
			return err
		}
		if *pin {
			sayf("backup of %s started (%s); its snapshots are pinned when it ends\n", id, out.Job)
		} else {
			sayf("backup of %s started\n", id)
		}
	case "pin":
		var out struct {
			Snapshot string `json:"snapshot"`
		}
		if err := c.doJSON("POST", base+"/"+url.PathEscape(pos[1])+"/pin", map[string]any{"note": *note, "repo": repo}, &out); err != nil {
			return err
		}
		sayf("pinned %s of %s\n", out.Snapshot, id)
	case "unpin":
		q := ""
		if repo != "" {
			q = "?repo=" + repo
		}
		if _, _, err := c.do("DELETE", base+"/"+url.PathEscape(pos[1])+"/pin"+q, nil); err != nil {
			return err
		}
		sayf("unpinned %s of %s; retention applies to it again\n", pos[1], id)
	}
	if *asJSON {
		return c.printAnswer()
	}
	return nil
}
