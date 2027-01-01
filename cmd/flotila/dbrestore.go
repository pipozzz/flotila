package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// cmdDBRestore: flotila addon restore DB SNAPSHOT|latest -table T[,T...]
// [-original [-replace]] [-from DB] [-copy] [-nowait] restores chosen
// tables of a backup; -all replaces the whole database with it; -list prints
// the tables a snapshot holds.
func cmdDBRestore(args []string) error {
	fs := flag.NewFlagSet("addon restore", flag.ContinueOnError)
	var tables []string
	fs.Func("table", "a table to restore (repeat, or comma-separated; postgres: [schema.]table)", func(v string) error {
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				tables = append(tables, t)
			}
		}
		return nil
	})
	all := fs.Bool("all", false, "restore the whole backup over the database (asks first)")
	skipBackup := fs.Bool("skip-backup", false, "with -all: do not back up the current data first")
	yes := fs.Bool("yes", false, "with -all: do not ask")
	list := fs.Bool("list", false, "print the tables the snapshot holds")
	original := fs.Bool("original", false, "restore under the tables' own names (default: <table>_restored_<time>)")
	replace := fs.Bool("replace", false, "with -original: replace the rows of the existing tables (backed up first)")
	from := fs.String("from", "", "the database whose backup it is (default DB; same kind)")
	cp := fs.Bool("copy", false, "the snapshot in the second repository")
	database := fs.String("database", "", "with -table or -list: the database inside the add-on that holds them (default: the main one)")
	nowait := fs.Bool("nowait", false, "start it and return")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 || (!*list && !*all && len(tables) == 0) {
		return usagef("addon restore: want DB SNAPSHOT|latest -table T [-table T] [-original [-replace]] [-from DB] [-copy] [-nowait], DB SNAPSHOT -all, or DB SNAPSHOT -list")
	}
	if *all && (*list || *original || *replace || len(tables) > 0) {
		return usagef("addon restore: -all restores everything: no -table, -original, -replace or -list with it")
	}
	if *skipBackup && !*all {
		return usagef("addon restore: -skip-backup goes with -all")
	}
	if *all && *database != "" {
		return usagef("addon restore: -all restores every database of the add-on: no -database with it")
	}
	if *replace && !*original {
		return usagef("addon restore: -replace needs -original")
	}
	id, snap := dashID(pos[0]), pos[1]
	src := id
	if *from != "" {
		src = dashID(*from)
	}
	repo := ""
	if *cp {
		repo = "copy"
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	base := "/api/addons/" + url.PathEscape(id)
	if snap == "latest" {
		q := ""
		if repo != "" {
			q = "?repo=copy"
		} else if src != id {
			q = "?from=" + url.QueryEscape(src)
		}
		var snaps []struct {
			ID         string `json:"id"`
			PreRestore bool   `json:"pre_restore"`
		}
		if err := c.doJSON("GET", base+"/backups"+q, nil, &snaps); err != nil {
			return err
		}
		for _, s := range snaps {
			if !s.PreRestore {
				snap = s.ID
				break
			}
		}
		if snap == "latest" {
			return fmt.Errorf("addon restore: %s has no backups", src)
		}
	}
	if *list {
		q := url.Values{}
		if repo != "" {
			q.Set("repo", repo)
		}
		if src != id {
			q.Set("from", src)
		}
		if *database != "" {
			q.Set("database", *database)
		}
		var out struct {
			Tables []string `json:"tables"`
		}
		path := base + "/backups/" + url.PathEscape(snap) + "/tables"
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		if err := c.doJSON("GET", path, nil, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		for _, t := range out.Tables {
			fmt.Println(t)
		}
		return nil
	}
	body := map[string]any{"snapshot": snap, "repo": repo}
	if *all {
		if !*yes {
			label := strings.ReplaceAll(id, "--", "/")
			before := "The current data is backed up first."
			if *skipBackup {
				before = "What was written since is lost: -skip-backup."
			}
			sayf("This replaces the data of %s with the backup %s of %s.\n%s\nType %s to restore it: ",
				label, shortSnap(snap), strings.ReplaceAll(src, "--", "/"), before, label)
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if strings.TrimSpace(line) != label {
				return errors.New("not restored")
			}
		}
		body["skip_backup"] = *skipBackup
	} else {
		body["tables"] = tables
		if *database != "" {
			body["database"] = *database
		}
	}
	if src != id {
		body["from"] = src
	}
	if *original {
		body["target"] = "original"
		body["replace"] = *replace
	}
	var out struct {
		RestoreID string `json:"restore_id"`
		Tables    []struct {
			Table string `json:"table"`
			As    string `json:"as"`
		} `json:"tables"`
		PreRestoreTag string `json:"pre_restore_tag"`
	}
	if err := c.doJSON("POST", base+"/restore", body, &out); err != nil {
		return err
	}
	for _, t := range out.Tables {
		sayf("%s -> %s\n", t.Table, t.As)
	}
	if out.PreRestoreTag != "" {
		what := "live tables are"
		if *all {
			what = "current data is"
		}
		sayf("the %s backed up first (tag %s)\n", what, out.PreRestoreTag)
	}
	sayf("restore %s started\n", out.RestoreID)
	if *nowait {
		if *asJSON {
			return c.printAnswer()
		}
		return nil
	}
	for deadline := time.Now().Add(2 * time.Hour); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		var st struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Logs   string `json:"logs"`
		}
		if err := c.doJSON("GET", base+"/restore", nil, &st); err != nil {
			return err
		}
		if st.ID != out.RestoreID {
			continue
		}
		switch st.Status {
		case "succeeded":
			sayf("%s", restoreSummary(st.Logs))
			say("restore succeeded")
			if *asJSON {
				return c.printAnswer()
			}
			return nil
		case "failed":
			fmt.Fprint(os.Stderr, st.Logs)
			return fmt.Errorf("restore %s failed", out.RestoreID)
		}
	}
	return fmt.Errorf("restore %s still running; see the Backups tab", out.RestoreID)
}

// restoreSummary keeps the "flotila: table ..." lines of a restore's log.
func restoreSummary(logs string) string {
	var b strings.Builder
	for _, l := range strings.Split(logs, "\n") {
		if strings.HasPrefix(l, "flotila: table ") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

// dashID turns p/e/name into p--e--name.
func dashID(id string) string {
	if strings.Count(id, "/") == 2 {
		return strings.ReplaceAll(id, "/", "--")
	}
	return id
}
