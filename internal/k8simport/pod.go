package k8simport

import (
	"encoding/json"
	"maps"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
)

// ---- volumes ----

// volumes turns the main container's mounts into compose volumes,
// configs, secrets and tmpfs.
func (c *conv) volumes(subj string, w *workload, ct, s, top map[string]any) {
	podVols := map[string]map[string]any{}
	for _, v := range asList(w.pod["volumes"]) {
		vm := asMap(v)
		podVols[str(vm["name"])] = vm
	}
	var vols, configs, secrets []any
	for _, m := range asList(ct["volumeMounts"]) {
		mm := asMap(m)
		name, target, sub := str(mm["name"]), path.Clean("/"+str(mm["mountPath"])), str(mm["subPath"])
		v := podVols[name]
		switch {
		case v == nil && slices.Contains(w.claims, name), v != nil && v["persistentVolumeClaim"] != nil:
			src := w.compose + "-" + name
			if v != nil {
				src = str(asMap(v["persistentVolumeClaim"])["claimName"])
			}
			if sub != "" {
				c.warn(subj, "volume %s: subPath %s dropped, the whole volume is mounted at %s", name, sub, target)
			}
			vol := map[string]any{"type": "volume", "source": src, "target": target, "volume": map[string]any{"nocopy": true}}
			if mm["readOnly"] == true {
				vol["read_only"] = true
			}
			vols = append(vols, vol)
			tv := asMap(top["volumes"])
			if tv == nil {
				tv = map[string]any{}
				top["volumes"] = tv
			}
			tv[src] = map[string]any{}
		case v == nil:
			c.warn(subj, "volume mount %s: no such volume in the pod: dropped", name)
		case v["configMap"] != nil:
			configs = append(configs, c.files(subj, w.ns, "config", asMap(v["configMap"]), str(asMap(v["configMap"])["name"]), target, sub, top)...)
		case v["secret"] != nil:
			configsOrSecrets := c.files(subj, w.ns, "secret", asMap(v["secret"]), str(asMap(v["secret"])["secretName"]), target, sub, top)
			secrets = append(secrets, configsOrSecrets...)
		case v["emptyDir"] != nil:
			ed := asMap(v["emptyDir"])
			if str(ed["medium"]) == "Memory" {
				t := map[string]any{"type": "tmpfs", "target": target}
				if sz := str(ed["sizeLimit"]); sz != "" {
					if f, ok := quantity(sz); ok && f > 0 && f < 1<<50 {
						t["tmpfs"] = map[string]any{"size": strconv.FormatInt(int64(f), 10)}
					}
				}
				vols = append(vols, t)
				continue
			}
			c.warn(subj, "emptyDir %s dropped: the container's own filesystem is its scratch space (disk_mb sets its size); a directory shared between containers is not supported", name)
		case v["hostPath"] != nil:
			c.warn(subj, "hostPath %s dropped: flotila gives apps no host access", name)
		default:
			c.warn(subj, "volume %s (projected, downward API or a storage driver) dropped", name)
		}
	}
	if len(vols) > 0 {
		s["volumes"] = vols
	}
	if len(configs) > 0 {
		s["configs"] = configs
	}
	if len(secrets) > 0 {
		s["secrets"] = secrets
	}
}

// files makes compose configs (or secrets) of a ConfigMap (Secret)
// mounted at target: a file per key, or the one key subPath names.
func (c *conv) files(subj, ns, kind string, vol map[string]any, name, target, sub string, top map[string]any) []any {
	var src map[string]string
	if kind == "config" {
		src = c.cms[ns+"/"+name]
	} else {
		src = c.secrets[ns+"/"+name]
	}
	what := map[string]string{"config": "ConfigMap", "secret": "Secret"}[kind]
	if src == nil {
		if vol["optional"] != true {
			c.warn(subj, "%s %s is not in these manifests: its files are dropped", what, name)
		}
		return nil
	}
	type item struct {
		key, path string
		mode      any
	}
	var items []item
	if l := asList(vol["items"]); len(l) > 0 {
		for _, it := range l {
			im := asMap(it)
			items = append(items, item{str(im["key"]), str(im["path"]), im["mode"]})
		}
	} else {
		for _, k := range slices.Sorted(maps.Keys(src)) {
			items = append(items, item{k, k, nil})
		}
	}
	defs := asMap(top[kind+"s"])
	if defs == nil {
		defs = map[string]any{}
		top[kind+"s"] = defs
	}
	var out []any
	for _, it := range items {
		content, ok := src[it.key]
		if !ok {
			c.warn(subj, "%s %s has no key %s: dropped", what, name, it.key)
			continue
		}
		p := path.Clean(it.path)
		t := path.Join(target, p)
		if sub != "" {
			if sub != p {
				continue
			}
			t = target
		}
		if strings.HasPrefix(p, "..") || path.IsAbs(p) {
			c.warn(subj, "%s %s: path %s leaves the mount: dropped", what, name, it.path)
			continue
		}
		def := name + "/" + it.key
		if d := asMap(defs[def]); d != nil && d["content"] != content {
			def = ns + "/" + def // the same name in another namespace
		}
		defs[def] = map[string]any{"content": content}
		e := map[string]any{"source": def, "target": t}
		mode := it.mode
		if mode == nil {
			mode = vol["defaultMode"]
		}
		if mode != nil {
			e["mode"] = mode
		}
		out = append(out, e)
	}
	return out
}

