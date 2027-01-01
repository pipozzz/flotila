package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// restic creates the directory of a directory backup for root only, and
// the images that load it run as other users.
func TestDirectoryBackupReadable(t *testing.T) {
	for kind := range dumpDir {
		if f := fetchBackup("abcdef12", kind); !strings.Contains(f, "chmod -R a+rX /alloc/data/"+DumpFile[kind]) {
			t.Errorf("%s: %s", kind, f)
		}
		d := &app.Database{ID: "shop--prod--x", Project: "shop", Environment: "prod", Name: "xyz", Kind: kind, Backup: &app.DBBackup{Schedule: "0 3 * * *"}}
		d.Defaults()
		args := RestoreJob(d, "r1", "abcdef12", false, false).TaskGroups[0].Tasks[1].Config["args"].([]string)
		if bad := badTemplate(args); bad != "" {
			t.Errorf("%s: Nomad cannot parse %q", kind, bad)
		}
	}
}
