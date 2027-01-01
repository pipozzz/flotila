package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// cliStorage is GET /api/shared-storage.
type cliStorage struct {
	Configured bool             `json:"configured"`
	Status     string           `json:"status"`
	Problems   []string         `json:"problems"`
	Bucket     string           `json:"bucket"`
	Primary    string           `json:"primary"`
	Servers    []string         `json:"servers"`
	Installed  []cliStorageHost `json:"installed"`
	Members    []struct {
		Name string `json:"name"`
		Host string `json:"host"`
		Role string `json:"role"`
	} `json:"members"`
	Update *struct {
		Status string   `json:"status"`
		Now    string   `json:"now"`
		Done   []string `json:"done"`
	} `json:"update"`
	Nodes []struct {
		Name  string `json:"name"`
		Ready bool   `json:"ready"`
	} `json:"nodes"`
	Volumes []struct {
		Name    string `json:"name"`
		Label   string `json:"label"`
		State   string `json:"state"`
		App     string `json:"app"`
		Service string `json:"service"`
		Volume  string `json:"volume"`
		Bytes   *int64 `json:"bytes"`
		Holders []struct {
			State    string `json:"state"`
			NodeName string `json:"node_name"`
		} `json:"holders"`
	} `json:"volumes"`
	Backup *struct {
		Bucket string `json:"bucket"`
		Files  bool   `json:"files"`
	} `json:"backup"`
	Copy *struct {
		LastOK *struct {
			Finished time.Time `json:"finished"`
		} `json:"last_ok"`
	} `json:"copy"`
}

type cliStorageHost struct {
	Updates         *int64    `json:"updates"` // nil: not known
	UpdatesSecurity int64     `json:"updates_security"`
	Reboot          bool      `json:"reboot"`
	Name            string    `json:"name"`
	Address         string    `json:"address"`
	State           string    `json:"state"`
	Role            string    `json:"role"`
	DiskFree        int64     `json:"disk_free"`
	DiskSize        int64     `json:"disk_size"`
	LastBackup      time.Time `json:"last_backup"`
}

