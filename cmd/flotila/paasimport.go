package main

// flotila import heroku | render: Heroku's Procfile + app.json and
// Render's render.yaml into a flotila.yaml (internal/paasimport). Offline,
// like flotila import compose.

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/paasimport"
)

// importCmd: flotila import compose|docker-run|heroku|render.
func importCmd(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "heroku":
			return importHeroku(args[1:])
		case "render":
			return importRender(args[1:])
		case "docker-run":
			return importDockerRun(args[1:])
		}
	}
	return importCompose(args)
}

// positional takes a leading argument before the flags (DIR, FILE).
func positional(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}

// importHeroku: flotila import heroku [DIR]: DIR/Procfile and DIR/app.json.
func importHeroku(args []string) error {
	dir, args := positional(args)
	fs := flag.NewFlagSet("import heroku", flag.ContinueOnError)
	project := fs.String("project", "", "flotila project (default: app.json's name)")
	env := fs.String("env", "production", "environment")
	repo := fs.String("repo", "", "repository (when app.json names none; default: the directory's git remote)")
	branch := fs.String("branch", "", "branch (default: the directory's current branch)")
	out := fs.String("o", "", "output file (default stdout)")
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	if dir == "" && fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if dir == "" {
		dir = "."
	}
	procfile, err := os.ReadFile(filepath.Join(dir, "Procfile"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	appJSON, err := os.ReadFile(filepath.Join(dir, "app.json"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if procfile == nil && appJSON == nil {
		return fmt.Errorf("no Procfile or app.json in %s", dir)
	}
	o := paasimport.Options{Project: *project, Environment: *env, Repo: *repo, Branch: *branch}
	if o.Repo == "" || o.Branch == "" {
		r, b := gitInfo(dir)
		o.Repo, o.Branch = firstOf(o.Repo, r), firstOf(o.Branch, b)
	}
	doc, warnings, err := paasimport.Heroku(procfile, appJSON, o)
	if err != nil {
		return err
	}
	return writeConverted(doc, warnings, "Heroku", *out)
}

// importRender: flotila import render [FILE] (default render.yaml).
func importRender(args []string) error {
	file, args := positional(args)
	fs := flag.NewFlagSet("import render", flag.ContinueOnError)
	f := fs.String("f", "", "Blueprint file (default render.yaml)")
	project := fs.String("project", "", "flotila project (default: the Blueprint's project)")
	env := fs.String("env", "production", "environment")
	repo := fs.String("repo", "", "repository for services without repo (default: the file's directory's git remote)")
	branch := fs.String("branch", "", "branch for services without branch")
	out := fs.String("o", "", "output file (default stdout)")
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliUsage) }
	if err := fs.Parse(args); err != nil {
		return err
	}
	file = firstOf(*f, file)
	if file == "" && fs.NArg() > 0 {
		file = fs.Arg(0)
	}
	if file == "" {
		file = "render.yaml"
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return errors.New("no render.yaml here; give the Blueprint's path")
		}
		return err
	}
	o := paasimport.Options{Project: *project, Environment: *env, Repo: *repo, Branch: *branch}
	if o.Repo == "" {
		r, b := gitInfo(filepath.Dir(file))
		o.Repo, o.Branch = r, firstOf(o.Branch, b)
	}
	doc, warnings, err := paasimport.Render(raw, o)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return writeConverted(doc, warnings, "a Render Blueprint", *out)
}

// firstOf returns the first non-empty string.
func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func writeConverted(doc *app.ProjectFile, warnings []string, from, out string) error {
	b, err := paasimport.YAML(doc, from)
	if err != nil {
		return err
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	if out == "" {
		_, err = os.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(out, b, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d warnings); next: flotila plan -f %s\n", out, len(warnings), out)
	return nil
}