// ---- sidecars ----

// sidecar adds another container of the pod as a task of the service.
func (c *conv) sidecar(w *workload, e *extras, ct map[string]any, mainImage, lifecycle string) {
	subj := w.id() + " container " + str(ct["name"])
	if len(e.sidecars) >= app.MaxSidecars {
		c.warn(subj, "dropped: a service has at most %d tasks besides its own", app.MaxSidecars)
		return
	}
	base := compose.Name(str(ct["name"]))
	if len(base) > app.MaxSidecarNameLen-3 {
		base = strings.TrimRight(base[:app.MaxSidecarNameLen-3], "-")
	}
	if base == "" || slices.Contains(app.ReservedTaskNames, base) {
		base = strings.TrimPrefix(base+"-task", "-")
	}
	name := base
	for i := 2; slices.ContainsFunc(e.sidecars, func(s app.Sidecar) bool { return s.Name == name }); i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	sc := app.Sidecar{Name: name, Lifecycle: lifecycle,
		Entrypoint: litAll(strList(ct["command"])), Command: litAll(strList(ct["args"]))}
	if hasVarRef(strList(ct["command"])) || hasVarRef(strList(ct["args"])) {
		c.warn(subj, "command uses $(VAR): Kubernetes fills it from the env, flotila does not (run it through sh -c with ${VAR})")
	}
	img := str(ct["image"])
	if img != mainImage {
		sc.Image = img
	}
	own := c.env(subj, w.ns, ct)
	mainEnv := c.env(w.id(), w.ns, w.main)
	env := map[string]string{}
	var conflicts []string
	for _, k := range slices.Sorted(maps.Keys(own)) {
		v, inMain := mainEnv[k]
		switch {
		case sc.Image != "" || !inMain:
			env[k] = lit(str(own[k]))
		case v != own[k]:
			conflicts = append(conflicts, k)
		}
	}
	if len(conflicts) > 0 {
		env = map[string]string{}
		for k, v := range own {
			env[k] = lit(str(v))
		}
		f := false
		sc.InheritEnv = &f
		c.warn(subj, "env %s differs from the main container's: the task gets only its own env", strings.Join(conflicts, ", "))
	}
	if len(env) > app.MaxSidecarEnv {
		c.warn(subj, "a task has at most %d env variables: move the rest to the app's env", app.MaxSidecarEnv)
	}
	if len(env) > 0 {
		sc.Env = env
		var secret []string
		for _, k := range slices.Sorted(maps.Keys(env)) {
			if compose.SecretKey(k) {
				secret = append(secret, k)
			}
		}
		if len(secret) > 0 {
			c.warn(subj, "task env %s is stored in the app's spec, not as a secret: move it to the app's env", strings.Join(secret, ", "))
		}
	}
	cpu, mem, _ := c.resources(subj, asMap(ct["resources"]))
	if f, err := strconv.ParseFloat(cpu, 64); err == nil {
		sc.CPU = max(10, int(math.Min(math.Round(f*1000), 1e6)))
	}
	if n, err := strconv.ParseInt(mem, 10, 64); err == nil {
		sc.MemoryMB = max(16, int(min(n>>20, 1<<20)))
	}
	ctr := &app.Container{}
	if u := str(asMap(ct["securityContext"])["runAsUser"]); u != "" {
		ctr.User = u
		if g := str(asMap(ct["securityContext"])["runAsGroup"]); g != "" {
			ctr.User += ":" + g
		}
	}
	ctr.WorkingDir = str(ct["workingDir"])
	ctr.ReadOnly, ctr.CapDrop, ctr.NoNewPrivileges = c.hardening(subj, asMap(ct["securityContext"]))
	if checked, err := app.CheckContainer(ctr); err != nil {
		c.warn(subj, "container options dropped: %s", strings.TrimPrefix(err.Error(), "container: "))
	} else if checked != nil {
		sc.Container = checked
	}
	if len(asList(ct["ports"])) > 0 {
		c.warn(subj, "ports dropped: flotila routes to the service's own container")
	}
	if len(asList(ct["volumeMounts"])) > 0 {
		c.warn(subj, "volume mounts dropped: tasks mount no volumes")
	}
	e.sidecars = append(e.sidecars, sc)
	how := "a sidecar task"
	if lifecycle == app.LifecycleInit {
		how = "an init task"
	}
	c.warn(subj, "runs as %s %s next to the service", how, name)
}

