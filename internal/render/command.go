package render

import (
	"regexp"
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
	default:
		t.SetConfig("command", literal(command[0]))
		if len(command) > 1 {
			t.SetConfig("args", literalAll(command[1:]))
		}
	}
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
