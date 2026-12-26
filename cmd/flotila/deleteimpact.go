package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

// deleteImpact is the server's answer to a delete with ?dry_run=true
// (#828, internal/server/deleteimpact.go).
type deleteImpact struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Refused    string `json:"refused"`
	Dependents []struct {
		Kind, ID, Detail string
	} `json:"dependents"`
	Contents []struct {
		Kind, ID string
	} `json:"contents"`
	Destroyed []string `json:"destroyed"`
	Kept      []string `json:"kept"`
	Trash     *struct {
		Days  int       `json:"days"`
		Until time.Time `json:"until"`
	} `json:"trash"`
	Cost *struct {
		Monthly  float64 `json:"monthly"`
		Currency string  `json:"currency"`
	} `json:"cost"`
	Confirm  bool `json:"confirm"`
	Approval *struct {
		Message string `json:"message"`
	} `json:"approval"`
	Freeze *struct {
		Message string `json:"message"`
	} `json:"freeze"`
}

func printImpact(d *deleteImpact) {
	fmt.Printf("Deleting %s %s:\n", d.Kind, strings.ReplaceAll(d.ID, "--", "/"))
	if len(d.Contents) > 0 {
		fmt.Println("  removes:")
		for _, c := range d.Contents {
			fmt.Printf("    %s %s\n", c.Kind, strings.ReplaceAll(c.ID, "--", "/"))
		}
	}
	if len(d.Dependents) > 0 {
		fmt.Println("  depends on it:")
		for _, x := range d.Dependents {
			fmt.Printf("    %s %s: %s\n", x.Kind, strings.ReplaceAll(x.ID, "--", "/"), x.Detail)
		}
	}
	if d.Trash != nil {
		fmt.Printf("  moves to the trash for %d day(s), restorable until %s\n", d.Trash.Days, d.Trash.Until.Local().Format("2006-01-02 15:04"))
	}
	for _, s := range d.Destroyed {
		fmt.Println("  destroyed:", s)
	}
	for _, s := range d.Kept {
		fmt.Println("  kept:", s)
	}
	if d.Cost != nil && d.Cost.Monthly > 0 {
		fmt.Printf("  saves about %.2f %s a month\n", d.Cost.Monthly, d.Cost.Currency)
	}
	if d.Approval != nil {
		fmt.Println("  approval:", d.Approval.Message)
	}
	if d.Freeze != nil {
		fmt.Println("  freeze:", d.Freeze.Message)
	}
}

// previewDelete asks the server what the DELETE of path would do (path
// may carry a query), prints it and asks. A server without impact
// previews (GET /api/system's delete_impact) would delete on the dry run,
// so it only gets the plain question q. Without a terminal on stdin
// (scripts) it prints the preview and goes on, as before.
func previewDelete(c *client, path, name, q string) error {
	tty := term.IsTerminal(int(os.Stdin.Fd()))
	var sys struct {
		DeleteImpact bool `json:"delete_impact"`
	}
	if err := c.doJSON("GET", "/api/system", nil, &sys); err != nil {
		return err
	}
	if !sys.DeleteImpact {
		if tty && !confirmPrompt(q) {
			return errors.New("not deleted")
		}
		return nil
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var d deleteImpact
	if err := c.doJSON("DELETE", path+sep+"dry_run=true", nil, &d); err != nil {
		return err
	}
	return confirmDelete(&d, name, !tty)
}

// confirmDelete prints the impact and asks: to type name when something
// depends on it, else "yes". yes skips the question.
func confirmDelete(d *deleteImpact, name string, yes bool) error {
	printImpact(d)
	if d.Refused != "" {
		return errors.New(d.Refused)
	}
	if yes {
		return nil
	}
	if d.Confirm {
		fmt.Printf("Something depends on it. Type %s to delete: ", name)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != name {
			return errors.New("not deleted")
		}
		return nil
	}
	if !confirmPrompt("Delete?") {
		return errors.New("not deleted")
	}
	return nil
}