// ---- jobs and cron jobs ----

// job converts a Job that looks like a migration into a one-shot compose
// service, which becomes the release command of the app with the same
// image and env.
func (c *conv) job(x *obj, services, top map[string]any) {
	pod := asMap(asMap(asMap(x.m["spec"])["template"])["spec"])
	cts := asList(pod["containers"])
	if len(cts) == 0 {
		c.warn(x.id(), "no containers: skipped")
		return
	}
	ct := asMap(cts[0])
	line := x.name + " " + strings.Join(append(strList(ct["command"]), strList(ct["args"])...), " ")
	if !compose.MigrationLike(line) {
		c.warn(x.id(), "a one-off task: not converted (run it with flotila run)")
		return
	}
	if len(cts) > 1 || len(asList(pod["initContainers"])) > 0 {
		c.warn(x.id(), "only its first container is converted")
	}
	s := c.container(x.id(), x.ns, ct)
	s["environment"] = c.env(x.id(), x.ns, ct)
	jobCommand(c, x.id(), s)
	s["restart"] = "no"
	if len(asList(ct["volumeMounts"])) > 0 {
		c.warn(x.id(), "volume mounts dropped: the release command mounts no volumes")
	}
	services[c.name(x.name)] = s
}

// jobCommand: a Job's command without args runs with the image's
// entrypoint (as the release command and cron entries do).
func jobCommand(c *conv, subj string, s map[string]any) {
	if s["entrypoint"] != nil && s["command"] == nil {
		s["command"] = s["entrypoint"]
		delete(s, "entrypoint")
		c.warn(subj, "its command (which replaces the image's entrypoint in Kubernetes) runs as a command after the image's entrypoint")
	}
}

