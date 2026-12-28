package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// cliTrash is an entry as GET /api/projects/{p}/trash returns it.
type cliTrash struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Environment string    `json:"environment"`
	Name        string    `json:"name"`
	DeletedBy   string    `json:"deleted_by"`
	Deleted     time.Time `json:"deleted"`
	Expires     time.Time `json:"expires"`
	PurgeData   bool      `json:"purge_data"`
	Status      string    `json:"status"`
	Error       string    `json:"error"`
	Image       string    `json:"image"`
	DBKind      string    `json:"addon_kind"`
	Version     string    `json:"version"`
}

// trashID turns project/environment/name (or an ID) into an ID.
func trashID(s string) (project, id string, err error) {
	if p, e, n, ok := cutTarget(s); ok {
		return p, app.MakeID(p, e, n), nil
	}
	if parts := strings.Split(s, app.Sep); len(parts) == 3 {
		return parts[0], s, nil
	}
	return "", "", usagef("%q: give project/environment/name", s)
}

func cutTarget(s string) (p, e, n string, ok bool) {
	parts := strings.Split(s, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// cmdTrash: flotila trash [list] PROJECT | restore P/E/NAME | purge
// P/E/NAME: deleted apps and add-ons the project keeps for its
// trash_days.
func cmdTrash(args []string) error {
	fs := flag.NewFlagSet("trash", flag.ContinueOnError)
	asJSON := jsonFlag(fs)
	project := fs.String("p", "", "list: the project")
	data := fs.Bool("data", false, "purge: delete the volumes (data) too")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if *project != "" && (len(pos) == 0 || len(pos) == 1 && pos[0] == "list") {
		pos = []string{"list", *project}
	}
	if len(pos) == 1 && pos[0] != "list" {
		pos = []string{"list", pos[0]}
	}
	if len(pos) != 2 {
		return errArgs
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	switch pos[0] {
	case "list":
		var out struct {
			TrashDays int        `json:"trash_days"`
			Items     []cliTrash `json:"items"`
		}
		b, _, err := c.do("GET", "/api/projects/"+url.PathEscape(pos[1])+"/trash", nil)
		if err != nil {
			return err
		}
		if *asJSON {
			return printBody(b)
		}
		if err := json.Unmarshal(b, &out); err != nil {
			return err
		}
		if len(out.Items) == 0 {
			if out.TrashDays == 0 {
				fmt.Println("the trash is off: deletes are final (trash_days 0)")
			} else {
				fmt.Printf("the trash is empty (deleted apps and add-ons stay %d days)\n", out.TrashDays)
			}
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KIND\tNAME\tWHAT\tDELETED\tBY\tPURGED\tSTATUS")
		for _, e := range out.Items {
			what := e.Image
			if e.Kind == "addon" {
				what = strings.TrimSuffix(e.DBKind+" "+e.Version, " ")
			}
			status := e.Status
			if e.PurgeData {
				status += " (with data)"
			}
			if e.Error != "" {
				status += ": " + e.Error
			}
			fmt.Fprintf(tw, "%s\t%s/%s\t%s\t%s\t%s\t%s\t%s\n", e.Kind, e.Environment, e.Name, orDash(what),
				e.Deleted.Local().Format("2006-01-02 15:04"), orDash(e.DeletedBy), e.Expires.Local().Format("2006-01-02 15:04"), status)
		}
		return tw.Flush()
	case "restore", "purge":
		p, id, err := trashID(pos[1])
		if err != nil {
			return err
		}
		path := "/api/projects/" + url.PathEscape(p) + "/trash/" + url.PathEscape(id)
		if pos[0] == "restore" {
			if _, _, err := c.do("POST", path+"/restore", nil); err != nil {
				return err
			}
			if *asJSON {
				return c.printAnswer()
			}
			fmt.Printf("%s restored\n", pos[1])
			return nil
		}
		if *data {
			path += "?purge_data=true"
		}
		if _, _, err := c.do("DELETE", path, nil); err != nil {
			return err
		}
		if *asJSON {
			return c.printAnswer()
		}
		fmt.Printf("%s purged\n", pos[1])
		return nil
	}
	return usagef("trash: unknown action %q (list, restore, purge)", pos[0])
}
