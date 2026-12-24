package render

import (
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// seedMount is where the seed task mounts a volume, apart from the
// image's directory at the volume's path, which it copies from.
const seedMount = "/flotila-seed/"

// seedTask is a prestart task in the app's image that copies the image's
// files at each seeded volume's path into the volume when the volume is
// empty (Docker's named volume behaviour). It runs as root so cp -a keeps
// the image's owners; the image needs sh and cp.
func seedTask(a *app.App, sv *app.Service) *api.Task {
	vols := sv.SeedVolumes()
	if len(vols) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("set -e\ncommand -v cp >/dev/null || { echo 'flotila seed: the image has no cp: turn seed off for its volumes' >&2; exit 1; }\n")
	for _, v := range vols {
		dst := seedMount + v.Name
		// Paths are validated (HostPathRe: no quotes or spaces).
		fmt.Fprintf(&b, `if [ -n "$(ls -A %[2]s 2>/dev/null)" ]; then echo "flotila seed: %[3]s has data: left as it is"
elif [ -d %[1]s ]; then cp -a %[1]s/. %[2]s/ && echo "flotila seed: %[3]s filled from the image's %[1]s"
else echo "flotila seed: the image has no %[1]s: %[3]s stays empty"; fi
`, v.Path, dst, v.Name)
	}
	t := api.NewTask(app.SeedTask, "docker").SetConfig("image", a.ImageRef())
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", []string{literal(b.String())})
	t.User = "0"
	t.Lifecycle = &api.TaskLifecycle{Hook: api.TaskLifecycleHookPrestart}
	t.Resources = &api.Resources{CPU: ptr(50), MemoryMB: ptr(64)}
	for _, v := range vols {
		t.VolumeMounts = append(t.VolumeMounts, &api.VolumeMount{Volume: ptr(v.Name), Destination: ptr(seedMount + v.Name)})
	}
	pullAuth(t, a.ID, sv.Name)
	return t
}