// cronJob makes a cron entry of the app running the same image, or an app
// of its own with no running instance.
func (c *conv) cronJob(x *obj, works []*workload, services, top map[string]any) {
	spec := asMap(x.m["spec"])
	pod := asMap(asMap(asMap(asMap(spec["jobTemplate"])["spec"])["template"])["spec"])
	cts := asList(pod["containers"])
	if len(cts) == 0 {
		c.warn(x.id(), "no containers: skipped")
		return
	}
	ct := asMap(cts[0])
	if len(cts) > 1 || len(asList(pod["initContainers"])) > 0 {
		c.warn(x.id(), "only its first container is converted")
	}
	sched, tz, ok := schedule(str(spec["schedule"]))
	if !ok {
		c.warn(x.id(), "schedule %q is not five cron fields: dropped", str(spec["schedule"]))
		return
	}
	if v := str(spec["timeZone"]); v != "" {
		tz = v
	}
	if _, err := time.LoadLocation(tz); tz != "" && (err != nil || tz == "Local") {
		c.warn(x.id(), "time zone %q unknown: UTC", tz)
		tz = ""
	}
	cr := app.Cron{Name: compose.Name(x.name), Schedule: sched, TimeZone: tz, Suspended: spec["suspend"] == true}
	if cr.Name == "" {
		cr.Name = "cron"
	}
	cmd, args := strList(ct["command"]), strList(ct["args"])
	switch {
	case len(args) > 0:
		cr.Entrypoint, cr.Command = litAll(cmd), litAll(args)
	case len(cmd) > 0:
		cr.Command = litAll(cmd)
		c.warn(x.id(), "its command runs with the image's entrypoint")
	default:
		c.warn(x.id(), "no command: flotila's cron entries name one (the image's default command is not run): dropped")
		return
	}
	if len(cr.Command) > 64 {
		c.warn(x.id(), "command has more than 64 arguments: dropped")
		return
	}
	if hasVarRef(cmd) || hasVarRef(args) {
		c.warn(x.id(), "command uses $(VAR): Kubernetes fills it from the env, flotila does not (run it through sh -c with ${VAR})")
	}
	cpu, mem, _ := c.resources(x.id(), asMap(ct["resources"]))
	if f, err := strconv.ParseFloat(cpu, 64); err == nil {
		cr.CPU = max(10, int(math.Min(math.Round(f*1000), 1e6)))
	}
	if n, err := strconv.ParseInt(mem, 10, 64); err == nil {
		cr.MemoryMB = max(16, int(min(n>>20, 1<<20)))
	}
	if v := str(spec["concurrencyPolicy"]); v == "Replace" {
		c.warn(x.id(), "concurrencyPolicy Replace: flotila skips a run while the previous one still runs")
	}
	env := c.env(x.id(), x.ns, ct)
	img := str(ct["image"])
	for _, w := range works {
		if w.db || w.main == nil || str(w.main["image"]) != img {
			continue
		}
		mainEnv := c.env(w.id(), w.ns, w.main)
		var diff []string
		for _, k := range slices.Sorted(maps.Keys(env)) {
			if v, ok := mainEnv[k]; !ok || v != env[k] {
				diff = append(diff, k)
			}
		}
		if len(diff) > 0 {
			c.warn(x.id(), "env %s differs from %s's: cron entries run with the app's env, so they get %s's values", strings.Join(diff, ", "), w.id(), w.id())
		}
		c.crons[w.compose] = append(c.crons[w.compose], cr)
		c.warn(x.id(), "a cron entry %s of the app of %s (same image)", cr.Name, w.id())
		return
	}
	n := c.name(x.name)
	s := c.container(x.id(), x.ns, ct)
	delete(s, "entrypoint")
	delete(s, "command")
	s["environment"] = env
	setDeploy(s, "replicas", "0")
	services[n] = s
	c.crons[n] = append(c.crons[n], cr)
	c.warn(x.id(), "no workload runs its image: an app of its own with no running instance (count 0) runs the cron entry %s", cr.Name)
}

