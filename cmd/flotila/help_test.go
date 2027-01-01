package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// eachCommand calls f for every command and subcommand of the table.
func eachCommand(f func(path []string, c *compSpec)) {
	var walk func(path []string, m map[string]*compSpec)
	walk = func(path []string, m map[string]*compSpec) {
		for name, c := range m {
			p := append(slices.Clone(path), name)
			f(p, c)
			walk(p, c.subs)
		}
	}
	walk(nil, commands)
}

// Every command has a line, a usage and exactly one group.
func TestHelpCoversCommands(t *testing.T) {
	groups := map[string]int{"self-update": 1} // upgrade by another name
	for _, g := range helpGroups {
		for _, name := range g.names {
			groups[name]++
			if commands[name] == nil {
				t.Errorf("group %s names %q, which is no command", g.name, name)
			}
		}
	}
	eachCommand(func(path []string, c *compSpec) {
		name := strings.Join(path, " ")
		if len(path) == 1 && groups[name] != 1 {
			t.Errorf("%s is in %d groups of helpGroups, want 1", name, groups[name])
		}
		if c.line == "" || len(c.line) > 62 {
			t.Errorf("%s: a line of 1 to 62 letters: %q", name, c.line)
		}
		if c.usage == "" && (c.flags != "" || len(c.args) > 0 || len(c.subs) > 0) {
			t.Errorf("%s: no usage", name)
		}
	})
	if n := strings.Count(overviewHelp(), "\n"); n > 95 {
		t.Errorf("flotila help has %d lines", n)
	}
}

var helpFlagRe = regexp.MustCompile(`(?:^|[\s\[(|])-([A-Za-z0-9][a-z0-9-]*)`)

// The usage names only flags the command has, and all but a few of them;
// so do the examples.
func TestHelpFlagsExist(t *testing.T) {
	quoted := regexp.MustCompile(`'[^']*'|"[^"]*"`)
	check := func(name, text string, c *compSpec) {
		text, _, _ = strings.Cut(quoted.ReplaceAllString(text, "Q"), " -- ")
		have := c.flagMap()
		for _, m := range helpFlagRe.FindAllStringSubmatch(text, -1) {
			if _, ok := have[m[1]]; !ok {
				t.Errorf("%s has no flag -%s: %s", name, m[1], text)
			}
		}
	}
	eachCommand(func(path []string, c *compSpec) {
		name := strings.Join(path, " ")
		for _, form := range strings.Split(c.usage, "\n") {
			check(name, form, c)
		}
		if c.examples == "" {
			return
		}
		for _, ex := range strings.Split(c.examples, "\n") {
			if strings.HasPrefix(ex, "source ") {
				continue
			}
			words := strings.Fields(ex)
			spec, n := findCommand(words[1:])
			if words[0] != "flotila" || spec == nil || n < len(path) && !(name == "help") {
				t.Errorf("%s: the example is of another command: %s", name, ex)
				continue
			}
			check(strings.Join(words[:n+1], " "), ex, spec)
		}
	})
}

// -h of every command ends before it does anything, and its help shows
// every flag with a description.
func TestHelpOfEveryCommand(t *testing.T) {
	statusAPI(t, 500, `{"error":"help asked the server"}`)
	eachCommand(func(path []string, c *compSpec) {
		name := strings.Join(path, " ")
		if c.flags != "" {
			var h helpError
			if err := dispatch(append(slices.Clone(path), "-h")); !errors.As(err, &h) {
				t.Errorf("%s -h: %v", name, err)
				return
			}
			h.fs.VisitAll(func(f *flag.Flag) {
				if f.Usage == "" {
					t.Errorf("%s: -%s has no description", name, f.Name)
				}
			})
		}
		byFlag, code := runArgs(t, append(slices.Clone(path), "-h")...)
		if path[0] == "help" {
			return
		}
		byName, code2 := runArgs(t, append([]string{"help"}, path...)...)
		if code != 0 || code2 != 0 || byFlag != byName || !strings.HasPrefix(byName, "flotila "+name+": "+c.line) {
			t.Errorf("%s: exit %d and %d, help\n%s\n-h\n%s", name, code, code2, byName, byFlag)
		}
		for f := range c.flagMap() {
			if !regexp.MustCompile(`(?m)^  -` + f + `( |$)`).MatchString(byName) {
				t.Errorf("%s: -%s is not in its help", name, f)
			}
		}
	})
}

