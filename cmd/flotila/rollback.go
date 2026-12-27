package main

// flotila rollback, and r in the terminal UI: a git app deploys an earlier
// build again, an app that runs an image goes back to the image of its
// newest earlier deploy with another one, as the web UI does.

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/tui"
)

// rollbackTarget is where a rollback of the app goes: to build, else ("")
// to what ran before.
func (c *client) rollbackTarget(id, build string) (to tui.RollbackTo, err error) {
	var cur struct {
		App app.App `json:"app"`
	}
	if err := c.getJSON(appPath(id), &cur); err != nil {
		return to, err
	}
	src := cur.App.Source
	switch {
	case src != nil && src.FromApp != "":
		return to, fmt.Errorf("the app deploys the builds of %s (source.from_app): roll that app back", slashed(src.FromApp))
	case src != nil && build != "":
		return tui.RollbackTo{Build: build}, nil
	case src != nil:
		return c.previousBuild(id, cur.App.Image)
	case build != "":
		return to, errors.New("the app runs an image and has no builds: flotila rollback without BUILD, or flotila deploy -image IMAGE")
	}
	var ds []cliDeploy // newest first
	if err := c.getJSON(appPath(id, "/deploys"), &ds); err != nil {
		return to, err
	}
	at := 0
	for i, d := range ds {
		if d.Current {
			at = i
			break
		}
	}
	for i := at + 1; i < len(ds); i++ {
		if d := ds[i]; d.Image != "" && d.Image != ds[at].Image {
			return tui.RollbackTo{Image: d.Image, Deploy: d.Seq}, nil
		}
	}
	return to, errors.New("no earlier deploy with another image is recorded (flotila deploys lists them; flotila deploy -image IMAGE deploys any)")
}

// previousBuild: the newest successful build older than the one running.
func (c *client) previousBuild(id, image string) (to tui.RollbackTo, err error) {
	var bs []struct {
		ID, Status, Image string
	}
	if err := c.getJSON(appPath(id, "/builds"), &bs); err != nil {
		return to, err
	}
	seen := false
	for _, b := range bs { // newest first
		if b.Image == image {
			seen = true
			continue
		}
		if seen && b.Status == "succeeded" {
			return tui.RollbackTo{Build: b.ID, Image: b.Image}, nil
		}
	}
	return to, errors.New("no earlier successful build")
}

// rollbackRequest is the API call that goes back.
func rollbackRequest(id string, to tui.RollbackTo) (method, path string, body any) {
	if to.Build != "" {
		return "POST", appPath(id, "/builds/"+url.PathEscape(to.Build)+"/deploy"), nil
	}
	return "PATCH", appPath(id), map[string]string{"image": to.Image}
}

func cmdRollback(args []string) error {
	a := newAppFlags("rollback", false)
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return errArgs
	}
	id, err := a.appID()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	build := ""
	if len(pos) == 1 {
		build = pos[0]
	}
	to, err := c.rollbackTarget(id, build)
	if err != nil {
		return err
	}
	method, path, body := rollbackRequest(id, to)
	if err := c.doJSON(method, path, body, nil); err != nil {
		return err
	}
	if *asJSON {
		return c.printAnswer()
	}
	fmt.Printf("Rolling %s back to %s: %s\n", slashed(id), plain(to.String()), deployedMsg(c.last))
	return nil
}
