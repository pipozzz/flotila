package compose

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// One-shot services (#674): steps that run to completion instead of
// serving, such as migrations and setup. A service other services wait for
// with condition service_completed_successfully becomes an init task
// (app.Sidecar with lifecycle init) of each waiting service; a restart: "no"
// service nobody waits for becomes the app's release command when it is
// part of an app (same image, env and links) and looks like a migration,
// else a service with count 0 as before.

// splitOneshots takes the services others wait for to finish out of apps
// (they become init tasks in attachInits) and moves restart: "no" services
// to the end, so grouping never names an app after one. It returns the
// remaining apps and the one-shot services.
func (c *conv) splitOneshots(apps []*appSvc) (rest, oneshots []*appSvc) {
	byCompose := map[string]*appSvc{}
	for _, a := range apps {
		byCompose[a.compose] = a
	}
	awaited := map[string]bool{}
	for _, a := range apps {
		for _, k := range a.awaits {
			if byCompose[k] == nil {
				c.warn(a.compose, "waits for %s to finish, which is not a converted service: dropped", k)
				continue
			}
			awaited[k] = true
		}
	}
	for _, a := range apps {
		if !awaited[a.compose] {
			rest = append(rest, a)
			continue
		}
		if a.image == "" && a.source == nil {
			// Without an image the task can only run the app's: the
			// waiters' source must be the same.
			ok := true
			for _, w := range c.finalWaiters(a.compose, apps, awaited) {
				if !sameSource(a, w) {
					ok = false
				}
			}
			if !ok || a.build != "" {
				c.warn(a.compose, "others wait for it to finish, but it has no image to run as an init task: it stays a service with count 0")
				a.svc.Count, a.countSet = 0, true
				rest = append(rest, a)
				continue
			}
		}
		oneshots = append(oneshots, a)
	}
	slices.SortStableFunc(rest, func(x, y *appSvc) int {
		switch {
		case x.restart == "no" && y.restart != "no":
			return 1
		case x.restart != "no" && y.restart == "no":
			return -1
		}
		return 0
	})
	return rest, oneshots
}

// finalWaiters are the services (not one-shot themselves) that wait for
// the one-shot service name, directly or through other one-shot services.
func (c *conv) finalWaiters(name string, apps []*appSvc, awaited map[string]bool) []*appSvc {
	var out []*appSvc
	seen := map[string]bool{name: true}
	queue := []string{name}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, a := range apps {
			if !slices.Contains(a.awaits, n) || seen[a.compose] {
				continue
			}
			seen[a.compose] = true
			if awaited[a.compose] {
				queue = append(queue, a.compose)
			} else {
				out = append(out, a)
			}
		}
	}
	return out
}

func sameSource(a, b *appSvc) bool {
	if a.image != "" || b.image != "" {
		return a.image == b.image && a.source == nil && b.source == nil
	}
	if a.source == nil || b.source == nil {
		return false
	}
	x, _ := json.Marshal(a.source)
	y, _ := json.Marshal(b.source)
	return string(x) == string(y)
}

// attachInits adds each one-shot service as an init task to the services
// waiting for it.
func (c *conv) attachInits(apps, oneshots []*appSvc) {
	if len(oneshots) == 0 {
		return
	}
	awaited := map[string]bool{}
	for _, o := range oneshots {
		awaited[o.compose] = true
	}
	all := append(slices.Clone(apps), oneshots...)
	inits := map[*appSvc][]string{} // waiter → its one-shot services
	for _, o := range oneshots {
		ws := c.finalWaiters(o.compose, all, awaited)
		if len(ws) == 0 {
			c.warn(o.compose, "others wait for it to finish, but nothing that runs: dropped")
			continue
		}
		var names []string
		for _, w := range ws {
			c.initTask(w, o)
			inits[w] = append(inits[w], o.compose)
			names = append(names, w.compose)
		}
		if len(ws) > 1 {
			c.warn(o.compose, "runs as an init task before each of %s (every instance of each): make it safe to run more than once", strings.Join(names, ", "))
		}
		if len(o.svc.Volumes) > 0 {
			c.warn(o.compose, "volumes are not mounted in the init task")
		}
		if len(o.svc.Files) > 0 {
			c.warn(o.compose, "configs and secrets are not mounted in the init task: put them in its command or the app's env")
		}
		for _, k := range o.deps {
			if o.depCond[k] != "" {
				c.warn(o.compose, "waits for %s: init tasks start with the service's own wait for its dependencies, so it must retry until %s answers (a failed init task is restarted)", k, k)
			}
		}
	}
	for w, ns := range inits {
		if len(ns) > 1 {
			c.warn(w.compose, "init tasks %s run at the same time before it (one-shot steps are not ordered in flotila)", strings.Join(ns, ", "))
		}
	}
}

var secretKeyRe = regexp.MustCompile(`(?i)(PASSWORD|SECRET|TOKEN|_KEY$|^KEY$|CREDENTIAL)`)