// Every variable the commands read is in flotila help environment.
func TestHelpEnvironment(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if f == "main.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range regexp.MustCompile(`"(FLOTILA_[A-Z_]+)"`).FindAllStringSubmatch(string(b), -1) {
			if !strings.Contains(helpEnvironment, m[1]) {
				t.Errorf("%s reads %s, missing in helpEnvironment", f, m[1])
			}
		}
	}
	for _, l := range strings.Split(helpEnvironment, "\n") {
		if len(l) > 80 {
			t.Errorf("over 80 columns: %s", l)
		}
	}
}

// runBoth is runArgs with what went to stderr.
func runBoth(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()
	done := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); done <- b }()
	stdout, code = runArgs(t, args...)
	w.Close()
	return stdout, string(<-done), code
}

func TestMistakes(t *testing.T) {
	statusAPI(t, 500, `{"error":"a mistake reached the server"}`)
	t.Setenv("FLOTILA_APP", "")
	t.Chdir(t.TempDir())
	for _, c := range []struct{ line, want string }{
		{"deply", "flotila: unknown command \"deply\"; did you mean \"deploy\"?\nhelp:  flotila help\n"},
		{"frobnicate", "flotila: unknown command \"frobnicate\"\nhelp:  flotila help\n"},
		{"help lgos", "flotila: unknown command \"lgos\"; did you mean \"logs\"?\nhelp:  flotila help\n"},
		{"help addon usres", "flotila: unknown command \"addon usres\"; did you mean \"addon users\"?\nhelp:  flotila help addon\n"},
		{"addon restor x", "flotila: unknown command \"addon restor\"; did you mean \"addon restore\"?\nhelp:  flotila help addon\n"},
		{"addon", "flotila: addon: which subcommand?\nusage: flotila addon SUBCOMMAND [DB] ...\nhelp:  flotila help addon\n"},
		{"apps delte x", "flotila: apps: unexpected argument \"delte\"; did you mean \"delete\"?\nusage: flotila apps [list] [-p PROJECT] [-json]\nhelp:  flotila help apps\n"},
		{"rollback -nope", "flotila: flag provided but not defined: -nope\nusage: flotila rollback [-a APP] [BUILD] [-json]\nhelp:  flotila help rollback\n"},
		{"env set -a shop/prod/web", "flotila: env set: name the variables\nusage: flotila env set [-a APP [-s SERVICE] | -g GROUP] [-dry-run] KEY=VALUE...\nhelp:  flotila help env\n"},
		{"logout -x", "flotila: logout: unexpected argument \"-x\"\nusage: flotila logout\nhelp:  flotila help logout\n"},
		{"env matrix copy", "flotila: env matrix copy: want"},
	} {
		out, errs, code := runBoth(t, strings.Fields(c.line)...)
		if code != exitUsage || out != "" || !strings.HasPrefix(errs, c.want) || strings.HasSuffix(c.want, "\n") && errs != c.want {
			t.Errorf("%s: exit %d, stdout %q, stderr\n%s", c.line, code, out, errs)
		}
	}
	for _, line := range []string{"help", "-h", "--help", "help environment", "help env set", "help self-update"} {
		if out, errs, code := runBoth(t, strings.Fields(line)...); code != 0 || errs != "" || out == "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", line, code, out, errs)
		}
	}
}

func TestClosest(t *testing.T) {
	names := commandNames()
	for word, want := range map[string]string{"deply": "deploy", "statsu": "status", "aps": "apps", "xyz": "", "ls": "", "x": "", "rolback": "rollback", "database": ""} {
		if got := closest(word, names); got != want {
			t.Errorf("%s: %q, want %q", word, got, want)
		}
	}
}
