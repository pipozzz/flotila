package main

// flotila help: one line per command, grouped; flotila help COMMAND and
// flotila COMMAND -h: a command's usage, subcommands, flags and examples.
// The texts are in the table of commands.go, the flags' where a command
// defines them: it is run with -h, which ends in parseFlags.

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// helpEnvironment: flotila help environment.
const helpEnvironment = `Names
  APP and DB   <project>/<environment>/<name>, or the ID
               <project>--<environment>--<name>
  GROUP        an env group: <project>/<name> (project-wide) or
               <project>/<environment>/<name>
  Without -a a command takes FLOTILA_APP, else the directory's link (flotila
  link), else the single app of ./flotila.yaml.

Environment variables
  FLOTILA_URL, FLOTILA_TOKEN  the server (https://admin.example.com) and an API
                              token, instead of what flotila login stored
  FLOTILA_APP                 the app of commands without -a
  FLOTILA_BACKUP_PASSWORD, FLOTILA_BACKUP_SECRET_KEY
                              the repository's password and S3 secret key for
                              backups set
  FLOTILA_REASON              why, for exec, cp, proxy, dev and SQL (-reason)
  FLOTILA_OVERRIDE_FREEZE     true: change things during a deploy freeze (the
                              project's admins)
  FLOTILA_BREAK_GLASS         the reason a restricted root token needs
  FLOTILA_IMPORT_URL          the source of flotila addon import
  FLOTILA_OIDC                true: in CI, exchange the job's OIDC ID token for
                              a short-lived token
  FLOTILA_ID_TOKEN            that ID token (GitHub Actions gives it by itself)
  FLOTILA_OIDC_AUDIENCE       its audience (default flotila)
  FLOTILA_PROJECT             the project whose CI trust rule it matches
  FLOTILA_CONFIG              where login stores URL and token (default
                              ~/.config/flotila/config.json)
  FLOTILA_NO_ANNOUNCEMENTS    1: do not print announcements
  FLOTILA_NO_UPDATE_CHECK     1: do not say that this CLI is outdated
  FLOTILA_INSECURE            true: skip TLS verification (tests)
  VISUAL, EDITOR              the editor of apps, addon and projects edit
  NO_COLOR                    no colours in flotila ui

Exit codes
  0 done, 1 failed, 2 wrong usage, 3 waiting for an approval. run, dev and exec
  pass their command's own status on; doctor: 0 ok, 1 warnings, 2 failures.

Scripts
  -json prints the API's answer as one JSON document on stdout.
`

// helpError: a command got -h; fs has its flags.
type helpError struct{ fs *flag.FlagSet }

func (helpError) Error() string { return flag.ErrHelp.Error() }
func (helpError) Unwrap() error { return flag.ErrHelp }

func isHelpFlag(s string) bool { return s == "-h" || s == "--h" || s == "-help" || s == "--help" }

// findCommand follows words through the table: the command they start with
// (nil: none) and how many of them name it.
func findCommand(words []string) (spec *compSpec, n int) {
	next := commands
	for n < len(words) && next[words[n]] != nil {
		spec = next[words[n]]
		next = spec.subs
		n++
	}
	return spec, n
}

// onlySubs: the command does nothing without a subcommand.
func (c *compSpec) onlySubs() bool { return c.flags == "" && len(c.args) == 0 && len(c.subs) > 0 }

// words: what may follow the command: subcommands and actions.
func (c *compSpec) words() []string {
	var out []string
	for name := range c.subs {
		out = append(out, name)
	}
	sort.Strings(out)
	if len(c.args) > 0 && strings.Contains(c.args[0], "|") {
		out = append(out, strings.Split(c.args[0], "|")...)
	}
	return out
}

// commandNames: every command, the most used first.
func commandNames() []string {
	var out []string
	for _, g := range helpGroups {
		out = append(out, g.names...)
	}
	return append(out, "self-update") // upgrade by another name
}

// unknownCommand: words[n] is no command (of the command before it).
func unknownCommand(words []string, n int, names []string) error {
	msg := fmt.Sprintf("unknown command %q", strings.Join(words[:n+1], " "))
	if s := closest(words[n], names); s != "" {
		msg += fmt.Sprintf("; did you mean %q?", strings.Join(append(slices.Clone(words[:n]), s), " "))
	}
	return usageError{msg: msg, usage: "help:  " + helpHint(words[:n])}
}

func helpHint(path []string) string {
	return strings.Join(append([]string{"flotila help"}, path...), " ")
}

// usageHint is what goes with a mistake in words: the form of the command
// that was meant, in one line, and where its help is.
func usageHint(words []string) string {
	spec, n := findCommand(words)
	if spec == nil {
		return "help:  " + helpHint(nil)
	}
	forms := strings.Split(spec.usage, "\n")
	form := forms[0]
	if n < len(words) {
		for _, f := range forms {
			if first, _, _ := strings.Cut(f, " "); first == words[n] {
				form = f
				break
			}
		}
	}
	return strings.TrimSpace("usage: flotila "+strings.Join(words[:n], " ")+" "+form) + "\nhelp:  " + helpHint(words[:n])
}