var cronMacros = map[string]string{"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *",
	"@weekly": "0 0 * * 0", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *"}

// schedule reads a CronJob schedule: five fields or a macro, optionally
// after CRON_TZ= or TZ=.
func schedule(s string) (expr, tz string, ok bool) {
	f := strings.Fields(s)
	if len(f) > 0 && (strings.HasPrefix(f[0], "CRON_TZ=") || strings.HasPrefix(f[0], "TZ=")) {
		_, tz, _ = strings.Cut(f[0], "=")
		f = f[1:]
	}
	if len(f) == 1 {
		if m, ok := cronMacros[f[0]]; ok {
			return m, tz, true
		}
	}
	if len(f) != 5 {
		return "", "", false
	}
	return strings.Join(f, " "), tz, true
}

// ---- hooks ----

// serviceHook adds what compose cannot say to an app service.
func (c *conv) serviceHook(n string, sv *app.Service) {
	e := c.extras[n]
	if e == nil {
		return
	}
	sv.Sidecars = append(sv.Sidecars, e.sidecars...)
	c.probe(e.w.id(), sv, e)
	switch {
	case len(sv.Domains) == 0 || len(e.paths) == 0:
	case len(e.paths) > 1:
		c.warn(e.w.id(), "routed with the paths %s: a flotila service has one path prefix on its domains, so it gets the whole domains", strings.Join(e.paths, ", "))
	case e.paths[0] != "":
		sv.Path, sv.StripPrefix = e.paths[0], e.strip
		c.warn(e.w.id(), "path %s on %s: another app of the project serves the rest of the domain", sv.Path, strings.Join(sv.Domains, ", "))
	}
	if e.uid > 0 {
		for i := range sv.Volumes {
			sv.Volumes[i].UID = e.uid
		}
	}
}

// appHook adds the cron entries of the app's compose services.
func (c *conv) appHook(name string, services []string, entry map[string]any) {
	var crons []app.Cron
	for _, s := range services {
		for _, cr := range c.crons[s] {
			base, n := cr.Name, cr.Name
			for i := 2; slices.ContainsFunc(crons, func(x app.Cron) bool { return x.Name == n }); i++ {
				suf := "-" + strconv.Itoa(i)
				n = strings.TrimRight(base[:min(len(base), 30-len(suf))], "-") + suf
			}
			cr.Name = n
			crons = append(crons, cr)
		}
	}
	if len(crons) == 0 {
		return
	}
	var l []any
	b, _ := json.Marshal(crons)
	json.Unmarshal(b, &l)
	entry["cron"] = l
}

// probe turns the readiness probe (else the liveness probe) into the
// service's health check; the liveness probe's threshold restarts an
// instance.
func (c *conv) probe(subj string, sv *app.Service, e *extras) {
	p := e.health
	if p == nil {
		p = e.liveness
	}
	if p == nil {
		return
	}
	h := &app.HealthCheck{}
	portOf := func(v any) {
		if n := containerPort(e.w, v); n > 0 && sv.Port > 0 && n != sv.Port {
			c.warn(subj, "the probe checks port %d: flotila checks the service's port %d", n, sv.Port)
		}
	}
	switch {
	case p["httpGet"] != nil:
		g := asMap(p["httpGet"])
		if sv.Port == 0 {
			c.warn(subj, "HTTP probe dropped: the service has no port")
			return
		}
		portOf(g["port"])
		h.Path = str(g["path"])
		if h.Path == "" || !strings.HasPrefix(h.Path, "/") {
			h.Path = "/" + h.Path
		}
		if strings.EqualFold(str(g["scheme"]), "HTTPS") {
			c.warn(subj, "the probe uses HTTPS: flotila checks over HTTP")
		}
		if hs := str(g["host"]); hs != "" {
			h.Host = hs
		}
		for _, hd := range asList(g["httpHeaders"]) {
			hm := asMap(hd)
			k, v := str(hm["name"]), str(hm["value"])
			if strings.EqualFold(k, "Host") {
				h.Host = v
				continue
			}
			if h.Headers == nil {
				h.Headers = map[string]string{}
			}
			h.Headers[k] = v
		}
	case p["tcpSocket"] != nil:
		if sv.Port == 0 {
			c.warn(subj, "TCP probe dropped: the service has no port")
			return
		}
		portOf(asMap(p["tcpSocket"])["port"])
		h.Type = app.CheckTCP
	case p["exec"] != nil:
		h.Type, h.Command = app.CheckCommand, litAll(strList(asMap(p["exec"])["command"]))
		if len(h.Command) == 0 {
			return
		}
	case p["grpc"] != nil:
		if sv.Port == 0 {
			c.warn(subj, "gRPC probe dropped: the service has no port")
			return
		}
		g := asMap(p["grpc"])
		portOf(g["port"])
		h.Type, h.GRPCService = app.CheckGRPC, str(g["service"])
	default:
		return
	}
	secs := func(m map[string]any, k string, def int) int {
		if n, err := strconv.Atoi(str(m[k])); err == nil && n >= 0 {
			return n
		}
		return def
	}
	iv := min(max(time.Duration(secs(p, "periodSeconds", 10))*time.Second, app.CheckMinInterval), app.CheckMaxInterval)
	to := min(max(time.Duration(secs(p, "timeoutSeconds", 1))*time.Second, app.CheckMinTimeout), app.CheckMaxTimeout)
	if to >= iv {
		to = iv / 2
	}
	h.Interval, h.Timeout = dur(iv), dur(to)
	if l := e.liveness; l != nil {
		h.Failures = min(max(secs(l, "failureThreshold", 3), 1), app.CheckMaxFailures)
		grace := time.Duration(secs(l, "initialDelaySeconds", 0)) * time.Second
		if s := e.startup; s != nil {
			grace = max(grace, time.Duration(secs(s, "initialDelaySeconds", 0)+secs(s, "failureThreshold", 3)*secs(s, "periodSeconds", 10))*time.Second)
		}
		if grace > 0 {
			h.Grace = dur(min(grace, app.CheckMaxGrace))
		}
		c.warn(subj, "an instance is restarted after %d failed health checks in a row (the liveness probe's threshold)", h.Failures)
	}
	sv.Check = h
}

// dur writes 1m for 60s.
func dur(d time.Duration) string {
	if d%time.Minute == 0 {
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	if d%time.Second == 0 {
		return strconv.Itoa(int(d/time.Second)) + "s"
	}
	return strconv.Itoa(int(d/time.Millisecond)) + "ms"
}
