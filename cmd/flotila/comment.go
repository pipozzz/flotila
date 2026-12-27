package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// commentItem: one comment of GET /api/comments/{kind}/{id}.
type commentItem struct {
	ID        int       `json:"id"`
	By        string    `json:"by"`
	Time      time.Time `json:"time"`
	Edited    time.Time `json:"edited"`
	Text      string    `json:"text"`
	Deleted   bool      `json:"deleted"`
	DeletedBy string    `json:"deleted_by"`
	Source    string    `json:"source"`
}

type commentThread struct {
	Label    string        `json:"label"`
	Count    int           `json:"count"`
	Max      int           `json:"max"`
	Comments []commentItem `json:"comments"`
}

const commentUsage = "usage: flotila comment [-a APP] -deploy SEQ|-build ID | -approval ID | -incident ID [-edit N|-delete N] [-json] [TEXT|-]"

// cmdComment: flotila comment lists a thread, or adds, edits or deletes a
// comment on a deploy, build, approval or incident.
func cmdComment(args []string) error {
	a := newAppFlags("comment", false)
	a.quiet = true
	deploy := a.fs.Int("deploy", 0, "a deploy of the app, by its number (the Deploys tab)")
	build := a.fs.String("build", "", "a build of the app, by its ID")
	approval := a.fs.String("approval", "", "an approval request, by its ID")
	incident := a.fs.String("incident", "", "an incident, by its ID")
	edit := a.fs.Int("edit", 0, "edit your comment N to TEXT")
	del := a.fs.Int("delete", 0, "delete comment N (yours, or any as an admin of the project)")
	asJSON := jsonFlag(a.fs)
	pos, err := parseInterleaved(a.fs, args)
	if err != nil {
		return err
	}
	kind, id := "", ""
	set := 0
	if *deploy > 0 || *build != "" {
		app, err := a.appID()
		if err != nil {
			return err
		}
		if *deploy > 0 {
			kind, id = "deploy", app+":"+strconv.Itoa(*deploy)
			set++
		}
		if *build != "" {
			kind, id = "build", app+":"+*build
			set++
		}
	}
	if *approval != "" {
		kind, id = "approval", *approval
		set++
	}
	if *incident != "" {
		kind, id = "incident", *incident
		set++
	}
	if set != 1 || len(pos) > 1 || (*edit > 0 && *del > 0) {
		return usagef(commentUsage)
	}
	text := strings.Join(pos, " ")
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
		if err != nil {
			return err
		}
		text = string(b)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	path := "/api/comments/" + kind + "/" + url.PathEscape(id)
	var one commentItem
	switch {
	case *del > 0:
		if err := c.doJSON("DELETE", path+"/"+strconv.Itoa(*del), nil, &one); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("comment %d deleted\n", one.ID)
		return nil
	case *edit > 0:
		if text == "" {
			return usagef(commentUsage)
		}
		if err := c.doJSON("PATCH", path+"/"+strconv.Itoa(*edit), map[string]string{"text": text}, &one); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("comment %d edited\n", one.ID)
		return nil
	case text != "":
		if err := c.doJSON("POST", path, map[string]string{"text": text}, &one); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("comment %d added\n", one.ID)
		return nil
	}
	if *asJSON {
		return printJSONAt(c, path)
	}
	var th commentThread
	if err := c.getJSON(path, &th); err != nil {
		return err
	}
	printComments(os.Stdout, th, time.Local)
	return nil
}

func printComments(w io.Writer, th commentThread, loc *time.Location) {
	fmt.Fprintf(w, "%s: %d comment(s)\n", th.Label, len(th.Comments))
	for _, c := range th.Comments {
		head := fmt.Sprintf("#%d", c.ID)
		if c.Source == "timeline" {
			head = "note"
		}
		head += " " + c.By + " " + c.Time.In(loc).Format("2006-01-02 15:04")
		if !c.Edited.IsZero() {
			head += " (edited)"
		}
		fmt.Fprintln(w, "\n"+head)
		if c.Deleted {
			fmt.Fprintf(w, "  (deleted by %s)\n", c.DeletedBy)
			continue
		}
		for _, l := range strings.Split(c.Text, "\n") {
			fmt.Fprintln(w, "  "+l)
		}
	}
}
