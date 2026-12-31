package render

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// setCommand puts an entrypoint override and a command on a task. shell:
// the image's entrypoint is a shell with -c (Railpack's images; see
// App.ShellEntrypoint), which would run only the command's first word, the
// rest being the shell's $0, $1, …: there the command becomes one string
// that runs it as written.
func setCommand(t *api.Task, shell bool, entrypoint, command []string) {
	setEntrypoint(t, entrypoint)
	switch {
	case len(command) == 0:
	case shell && entrypoint == nil && len(command) > 1:
		t.SetConfig("command", literal("exec "+shellJoin(command)))
	case strings.TrimSpace(command[0]) != command[0]:
		// A script written as a YAML block ends with a newline. The
		// Docker driver refuses that in command, not in args.
		t.SetConfig("args", literalAll(command))
	default:
		t.SetConfig("command", literal(command[0]))
		if len(command) > 1 {
			t.SetConfig("args", literalAll(command[1:]))
		}
	}
}

// Nomad stops reading a container's output the moment it exits (Docker
// driver, seen with Nomad 2.1.1): what a command printed just before its
// end is cut off, or missing altogether when it ran for milliseconds, and
// that is where a failed command says why. A container that lives a second
// longer loses nothing, so the shell scripts of batch jobs end with one.

// batchScript is the args of a batch task flotila writes a script for
// (entrypoint /bin/sh -c): the script in a subshell, so its set -e, exit
// and traps work as written, then the second.
func batchScript(script string) []string {
	return []string{"(\n" + script + "\n)\nc=$?; sleep 1; exit $c"}
}

// setBatchCommand is setCommand for a command that ends (release, cron,
// run, an init or post_stop task). One that runs through a shell gets the second too; for any other
// command there is no telling whether its image has a shell.
func setBatchCommand(t *api.Task, shell bool, entrypoint, command []string) {
	if shell && entrypoint == nil && len(command) > 0 {
		line := command[0]
		if len(command) > 1 {
			line = "exec " + shellJoin(command)
		}
		t.SetConfig("command", literal(lingering(line)))
		return
	}
	words := slices.Concat(entrypoint, command)
	if len(words) == 3 && isShell(words[0]) && words[1] == "-c" {
		if n := len(command); n > 0 {
			command = append(slices.Clone(command[:n-1]), lingering(command[n-1]))
		}
	}
	setCommand(t, shell, entrypoint, command)
}

func isShell(cmd string) bool {
	return slices.Contains([]string{"sh", "bash", "ash", "dash"}, path.Base(cmd))
}

// lingering is a shell line that runs line, passes a stop signal on to it,
// and ends a second after it with its exit code. The trap is set before the
// line starts: a signal in between would be lost, or end this shell alone.
// The variables' names keep clear of the line's environment.
func lingering(line string) string {
	return "_fl_s=; _fl_p=; trap '_fl_s=1; [ -z \"$_fl_p\" ] || kill -TERM $_fl_p' TERM INT\n" +
		"(\n" + line + "\n) & _fl_p=$! _fl_q=$_fl_s; [ -z \"$_fl_q\" ] || kill -TERM $_fl_p\n" +
		"wait $_fl_p; _fl_c=$?; [ -z \"$_fl_s\" ] || { wait $_fl_p; _fl_c=$?; }; sleep 1; exit $_fl_c"
}

// sidecarShell: a sidecar without an image of its own runs the app's.
func sidecarShell(a *app.App, sc *app.Sidecar) bool { return sc.Image == "" && a.ShellEntrypoint }

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+:,./-]+$`)

// shellJoin writes a command as shell words that read back as given.
func shellJoin(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		if out[i] = w; !shellSafe.MatchString(w) {
			out[i] = shellQuote(w)
		}
	}
	return strings.Join(out, " ")
}

// burst sizes the task of a one-off platform job (a backup, a restore, a
// scan): it may use up to limit MB but reserves only part of it, so it
// finds a place on a small server whose memory is mostly reserved (most
// runs need far less than the limit).
func burst(t *api.Task, cpu, limit int) {
	reserve := 256
	if limit > 512 {
		reserve = 384
	}
	t.Resources = &api.Resources{CPU: ptr(cpu), MemoryMB: ptr(reserve)}
	t.SetConfig("memory_hard_limit", limit)
}