// closest is the name a typo was meant to be, "" when none is close: one
// slip in a short word, one per three letters in a longer one (of equally
// close ones the first).
func closest(word string, names []string) string {
	best, dist := "", max(1, len(word)/3)+1
	for _, n := range names {
		if d := editDistance(word, n); d < dist && d < len(word) {
			best, dist = n, d
		}
	}
	return best
}

// editDistance counts inserted, deleted, changed and swapped letters.
func editDistance(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			change := 1
			if a[i-1] == b[j-1] {
				change = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+change)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

// cmdHelp: flotila help [COMMAND [SUBCOMMAND]] | environment.
func cmdHelp(words []string) error {
	words = slices.DeleteFunc(slices.Clone(words), isHelpFlag)
	switch {
	case len(words) == 0:
		fmt.Print(overviewHelp())
		return nil
	case len(words) == 1 && words[0] == "environment":
		fmt.Print(helpEnvironment)
		return nil
	}
	spec, n := findCommand(words)
	if spec == nil {
		return unknownCommand(words, 0, append(commandNames(), "environment"))
	}
	if n < len(words) && !slices.Contains(spec.words(), words[n]) { // an action (env set) is in its command's help
		return unknownCommand(words, n, spec.words())
	}
	fmt.Print(commandHelp(words[:n], spec))
	return nil
}

func overviewHelp() string {
	var b strings.Builder
	b.WriteString("usage: flotila COMMAND [ARGS...]\n")
	for _, g := range helpGroups {
		fmt.Fprintf(&b, "\n%s\n", g.name)
		for _, name := range g.names {
			fmt.Fprintf(&b, "  %-14s %s\n", name, commands[name].line)
		}
	}
	b.WriteString(`
flotila help COMMAND       its usage, flags and examples
flotila help environment   environment variables, app names, exit codes
`)
	return b.String()
}

func commandHelp(path []string, spec *compSpec) string {
	var b strings.Builder
	name := "flotila " + strings.Join(path, " ")
	fmt.Fprintf(&b, "%s: %s\n\n", name, spec.line)
	for i, form := range strings.Split(spec.usage, "\n") {
		lead := "usage: "
		if i > 0 {
			lead = "       "
		}
		b.WriteString(lead + strings.TrimSpace(name+" "+form) + "\n")
	}
	if spec.about != "" {
		b.WriteString("\n" + spec.about + "\n")
	}
	if len(spec.subs) > 0 {
		b.WriteString("\nSubcommands\n")
		for _, n := range slices.Sorted(maps.Keys(spec.subs)) {
			fmt.Fprintf(&b, "  %-16s %s\n", n, spec.subs[n].line)
		}
	}
	if fs := flagsOf(path, spec); fs != nil {
		b.WriteString("\nFlags\n")
		fs.VisitAll(func(f *flag.Flag) { b.WriteString(flagHelp(f)) })
	}
	if spec.examples != "" {
		b.WriteString("\nExamples\n  " + strings.ReplaceAll(spec.examples, "\n", "\n  ") + "\n")
	}
	if len(spec.subs) > 0 {
		b.WriteString("\n" + helpHint(path) + " SUBCOMMAND: its flags and examples\n")
	}
	return b.String()
}

// flagsOf asks the command for its flags.
func flagsOf(path []string, spec *compSpec) *flag.FlagSet {
	if spec.flags == "" {
		return nil
	}
	var h helpError
	if errors.As(dispatch(append(slices.Clone(path), "-h")), &h) {
		return h.fs
	}
	return nil
}

// flagHelp is one flag, its description wrapped beside it.
func flagHelp(f *flag.Flag) string {
	kind, text := flag.UnquoteUsage(f)
	if d := f.DefValue; f.Name != "a" && !strings.Contains(text, "default") && !slices.Contains([]string{"", "0", "0s", "false"}, d) {
		text += " (default " + d + ")"
	}
	const col = 20
	lead := fmt.Sprintf("  %-*s ", col, strings.TrimSpace("-"+f.Name+" "+kind))
	var b strings.Builder
	line := lead
	if len(lead) > col+3 {
		b.WriteString(strings.TrimRight(lead, " ") + "\n")
		line = strings.Repeat(" ", col+3)
	}
	start := true
	for _, w := range strings.Fields(text) {
		if !start && len(line)+1+len(w) > 80 {
			b.WriteString(line + "\n")
			line, start = strings.Repeat(" ", col+3), true
		}
		if !start {
			line += " "
		}
		line += w
		start = false
	}
	b.WriteString(strings.TrimRight(line, " ") + "\n")
	return b.String()
}