// initTask adds the one-shot service o to w as an init task.
func (c *conv) initTask(w, o *appSvc) {
	sc := app.Sidecar{Name: c.taskName(w, o.compose), Lifecycle: app.LifecycleInit,
		Command: o.svc.Command, Entrypoint: o.svc.Entrypoint, CPU: o.svc.CPU, MemoryMB: o.svc.MemoryMB,
		Container: o.svc.Container}
	appImage := sameSource(o, w)
	if !appImage {
		sc.Image = o.image
	}
	// The task inherits the waiter's env and links unless o sets a key to
	// another value (an inherited value wins); then it gets o's env alone.
	// A task in another image inherits only when it shares keys or links
	// with the waiter.
	var conflicts []string
	own := map[string]string{}
	shared := len(o.links) > 0
	for _, k := range slices.Sorted(maps.Keys(o.env)) {
		v, inW := w.env[k]
		switch {
		case !inW:
			own[k] = o.env[k]
		case v != o.env[k]:
			conflicts = append(conflicts, k)
		default:
			shared = true
		}
	}
	inherit := len(conflicts) == 0 && (appImage || shared)
	if len(conflicts) > 0 {
		own = maps.Clone(o.env)
		c.warn(o.compose, "env %s differs from %s's: the init task gets only its own env, not %s's env and database links", strings.Join(conflicts, ", "), w.compose, w.compose)
	} else if inherit {
		var missing []string
		for _, l := range o.links {
			if !slices.ContainsFunc(w.links, func(x app.DBLink) bool { return linkEqual(x, l) }) {
				missing = append(missing, l.DB)
			}
		}
		if len(missing) > 0 {
			c.warn(o.compose, "the init task gets %s's database links, not its own link to %s: link it to %s's app", w.compose, strings.Join(missing, ", "), w.compose)
		}
	}
	if len(own) > 0 {
		sc.Env = own
		var secret []string
		for _, k := range slices.Sorted(maps.Keys(own)) {
			if secretKeyRe.MatchString(k) {
				secret = append(secret, k)
			}
		}
		if len(secret) > 0 {
			c.warn(o.compose, "init task env %s is stored in the app's spec, not as a secret: move it to the app's env", strings.Join(secret, ", "))
		}
		if len(own) > app.MaxSidecarEnv {
			c.warn(o.compose, "an init task has at most %d env variables: move the rest to the app's env", app.MaxSidecarEnv)
		}
	}
	if inherit != appImage {
		sc.InheritEnv = &inherit
	}
	if len(w.svc.Sidecars) >= app.MaxSidecars {
		c.warn(o.compose, "%s has %d tasks already: not added as an init task", w.compose, app.MaxSidecars)
		return
	}
	w.svc.Sidecars = append(w.svc.Sidecars, sc)
	how := "its image"
	if appImage {
		how = "the app's image"
	}
	c.warn(o.compose, "runs as init task %s of %s (in %s) before it starts, every time an instance starts", sc.Name, w.compose, how)
}

func linkEqual(a, b app.DBLink) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// taskName is a free task name in w's group for the compose service n.
func (c *conv) taskName(w *appSvc, n string) string {
	base := Name(n)
	if len(base) > app.MaxSidecarNameLen-3 {
		base = strings.TrimRight(base[:app.MaxSidecarNameLen-3], "-")
	}
	if base == "" || slices.Contains(app.ReservedTaskNames, base) {
		base = strings.TrimPrefix(base+"-init", "-")
	}
	name := base
	for i := 2; slices.ContainsFunc(w.svc.Sidecars, func(s app.Sidecar) bool { return s.Name == name }); i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	return name
}

// migrationRe tells a migration step by its name or command.
var migrationRe = regexp.MustCompile(`(?i)migrat|db:(prepare|setup)|alembic|flyway|liquibase|goose|dbmate|schema:update`)

// MigrationLike tells a migration step by its name or command line.
func MigrationLike(s string) bool { return migrationRe.MatchString(s) }

// SecretKey tells an env name that looks like it holds a secret.
func SecretKey(k string) bool { return secretKeyRe.MatchString(k) }

// releases turns restart: "no" services nobody waits for into their app's
// release command, or leaves them as services with count 0.
func (c *conv) releases(groups [][]*appSvc) [][]*appSvc {
	for gi, g := range groups {
		var keep []*appSvc
		for i, a := range g {
			if a.restart != "no" {
				keep = append(keep, a)
				continue
			}
			why := ""
			switch {
			case i == 0:
				why = "no other service shares its image, env and links, so it is no app's release command"
			case !migrationRe.MatchString(a.compose + " " + strings.Join(a.svc.Command, " ")):
				why = "it does not look like a migration, so it is not made the release command"
			case len(a.svc.Command) == 0:
				why = "it has no command to run as the release command"
			case !slices.Equal(a.svc.Entrypoint, g[0].svc.Entrypoint):
				why = "its entrypoint differs from " + g[0].compose + "'s, which the release command runs with"
			case c.release[a.app] != nil:
				why = "the app has a release command already"
			}
			if why != "" {
				c.warn(a.compose, "restart: no (a one-off task?): flotila restarts services that exit, so it gets count 0 (not running): %s; run it with flotila run, as an init task or as the release command", why)
				keep = append(keep, a)
				continue
			}
			if c.release == nil {
				c.release = map[string][]string{}
			}
			c.release[a.app] = a.svc.Command
			c.warn(a.compose, "restart: no: runs as the release command of %s, once for each new image before it is deployed", a.app)
		}
		groups[gi] = keep
	}
	return groups
}
