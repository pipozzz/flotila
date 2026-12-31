package main

import (
	"errors"
	"strings"
	"time"
)

// appsMoveVolumes: flotila apps move-volumes [-a] APP [-s SVC] -to shared|node.
func appsMoveVolumes(args []string) error {
	a := newAppFlags("apps move-volumes", false)
	svc := a.fs.String("s", "", "service (default: the only one with volumes)")
	to := a.fs.String("to", "", "shared (shared storage) or node (a node's disk)")
	empty := a.fs.Bool("empty", false, "start on new, empty volumes: the data stays behind (admin)")
	replace := a.fs.Bool("replace", false, "overwrite volumes left on the target (admin)")
	wait := a.fs.Bool("wait", false, "wait until the files are copied")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		*a.app = pos[0]
	} else if len(pos) > 1 {
		return errArgs
	}
	if *to != "shared" && *to != "node" {
		return usagef("-to shared or -to node")
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	type move struct {
		ID, Service, Status, Error string
	}
	var rec struct {
		App struct {
			Services []struct {
				Name    string
				Volumes []struct{ Name, From string }
			}
			VolumeMove *move `json:"volume_move"`
		}
	}
	if *svc == "" {
		if err := c.doJSON("GET", appPath(id, ""), nil, &rec); err != nil {
			return err
		}
		var with []string
		for _, s := range rec.App.Services {
			for _, v := range s.Volumes {
				if v.From == "" {
					with = append(with, s.Name)
					break
				}
			}
		}
		if len(with) != 1 {
			return usagef("-s SERVICE: the app has %d services with volumes (%s)", len(with), strings.Join(with, ", "))
		}
		*svc = with[0]
	}
	if err := c.doJSON("POST", appPath(id, "/volumes/move"), map[string]any{"service": *svc, "to": *to, "empty": *empty, "replace": *replace}, nil); err != nil {
		return err
	}
	if *asJSON && !*wait {
		return c.printAnswer()
	}
	sayf("moving the volumes of %s to %s; the service is stopped until the copy is done\n", *svc, map[string]string{"shared": "shared storage", "node": "a node's disk"}[*to])
	for *wait {
		rec.App.VolumeMove = nil
		if err := c.doJSON("GET", appPath(id, ""), nil, &rec); err != nil {
			return err
		}
		switch m := rec.App.VolumeMove; {
		case m == nil || m.Status == "done":
			sayf("moved\n")
			if *asJSON {
				return c.printAnswer()
			}
			return nil
		case m.Status == "failed":
			return errors.New("the volumes stay where they were: " + m.Error)
		}
		time.Sleep(3 * time.Second)
	}
	return nil
}
