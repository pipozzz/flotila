package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

// cmdDBBackup: flotila addon backup DB [-pin] [-note TEXT] runs the backup
// now (pinned: retention keeps its snapshots); flotila addon pin|unpin DB
// SNAPSHOT pins or unpins a snapshot that exists.
func cmdDBBackup(sub string, args []string) error {
	fs := flag.NewFlagSet("addon "+sub, flag.ContinueOnError)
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
		return usagef("addon %s: want DB SNAPSHOT [-copy]", sub)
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

// cmdDBBackups: flotila addon backups DB [-copy] lists the snapshots, the
// newest first.
func cmdDBBackups(args []string) error {
	fs := flag.NewFlagSet("addon backups", flag.ContinueOnError)
	cp := fs.Bool("copy", false, "the snapshots in the second repository")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usagef("addon backups: want DB [-copy]")
	}
	id := dashID(pos[0])
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/addons/" + url.PathEscape(id) + "/backups"
	if *cp {
		path += "?repo=copy"
	}
	var snaps []struct {
		ID         string    `json:"id"`
		Time       time.Time `json:"time"`
		Size       int64     `json:"size"`
		Pinned     bool      `json:"pinned"`
		PreRestore bool      `json:"pre_restore"`
		Pin        struct {
			Note string `json:"note"`
		} `json:"pin"`
	}
	if err := c.doJSON("GET", path, nil, &snaps); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	if len(snaps) == 0 {
		sayf("no backups of %s yet: flotila addon backup %s\n", pos[0], pos[0])
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SNAPSHOT\tTIME\tSIZE\tNOTE")
	for _, s := range snaps {
		var note []string
		if s.PreRestore {
			note = append(note, "before a restore")
		}
		if s.Pinned {
			note = append(note, strings.TrimSuffix("pinned: "+s.Pin.Note, ": "))
		}
		size := "-"
		if s.Size > 0 {
			size = schemaSize(s.Size)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", shortSnap(s.ID), s.Time.Local().Format("2006-01-02 15:04"), size, strings.Join(note, ", "))
	}
	return tw.Flush()
}

// shortSnap is a snapshot's short ID, as the UI shows it.
func shortSnap(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