// cmdStorage: flotila storage [status], primary SERVER, add ADDRESS, remove
// SERVER, backup, copy (admin): the cluster's shared storage.
func cmdStorage(args []string) error {
	fs := flag.NewFlagSet("storage", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "remove, update: do not ask")
	force := fs.Bool("force", false, "remove: even the only server that has all the data")
	asJSON := jsonFlag(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	sub, arg := "status", ""
	if len(pos) > 0 {
		sub = pos[0]
	}
	if len(pos) > 1 {
		arg = pos[1]
	}
	want := map[string]int{"status": 1, "primary": 2, "add": 2, "remove": 2, "update": 1, "backup": 1, "copy": 1}[sub]
	if want == 0 || max(len(pos), 1) != want {
		return errArgs
	}
	if *force && sub != "remove" || *yes && sub != "remove" && sub != "update" {
		return usagef("storage %s: -force is for storage remove, -yes for remove and update", sub)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	const path = "/api/shared-storage"
	server := path + "/servers/" + url.PathEscape(arg)
	done := ""
	switch sub {
	case "status":
		var s cliStorage
		if err := c.getJSON(path, &s); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		return printStorage(&s, time.Now())
	case "add":
		var out struct{ Name, Command string }
		if err := c.doJSON("POST", path+"/servers", map[string]any{"address": arg}, &out); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Fprintf(os.Stderr, "%s: run this on %s as root within a day. It lets a machine into the cluster: keep it to yourself.\n", out.Name, arg)
		fmt.Println(out.Command)
		return nil
	case "primary":
		if _, _, err := c.do("POST", server+"/primary", nil); err != nil {
			return err
		}
		done = arg + " is the primary"
	case "remove":
		if !*yes && !confirmPrompt("Remove "+arg+"? Its database stops; its data stays on the machine.") {
			return fmt.Errorf("not removed")
		}
		if *force {
			server += "?force=true"
		}
		if _, _, err := c.do("DELETE", server, nil); err != nil {
			return err
		}
		done = arg + " removed"
	case "update":
		if !*yes && !confirmPrompt("Update the database servers' packages? One after the other, each restarts when it has to; the primary changes, and volumes wait for a few seconds.") {
			return fmt.Errorf("not updated")
		}
		if _, _, err := c.do("POST", path+"/update", nil); err != nil {
			return err
		}
		done = "the database servers are being updated, one at a time; flotila storage shows how far it is"
	case "backup":
		if _, _, err := c.do("POST", path+"/backup", nil); err != nil {
			return err
		}
		done = "the metadata is being backed up; flotila storage shows when it is done"
	case "copy":
		if _, _, err := c.do("POST", path+"/copy", nil); err != nil {
			return err
		}
		done = "the files are being copied; flotila storage shows when it is done"
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Println(done)
	return nil
}

func printStorage(s *cliStorage, now time.Time) error {
	if !s.Configured {
		fmt.Println("shared storage is not set up: the Shared storage page does it, https://flotila.dev/guide/shared-storage")
		return nil
	}
	ready := 0
	for _, n := range s.Nodes {
		if n.Ready {
			ready++
		}
	}
	fmt.Printf("status   %s\nbucket   %s\nnodes    %d of %d can mount\n", s.Status, s.Bucket, ready, len(s.Nodes))
	hosts := s.Installed
	if len(hosts) == 0 { // the owner's own Postgres
		for _, a := range s.Servers {
			h := cliStorageHost{Name: a, Address: a, State: "unknown"}
			for _, m := range s.Members {
				if m.Host == a {
					h.Name, h.State, h.Role = m.Name, "running", m.Role
				}
			}
			hosts = append(hosts, h)
		}
	}
	when := func(t time.Time) string {
		if t.IsZero() {
			return "none yet"
		}
		return ago(t, now)
	}
	var last time.Time
	for _, h := range hosts {
		if h.LastBackup.After(last) {
			last = h.LastBackup
		}
	}
	if s.Backup == nil {
		fmt.Println("backup   none")
	} else {
		fmt.Printf("backup   metadata %s", when(last))
		if s.Backup.Files {
			var t time.Time
			if s.Copy != nil && s.Copy.LastOK != nil {
				t = s.Copy.LastOK.Finished
			}
			fmt.Printf(", files %s", when(t))
		}
		fmt.Printf(", in %s\n", s.Backup.Bucket)
	}
	if u := s.Update; u != nil && u.Status == "running" {
		at := "waiting for the next server"
		if u.Now != "" {
			at = u.Now
		}
		fmt.Printf("update   %s, %d of %d done\n", at, len(u.Done), len(hosts))
	}
	for _, p := range s.Problems {
		fmt.Printf("problem  %s\n", p)
	}
	fmt.Println()
	tw := newTable(os.Stdout)
	fmt.Fprintln(tw, "SERVER\tADDRESS\tSTATE\tROLE\tDISK FREE\tUPDATES")
	for _, h := range hosts {
		role, disk := h.Role, "-"
		if h.Address == s.Primary {
			role = "primary"
		} else if role == "primary" || role == "leader" {
			role = "replica" // its report is from before a change
		}
		if h.DiskSize > 0 {
			disk = schemaSize(h.DiskFree) + " of " + schemaSize(h.DiskSize)
		}
		updates := "-"
		if h.Updates != nil {
			updates = fmt.Sprint(*h.Updates)
			if h.UpdatesSecurity > 0 {
				updates += fmt.Sprintf(" (%d security)", h.UpdatesSecurity)
			}
		}
		if h.Reboot {
			updates += ", restart needed"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", h.Name, h.Address, h.State, orDash(role), disk, updates)
	}
	if err := tw.Flush(); err != nil || len(s.Volumes) == 0 {
		return err
	}
	fmt.Println()
	fmt.Fprintln(tw, "VOLUME\tUSED BY\tSIZE\tSTATE\tON")
	for _, v := range s.Volumes {
		used, size := v.Label, "-"
		if v.App != "" {
			used = strings.ReplaceAll(v.App, "--", "/") + " " + v.Service + ":" + v.Volume
		}
		if v.Bytes != nil {
			size = schemaSize(*v.Bytes)
		}
		var on []string
		for _, h := range v.Holders {
			if h.State != "idle" {
				on = append(on, h.NodeName)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", v.Name, used, size, v.State, orDash(strings.Join(on, ", ")))
	}
	return tw.Flush()
}
