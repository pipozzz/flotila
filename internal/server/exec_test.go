package server

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestExecCommand(t *testing.T) {
	for q, want := range map[string]struct {
		cmd []string
		tty bool
		err bool
	}{
		"":                                   {nil, true, false},
		"alloc=x":                            {nil, true, false},
		"cmd=ls":                             {[]string{"ls"}, true, false},
		"cmd=ls&cmd=a+b&tty=false":           {[]string{"ls", "a b"}, false, false},
		"cmd=echo&cmd=":                      {[]string{"echo", ""}, true, false},
		"tty=false":                          {err: true},
		"cmd=":                               {err: true},
		strings.Repeat("cmd=x&", 257):        {err: true},
		"cmd=" + strings.Repeat("x", 17<<10): {err: true},
	} {
		v, _ := url.ParseQuery(q)
		cmd, tty, err := execCommand(v)
		if (err != nil) != want.err || !want.err && (!slices.Equal(cmd, want.cmd) || tty != want.tty) {
			t.Errorf("%.40s: %v %v %v", q, cmd, tty, err)
		}
	}
}
