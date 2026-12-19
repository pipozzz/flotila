package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/render"
)

func TestConfigLine(t *testing.T) {
	for _, c := range []struct {
		log   string
		found string
		none  bool
	}{
		{"", "", false},
		{"building\n#5 done\n", "", false},
		{"building\n" + render.RepoConfigMark + "c2VydmljZXM6\r\ndone\n", "c2VydmljZXM6", false},
		{render.RepoConfigNone + "\n", "", true},
		// The last line wins (a retried step printed it again).
		{render.RepoConfigNone + "\n" + render.RepoConfigMark + "eA==\n", "eA==", false},
		{render.RepoConfigMark + "eA==\n" + render.RepoConfigNone, "", true},
	} {
		found, none := configLine([]byte(c.log))
		if string(found) != c.found || none != c.none {
			t.Errorf("%q: %q %v", c.log, found, none)
		}
	}
}
