package render

import (
	"os/exec"
	"reflect"
	"testing"

	"github.com/hashicorp/nomad/api"
)

func TestSetCommand(t *testing.T) {
	for _, c := range []struct {
		shell          bool
		entry, command []string
		want           map[string]any
	}{
		{false, nil, []string{"node", "a.js"}, map[string]any{"command": "node", "args": []string{"a.js"}}},
		{true, nil, []string{"npm run x"}, map[string]any{"command": "npm run x"}},
		{true, nil, []string{"node", "-e", "it's ${X}"}, map[string]any{"command": `exec node -e 'it'\''s $${X}'`}},
		{true, []string{"/bin/tini"}, []string{"node", "a.js"}, map[string]any{"entrypoint": []string{"/bin/tini"}, "command": "node", "args": []string{"a.js"}}},
	} {
		task := api.NewTask("app", "docker")
		setCommand(task, c.shell, c.entry, c.command)
		if !reflect.DeepEqual(task.Config, c.want) {
			t.Errorf("%v %v: %v, want %v", c.shell, c.command, task.Config, c.want)
		}
	}
	// The words arrive as given.
	out, err := exec.Command("sh", "-c", "exec "+shellJoin([]string{"printf", "[%s]", "a b", "it's", "$HOME", "", "*"})).Output()
	if err != nil || string(out) != "[a b][it's][$HOME][][*]" {
		t.Errorf("read back: %q %v", out, err)
	}
}
