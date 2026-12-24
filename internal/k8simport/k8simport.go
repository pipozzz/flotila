// Package k8simport converts Kubernetes manifests into a flotila.yaml for
// one project environment, best effort, like the docker-compose importer:
// whatever has no flotila equivalent is dropped with a warning, and
// nothing changes until the file is planned and applied.
//
// The manifests become a compose document first, so the compose
// importer's rules apply as they are (internal/compose): well-known
// database images become flotila databases, env values pointing at them
// become database links, one-shot containers become init tasks or the
// release command, images and env shared by workloads become one app with
// several services. What compose has no words for (probes, sidecar
// containers, Ingress paths, CronJobs) is added through compose.Hooks.
//
//   - Deployment, StatefulSet, ReplicaSet, DaemonSet (one instance per
//     node is not supported) and Pod: an app service per workload, named
//     after the Service selecting it (the host name other workloads use).
//   - Service: the port; Ingress: hosts → domains, a path prefix → path.
//   - ConfigMap and Secret: env through env/envFrom, config files when
//     mounted as volumes; Secret data is decoded and written into the
//     file with a warning.
//   - PersistentVolumeClaim and volumeClaimTemplates: volumes (sizes are
//     not kept); emptyDir with medium Memory: tmpfs.
//   - CronJob: a cron entry of the app running the same image, else an app
//     of its own with no running instance; a Job that looks like a
//     migration: the app's release command.
//
// Helm charts are rendered first (helm template), then imported.
package k8simport

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/paasimport"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// Options of a conversion.
type Options struct {
	Project     string
	Environment string
}

// MaxObjects bounds the manifests read (documents and List items).
const MaxObjects = 1000

// From names the source in the flotila.yaml header.
const From = "Kubernetes manifests"

// YAML renders the document as flotila.yaml.
func YAML(f *app.ProjectFile) ([]byte, error) { return paasimport.YAML(f, From) }

// obj is one Kubernetes object.
type obj struct {
	kind, name, ns string
	m              map[string]any
}

func (o *obj) id() string { return o.kind + "/" + o.name }

// workload is a pod template to run: a Deployment and the like, a Job or
// a CronJob.
type workload struct {
	obj
	pod      map[string]any
	labels   map[string]string // the pod template's labels
	replicas any               // nil: not set
	claims   []string          // volumeClaimTemplates
	compose  string            // its compose service name
	main     map[string]any    // the main container
	db       bool              // the main container is a database image
	ports    []int             // ports the Services and Ingresses route to, preferred first
}

// svcObj is a Kubernetes Service.
type svcObj struct {
	obj
	selector map[string]string
	ports    []svcPort
	targets  []*workload
}

type svcPort struct {
	name   string
	port   int
	target any // number or a container port's name
}

// extras are what compose.Hooks adds to a compose service.
type extras struct {
	w        *workload
	sidecars []app.Sidecar
	health   map[string]any // readiness or liveness probe
	liveness map[string]any
	startup  map[string]any
	domains  []string
	paths    []string
	strip    bool
	uid      int
}

type conv struct {
	warnings     []string
	cms          map[string]map[string]string // ns/name → data
	secrets      map[string]map[string]string
	extras       map[string]*extras // compose service → extras
	crons        map[string][]app.Cron
	used         map[string]bool // compose service names
	hosts        []hostRule
	warnedSecret map[string]bool
}

func (c *conv) warn(subj, f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	if subj != "" {
		msg = subj + ": " + msg
	}
	if !slices.Contains(c.warnings, msg) {
		c.warnings = append(c.warnings, msg)
	}
}

// Convert reads Kubernetes manifests (YAML documents separated by ---,
// or JSON; List objects are unpacked) and returns the flotila.yaml
// document and the warnings about what was dropped or changed.
func Convert(data []byte, o Options) (*app.ProjectFile, []string, error) {
	docs, err := yamlx.ToJSONAll(data, MaxObjects)
	if err != nil {
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	c := &conv{cms: map[string]map[string]string{}, secrets: map[string]map[string]string{},
		extras: map[string]*extras{}, crons: map[string][]app.Cron{}, used: map[string]bool{}, warnedSecret: map[string]bool{}}
	var objs []*obj
	for _, js := range docs {
		var v any
		dec := json.NewDecoder(bytes.NewReader(js))
		dec.UseNumber()
		if dec.Decode(&v) != nil {
			continue
		}
		c.collect(v, &objs)
		if len(objs) > MaxObjects {
			return nil, nil, fmt.Errorf("more than %d objects", MaxObjects)
		}
	}
	if len(objs) == 0 {
		return nil, nil, errors.New("no Kubernetes objects (kind, metadata.name) found")
	}

	// Objects without a namespace are in the one the others name (manifests
	// applied with kubectl -n leave it out), else in default.
	nss := map[string]bool{}
	for _, x := range objs {
		if x.ns != "" && !clusterScoped[x.kind] {
			nss[x.ns] = true
		}
	}
	def := "default"
	if len(nss) == 1 {
		for ns := range nss {
			def = ns
		}
	}
	for _, x := range objs {
		if x.ns == "" {
			x.ns = def
		}
	}
	if len(nss) == 0 {
		nss[def] = true
	}
	project := o.Project
	if project == "" {
		if len(nss) == 1 && !nss["default"] {
			for ns := range nss {
				project = compose.Name(ns)
			}
		}
	}
	if project == "" {
		return nil, nil, errors.New("project: give one (the manifests have no namespace to name it after)")
	}
	if err := app.ValidProject(project); err != nil {
		return nil, nil, err
	}
	env := o.Environment
	if env == "" {
		env = "production"
	}
	if err := app.ValidSegment("environment", env); err != nil {
		return nil, nil, err
	}
	if len(nss) > 1 {
		c.warn("", "namespaces %s are all converted into one flotila environment", strings.Join(slices.Sorted(maps.Keys(nss)), ", "))
	}

	doc := c.build(objs)
	if len(asMap(doc["services"])) == 0 {
		return nil, nil, errors.New("no workloads (Deployment, StatefulSet, DaemonSet, Pod, CronJob or a migration Job) to convert")
	}
	f, cw, err := compose.ConvertDoc(escAll(doc).(map[string]any), project, env, compose.Hooks{Service: c.serviceHook, App: c.appHook})
	if err != nil {
		return nil, nil, err
	}
	return f, append(c.warnings, cw...), nil
}

// collect adds the objects of a document, unpacking Lists.
func (c *conv) collect(v any, out *[]*obj) {
	m := asMap(v)
	if m == nil {
		c.warn("", "a document that is not an object: skipped")
		return
	}
	kind := str(m["kind"])
	if strings.HasSuffix(kind, "List") {
		for _, it := range asList(m["items"]) {
			if len(*out) > MaxObjects {
				return
			}
			c.collect(it, out)
		}
		return
	}
	md := asMap(m["metadata"])
	name := str(md["name"])
	if kind == "" || name == "" {
		c.warn("", "an object without kind or metadata.name: skipped")
		return
	}
	*out = append(*out, &obj{kind: kind, name: name, ns: str(md["namespace"]), m: m})
}

// clusterScoped kinds name no namespace.
var clusterScoped = map[string]bool{"Namespace": true, "ClusterRole": true, "ClusterRoleBinding": true, "ClusterIssuer": true,
	"StorageClass": true, "PersistentVolume": true, "IngressClass": true, "CustomResourceDefinition": true, "PriorityClass": true}

// ignored are kinds with nothing to convert, and why.
var ignored = map[string]string{
	"Namespace":               "",
	"ServiceAccount":          "flotila needs no service accounts or RBAC",
	"Role":                    "flotila needs no service accounts or RBAC",
	"RoleBinding":             "flotila needs no service accounts or RBAC",
	"ClusterRole":             "flotila needs no service accounts or RBAC",
	"ClusterRoleBinding":      "flotila needs no service accounts or RBAC",
	"HorizontalPodAutoscaler": "set autoscale on the service (CPU, memory, requests per second or a custom metric)",
	"PodDisruptionBudget":     "flotila deploys one instance at a time and drains nodes itself",
	"NetworkPolicy":           "network isolation between projects is a cluster setting in flotila",
	"Certificate":             "flotila gets TLS certificates for domains itself",
	"Issuer":                  "flotila gets TLS certificates for domains itself",
	"ClusterIssuer":           "flotila gets TLS certificates for domains itself",
	"ServiceMonitor":          "a service's metrics setting scrapes its Prometheus endpoint",
	"IngressClass":            "",
	"StorageClass":            "",
	"PersistentVolume":        "",
	"LimitRange":              "project quotas limit resources in flotila",
	"ResourceQuota":           "project quotas limit resources in flotila",
}

// build turns the objects into a compose document.
func (c *conv) build(objs []*obj) map[string]any {
	var works []*workload
	var svcs []*svcObj
	var ingresses, jobs, crons []*obj
	other := map[string]int{}
	for _, x := range objs {
		switch x.kind {
		case "ConfigMap":
			c.cms[x.ns+"/"+x.name] = c.configMap(x)
		case "Secret":
			c.secrets[x.ns+"/"+x.name] = c.secret(x)
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Pod":
			if w := c.workload(x); w != nil {
				works = append(works, w)
			}
		case "Service":
			svcs = append(svcs, c.service(x))
		case "Ingress":
			ingresses = append(ingresses, x)
		case "Job":
			jobs = append(jobs, x)
		case "CronJob":
			crons = append(crons, x)
		case "PersistentVolumeClaim":
			c.warn(x.id(), "a volume where a workload mounts it; its size and storage class are not kept (flotila volumes are directories on a node's disk)")
		default:
			if why, ok := ignored[x.kind]; ok {
				if why != "" {
					c.warn("", "%s not converted: %s", x.kind, why)
				}
				continue
			}
			other[x.kind]++
		}
	}
	if len(other) > 0 {
		var ks []string
		for _, k := range slices.Sorted(maps.Keys(other)) {
			ks = append(ks, fmt.Sprintf("%s (%d)", k, other[k]))
		}
		c.warn("", "kinds not converted: %s", strings.Join(ks, ", "))
	}

	// Services select workloads; a workload takes its Service's name, the
	// host name the others reach it by.
	for _, s := range svcs {
		if len(s.selector) == 0 {
			continue
		}
		for _, w := range works {
			if w.ns == s.ns && subset(s.selector, w.labels) {
				s.targets = append(s.targets, w)
			}
		}
		if len(s.targets) == 0 {
			c.warn(s.id(), "selects no workload in these manifests: dropped")
		}
		if len(s.targets) > 1 {
			var ns []string
			for _, w := range s.targets {
				ns = append(ns, w.id())
			}
			c.warn(s.id(), "selects %s: flotila routes a name to one service, %s is used", strings.Join(ns, ", "), s.targets[0].id())
		}
	}
	slices.SortStableFunc(svcs, func(a, b *svcObj) int { return strings.Compare(a.name, b.name) })
	for _, w := range works {
		for _, s := range svcs {
			if len(s.targets) > 0 && s.targets[0] == w {
				w.compose = c.name(s.name)
				break
			}
		}
	}
	for _, w := range works {
		if w.compose == "" {
			w.compose = c.name(w.name)
		}
	}
	for _, s := range svcs {
		if len(s.targets) > 0 {
			c.alias(s.name, s.ns, s.targets[0].compose)
			c.servicePorts(s, s.targets[0])
		}
	}
	for _, w := range works {
		c.alias(w.name, w.ns, w.compose) // a StatefulSet's governing headless name, often
	}

	services := map[string]any{}
	top := map[string]any{"services": services}
	for _, x := range ingresses {
		c.ingress(x, svcs)
	}
	for _, w := range works {
		w.main = c.mainContainer(w)
		if w.main == nil {
			continue
		}
		if kind, ok := compose.DatabaseKind(str(w.main["image"])); ok {
			w.db = true
			if x := c.extras[w.compose]; x != nil && len(x.domains) > 0 {
				c.warn(w.id(), "an Ingress routes to it, but it becomes a flotila %s, reachable only from linked apps: domains dropped", kind)
			}
		}
		c.compose(w, services, top)
	}
	for _, x := range jobs {
		c.job(x, services, top)
	}
	for _, x := range crons {
		c.cronJob(x, works, services, top)
	}
	return top
}

// name is a free compose service name for n.
func (c *conv) name(n string) string {
	base := compose.Name(n)
	if base == "" {
		base = "app"
	}
	out := base
	for i := 2; c.used[out]; i++ {
		suf := "-" + strconv.Itoa(i)
		out = strings.TrimRight(base[:min(len(base), 30-len(suf))], "-") + suf
	}
	c.used[out] = true
	return out
}

func subset(sel, labels map[string]string) bool {
	for k, v := range sel {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func labelMap(v any) map[string]string {
	out := map[string]string{}
	for k, e := range asMap(v) {
		out[k] = str(e)
	}
	return out
}

func (c *conv) configMap(x *obj) map[string]string {
	out := map[string]string{}
	for k, v := range asMap(x.m["data"]) {
		out[k] = str(v)
	}
	if len(asMap(x.m["binaryData"])) > 0 {
		c.warn(x.id(), "binaryData dropped: flotila's config files are text (bake binary files into the image)")
	}
	return out
}

func (c *conv) secret(x *obj) map[string]string {
	out := map[string]string{}
	for k, v := range asMap(x.m["data"]) {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(str(v)))
		if err != nil {
			c.warn(x.id(), "key %s is not base64: dropped", k)
			continue
		}
		out[k] = string(b)
	}
	for k, v := range asMap(x.m["stringData"]) {
		out[k] = str(v)
	}
	switch t := str(x.m["type"]); t {
	case "", "Opaque", "kubernetes.io/basic-auth", "kubernetes.io/ssh-auth", "kubernetes.io/tls":
	case "kubernetes.io/dockerconfigjson", "kubernetes.io/dockercfg":
		c.warn(x.id(), "registry credentials: add them in flotila (Settings → Registries) instead")
	case "kubernetes.io/service-account-token":
		return nil
	}
	return out
}

// secretUsed warns once that a Secret's values are in the file.
func (c *conv) secretUsed(subj, name string) {
	if c.warnedSecret[name] {
		return
	}
	c.warnedSecret[name] = true
	c.warn(subj, "Secret %s: its values are written into this flotila.yaml (the API hides env values and secret files once applied): keep the file private", name)
}

// workload reads a Deployment, StatefulSet, DaemonSet, ReplicaSet or Pod.
func (c *conv) workload(x *obj) *workload {
	spec := asMap(x.m["spec"])
	w := &workload{obj: *x}
	if x.kind == "Pod" {
		w.pod = spec
		w.labels = labelMap(asMap(x.m["metadata"])["labels"])
		c.warn(x.id(), "a bare Pod becomes a service like a Deployment's (restarted when it exits)")
	} else {
		tpl := asMap(spec["template"])
		w.pod = asMap(tpl["spec"])
		w.labels = labelMap(asMap(tpl["metadata"])["labels"])
		w.replicas = spec["replicas"]
	}
	if w.pod == nil {
		c.warn(x.id(), "no pod template: skipped")
		return nil
	}
	if x.kind == "DaemonSet" {
		c.warn(x.id(), "a DaemonSet runs one instance per node; flotila runs a count of instances (placement can spread them over nodes)")
	}
	if x.kind == "StatefulSet" {
		for _, t := range asList(spec["volumeClaimTemplates"]) {
			if n := str(asMap(asMap(t)["metadata"])["name"]); n != "" {
				w.claims = append(w.claims, n)
			}
		}
	}
	return w
}

func (c *conv) service(x *obj) *svcObj {
	spec := asMap(x.m["spec"])
	s := &svcObj{obj: *x, selector: labelMap(spec["selector"])}
	for _, p := range asList(spec["ports"]) {
		pm := asMap(p)
		if proto := str(pm["protocol"]); proto != "" && proto != "TCP" {
			c.warn(x.id(), "port %s/%s: flotila routes TCP (a udp_port at the edge for UDP): dropped", str(pm["port"]), proto)
			continue
		}
		n, _ := strconv.Atoi(str(pm["port"]))
		sp := svcPort{name: str(pm["name"]), port: n, target: pm["targetPort"]}
		if sp.target == nil {
			sp.target = n
		}
		s.ports = append(s.ports, sp)
	}
	switch t := str(spec["type"]); t {
	case "ExternalName":
		c.warn(x.id(), "ExternalName %s: other apps reach it by that name directly; dropped", str(spec["externalName"]))
	case "LoadBalancer", "NodePort":
		c.warn(x.id(), "type %s: flotila publishes HTTP by domain at its edge; a TCP port is published with tcp_port: auto", t)
	}
	if len(s.selector) == 0 && str(spec["type"]) != "ExternalName" {
		c.warn(x.id(), "no selector (manual endpoints): dropped")
	}
	return s
}

// containerPort resolves a port (number or a container port's name) in
// the workload's containers.
func containerPort(w *workload, v any) int {
	if n, err := strconv.Atoi(str(v)); err == nil {
		return n
	}
	name := str(v)
	for _, ct := range asList(w.pod["containers"]) {
		for _, p := range asList(asMap(ct)["ports"]) {
			if pm := asMap(p); str(pm["name"]) == name {
				n, _ := strconv.Atoi(str(pm["containerPort"]))
				return n
			}
		}
	}
	return 0
}

func (c *conv) servicePorts(s *svcObj, w *workload) {
	for _, p := range s.ports {
		if n := containerPort(w, p.target); n > 0 && !slices.Contains(w.ports, n) {
			w.ports = append(w.ports, n)
		} else if n == 0 {
			c.warn(s.id(), "targetPort %s is not a port of %s: dropped", str(p.target), w.id())
		}
	}
}

// ---- host names ----

// hostRule rewrites a Kubernetes DNS name of a Service to the compose
// service name, which the compose importer recognizes in env values.
type hostRule struct {
	long  *regexp.Regexp // name.ns[.svc[.cluster.local]], pod-N.name.ns…
	short *regexp.Regexp // the bare name in a URL or host:port (only when it differs)
	bare  string
	to    string
}

func (c *conv) alias(name, ns, to string) {
	for _, h := range c.hosts {
		if h.bare == name && h.to == to {
			return
		}
	}
	q := regexp.QuoteMeta(name)
	r := hostRule{bare: name, to: to,
		long: regexp.MustCompile(`(^|[^A-Za-z0-9.-])(?:[a-z0-9-]+-[0-9]+\.)?` + q + `\.` + regexp.QuoteMeta(ns) + `(?:\.svc(?:\.cluster\.local)?)?\.?([^A-Za-z0-9.-]|$)`)}
	if name != to {
		r.short = regexp.MustCompile(`(//|@)` + q + `([:/?]|$)`)
	}
	c.hosts = append(c.hosts, r)
}

func (c *conv) rewriteHosts(v string) string {
	for _, h := range c.hosts {
		v = h.long.ReplaceAllString(v, "${1}"+h.to+"${2}")
		if h.short != nil {
			v = h.short.ReplaceAllString(v, "${1}"+h.to+"${2}")
			if v == h.bare {
				v = h.to
			}
		}
	}
	return v
}

// ---- ingress ----

func (c *conv) ingress(x *obj, svcs []*svcObj) {
	spec := asMap(x.m["spec"])
	ann := labelMap(asMap(x.m["metadata"])["annotations"])
	strip := false
	var dropped []string
	for _, k := range slices.Sorted(maps.Keys(ann)) {
		switch {
		case strings.HasSuffix(k, "/rewrite-target"):
			if v := ann[k]; v == "/" || v == "/$1" || v == "/$2" {
				strip = true
			} else {
				c.warn(x.id(), "rewrite-target %q: only stripping the path prefix is converted", v)
			}
		case k == "kubernetes.io/ingress.class" || strings.HasPrefix(k, "cert-manager.io/") || strings.HasSuffix(k, "/ssl-redirect") ||
			strings.HasSuffix(k, "/force-ssl-redirect") || strings.HasPrefix(k, "kubectl.kubernetes.io/") || strings.HasPrefix(k, "meta.helm.sh/"):
		default:
			dropped = append(dropped, k)
		}
	}
	if len(dropped) > 0 {
		c.warn(x.id(), "annotations %s dropped: the service's edge settings (rate_limit, allow_ips, basic_auth, headers, cors, limits) cover the common ones", strings.Join(dropped, ", "))
	}
	if len(asList(spec["tls"])) > 0 {
		c.warn(x.id(), "tls: flotila gets certificates for the domains itself (ACME); own certificates are uploaded in the project's settings")
	}
	if spec["defaultBackend"] != nil || spec["backend"] != nil {
		c.warn(x.id(), "default backend dropped: flotila routes by domain")
	}
	for _, r := range asList(spec["rules"]) {
		rm := asMap(r)
		host := strings.ToLower(str(rm["host"]))
		if host == "" {
			c.warn(x.id(), "a rule without a host: flotila routes by domain; dropped")
			continue
		}
		for _, p := range asList(asMap(rm["http"])["paths"]) {
			pm := asMap(p)
			be := asMap(pm["backend"])
			sname, port := str(asMap(be["service"])["name"]), asMap(asMap(be["service"])["port"])["number"]
			if sname == "" { // extensions/v1beta1
				sname, port = str(be["serviceName"]), be["servicePort"]
			}
			if pn := str(asMap(asMap(be["service"])["port"])["name"]); pn != "" {
				port = pn
			}
			var target *svcObj
			for _, s := range svcs {
				if s.name == sname && s.ns == x.ns {
					target = s
				}
			}
			if target == nil || len(target.targets) == 0 {
				c.warn(x.id(), "%s routes to Service %s, which runs no converted workload: dropped", host, sname)
				continue
			}
			w := target.targets[0]
			cport := 0
			for _, sp := range target.ports {
				if str(port) == strconv.Itoa(sp.port) || (sp.name != "" && str(port) == sp.name) {
					cport = containerPort(w, sp.target)
				}
			}
			if cport > 0 {
				w.ports = slices.DeleteFunc(w.ports, func(n int) bool { return n == cport })
				w.ports = append([]int{cport}, w.ports...)
			}
			e := c.extra(w)
			if !slices.Contains(e.domains, host) {
				e.domains = append(e.domains, host)
			}
			path := strings.TrimRight(str(pm["path"]), "/")
			if strings.ContainsAny(path, "()*$[]^|") {
				c.warn(x.id(), "path %s is a regular expression: dropped, %s gets the whole domain", str(pm["path"]), host)
				path = ""
			}
			if str(pm["pathType"]) == "Exact" && path != "" {
				c.warn(x.id(), "path %s is Exact: flotila routes it as a prefix", path)
			}
			if !slices.Contains(e.paths, path) {
				e.paths = append(e.paths, path)
			}
			e.strip = e.strip || (strip && path != "")
		}
	}
}

func (c *conv) extra(w *workload) *extras {
	e := c.extras[w.compose]
	if e == nil {
		e = &extras{w: w}
		c.extras[w.compose] = e
	}
	return e
}

// ---- workloads ----

// mainContainer picks the container the Services route to, else the one
// named like the workload, else the first.
func (c *conv) mainContainer(w *workload) map[string]any {
	cts := asList(w.pod["containers"])
	if len(cts) == 0 {
		c.warn(w.id(), "no containers: skipped")
		return nil
	}
	for _, p := range w.ports {
		for _, ct := range cts {
			for _, cp := range asList(asMap(ct)["ports"]) {
				if n, _ := strconv.Atoi(str(asMap(cp)["containerPort"])); n == p {
					return asMap(ct)
				}
			}
		}
	}
	for _, ct := range cts {
		if str(asMap(ct)["name"]) == w.name {
			return asMap(ct)
		}
	}
	return asMap(cts[0])
}

// compose writes the compose service of a workload (and its init
// containers' one-shot services).
func (c *conv) compose(w *workload, services, top map[string]any) {
	subj := w.id()
	ct := w.main
	s := c.container(subj, w.ns, ct)
	s["environment"] = c.env(subj, w.ns, ct)
	if p := w.replicas; p != nil && !w.db {
		setDeploy(s, "replicas", str(p))
	}
	if g := str(w.pod["terminationGracePeriodSeconds"]); g != "" && !w.db {
		s["stop_grace_period"] = g + "s"
	}
	if psc := asMap(w.pod["securityContext"]); s["user"] == nil && str(psc["runAsUser"]) != "" && !w.db {
		s["user"] = str(psc["runAsUser"])
		if g := str(psc["runAsGroup"]); g != "" {
			s["user"] = str(psc["runAsUser"]) + ":" + g
		}
	}
	c.podWarnings(subj, w.pod)
	c.volumes(subj, w, ct, s, top)
	if w.db {
		var extra []string
		for _, x := range asList(w.pod["containers"]) {
			if asMap(x)["name"] != ct["name"] {
				extra = append(extra, str(asMap(x)["name"]))
			}
		}
		for _, x := range asList(w.pod["initContainers"]) {
			extra = append(extra, str(asMap(x)["name"]))
		}
		if len(extra) > 0 {
			c.warn(subj, "containers %s dropped: flotila runs the database itself", strings.Join(extra, ", "))
		}
		services[w.compose] = s
		return
	}
	var expose []any
	for _, p := range w.ports {
		expose = append(expose, strconv.Itoa(p))
	}
	for _, p := range asList(ct["ports"]) {
		pm := asMap(p)
		n, _ := strconv.Atoi(str(pm["containerPort"]))
		if proto := str(pm["protocol"]); proto != "" && proto != "TCP" {
			c.warn(subj, "port %d/%s dropped: flotila routes TCP (a udp_port at the edge for UDP)", n, proto)
			continue
		}
		if n > 0 && !slices.Contains(w.ports, n) {
			expose = append(expose, strconv.Itoa(n))
		}
	}
	if len(expose) > 0 {
		s["expose"] = expose
	}
	e := c.extra(w)
	if len(e.domains) > 0 {
		var hosts []string
		for _, d := range e.domains {
			hosts = append(hosts, "Host(`"+d+"`)")
		}
		labels := map[string]any{"traefik.http.routers.k8s.rule": strings.Join(hosts, " || ")}
		if len(w.ports) > 0 {
			labels["traefik.http.services.k8s.loadbalancer.server.port"] = strconv.Itoa(w.ports[0])
		}
		s["labels"] = labels
	}
	e.health, e.liveness, e.startup = asMap(ct["readinessProbe"]), asMap(ct["livenessProbe"]), asMap(ct["startupProbe"])
	if u := runAs(w.pod, ct); u > 0 {
		e.uid = u
	}
	// Other containers: sidecars; init containers: init tasks (one-shot
	// compose services the main one waits for) or, with restartPolicy
	// Always, sidecars (Kubernetes' native sidecars).
	mainImage := str(ct["image"])
	for _, x := range asList(w.pod["containers"]) {
		if xm := asMap(x); xm != nil && !sameContainer(xm, ct) {
			c.sidecar(w, e, xm, mainImage, app.LifecycleSidecar)
		}
	}
	deps := map[string]any{}
	for _, x := range asList(w.pod["initContainers"]) {
		xm := asMap(x)
		if xm == nil {
			continue
		}
		if str(xm["restartPolicy"]) == "Always" {
			c.sidecar(w, e, xm, mainImage, app.LifecycleSidecar)
			continue
		}
		n := c.name(w.compose + "-" + str(xm["name"]))
		is := c.container(subj+" init container "+str(xm["name"]), w.ns, xm)
		is["environment"] = c.env(subj+" init container "+str(xm["name"]), w.ns, xm)
		is["restart"] = "no"
		if len(asList(xm["volumeMounts"])) > 0 {
			c.warn(subj, "init container %s: volume mounts dropped (init tasks mount no volumes)", str(xm["name"]))
		}
		services[n] = is
		deps[n] = map[string]any{"condition": "service_completed_successfully"}
	}
	if len(deps) > 0 {
		s["depends_on"] = deps
	}
	services[w.compose] = s
}

func sameContainer(a, b map[string]any) bool { return str(a["name"]) == str(b["name"]) }

func setDeploy(s map[string]any, k string, v any) {
	d := asMap(s["deploy"])
	if d == nil {
		d = map[string]any{}
		s["deploy"] = d
	}
	d[k] = v
}

// container writes what compose and Kubernetes share for a container:
// image, command, resources, user and working directory.
func (c *conv) container(subj, ns string, ct map[string]any) map[string]any {
	s := map[string]any{"image": str(ct["image"])}
	if s["image"] == "" {
		c.warn(subj, "no image")
	}
	cmd, args := strList(ct["command"]), strList(ct["args"])
	if len(cmd) > 0 {
		s["entrypoint"] = toAny(cmd)
	}
	if len(args) > 0 {
		s["command"] = toAny(args)
	}
	if hasVarRef(cmd) || hasVarRef(args) {
		c.warn(subj, "command uses $(VAR): Kubernetes fills it from the env, flotila does not (run it through sh -c with ${VAR})")
	}
	if slices.ContainsFunc(slices.Concat(cmd, args), clusterDNSRe.MatchString) {
		c.warn(subj, "command names a cluster DNS name (*.svc): flotila has none; pass the address in the env (a database link or ${{app.HOSTPORT}})")
	}
	if wd := str(ct["workingDir"]); wd != "" {
		s["working_dir"] = wd
	}
	cpu, mem, memMax := c.resources(subj, asMap(ct["resources"]))
	res := map[string]any{}
	if cpu != "" || mem != "" {
		r := map[string]any{}
		if cpu != "" {
			r["cpus"] = cpu
		}
		if mem != "" {
			r["memory"] = mem
		}
		res["reservations"] = r
	}
	if memMax != "" {
		res["limits"] = map[string]any{"memory": memMax}
	}
	if len(res) > 0 {
		setDeploy(s, "resources", res)
	}
	sc := asMap(ct["securityContext"])
	if u := str(sc["runAsUser"]); u != "" {
		if g := str(sc["runAsGroup"]); g != "" {
			u += ":" + g
		}
		s["user"] = u
	}
	ro, drop, nnp := c.hardening(subj, sc)
	if ro {
		s["read_only"] = true
	}
	if len(drop) > 0 {
		l := make([]any, len(drop))
		for i, d := range drop {
			l[i] = d
		}
		s["cap_drop"] = l
	}
	if nnp != nil {
		s["security_opt"] = []any{fmt.Sprintf("no-new-privileges:%t", *nnp)}
	}
	if ct["lifecycle"] != nil {
		c.warn(subj, "lifecycle hooks (postStart, preStop) dropped: shutdown.delay keeps an instance out of the edge before it is stopped")
	}
	return s
}

// hardening reads a container's securityContext hardening options
// (#676: read_only, cap_drop, no_new_privileges); nnp is nil when
// allowPrivilegeEscalation is not set. Host-level options only warn.
func (c *conv) hardening(subj string, sc map[string]any) (readOnly bool, capDrop []string, nnp *bool) {
	readOnly = sc["readOnlyRootFilesystem"] == true
	for _, cp := range asList(asMap(sc["capabilities"])["drop"]) {
		if n := strings.TrimPrefix(strings.ToUpper(str(cp)), "CAP_"); n != "" {
			capDrop = append(capDrop, n)
		}
	}
	switch sc["allowPrivilegeEscalation"] {
	case false:
		t := true
		nnp = &t
	case true:
		f := false
		nnp = &f
	}
	var host []string
	if sc["privileged"] == true {
		host = append(host, "privileged")
	}
	if len(asList(asMap(sc["capabilities"])["add"])) > 0 {
		host = append(host, "capabilities.add")
	}
	if len(host) > 0 {
		c.warn(subj, "securityContext %s dropped: flotila gives apps no host access", strings.Join(host, ", "))
	}
	return readOnly, capDrop, nnp
}

// runAs is the uid the main container runs as (its own securityContext,
// else the pod's), 0 when not set.
func runAs(pod, ct map[string]any) int {
	for _, sc := range []map[string]any{asMap(ct["securityContext"]), asMap(pod["securityContext"])} {
		if n, err := strconv.Atoi(str(sc["runAsUser"])); err == nil {
			return n
		}
	}
	return 0
}

func (c *conv) podWarnings(subj string, pod map[string]any) {
	var place []string
	for _, k := range []string{"nodeSelector", "affinity", "tolerations", "topologySpreadConstraints", "nodeName", "priorityClassName"} {
		if pod[k] != nil {
			place = append(place, k)
		}
	}
	if len(place) > 0 {
		c.warn(subj, "%s not converted: a service's placement chooses node pools and spreads instances", strings.Join(place, ", "))
	}
	var host []string
	for _, k := range []string{"hostNetwork", "hostPID", "hostIPC"} {
		if pod[k] == true {
			host = append(host, k)
		}
	}
	if len(host) > 0 {
		c.warn(subj, "%s dropped: flotila gives apps no host access", strings.Join(host, ", "))
	}
	if len(asList(pod["imagePullSecrets"])) > 0 {
		c.warn(subj, "imagePullSecrets: add the registry's credentials in flotila (Settings → Registries)")
	}
	c.hardening(subj+" (pod)", asMap(pod["securityContext"]))
}

// ---- env ----

// env resolves a container's env: envFrom, then env with values from
// ConfigMaps and Secrets and $(VAR) references to earlier variables.
func (c *conv) env(subj, ns string, ct map[string]any) map[string]any {
	vals := map[string]string{}
	for _, ef := range asList(ct["envFrom"]) {
		em := asMap(ef)
		prefix := str(em["prefix"])
		var src map[string]string
		var what, name string
		switch {
		case em["configMapRef"] != nil:
			what, name = "ConfigMap", str(asMap(em["configMapRef"])["name"])
			src = c.cms[ns+"/"+name]
		case em["secretRef"] != nil:
			what, name = "Secret", str(asMap(em["secretRef"])["name"])
			src = c.secrets[ns+"/"+name]
			if src != nil {
				c.secretUsed(subj, name)
			}
		}
		if src == nil {
			if what != "" {
				c.warn(subj, "envFrom %s %s is not in these manifests: dropped", what, name)
			}
			continue
		}
		for _, k := range slices.Sorted(maps.Keys(src)) {
			if app.ValidEnvName(prefix + k) {
				vals[prefix+k] = src[k]
			}
		}
	}
	for _, e := range asList(ct["env"]) {
		em := asMap(e)
		k := str(em["name"])
		if !app.ValidEnvName(k) {
			c.warn(subj, "env %q is not a valid name: dropped", k)
			continue
		}
		if vf := asMap(em["valueFrom"]); vf != nil {
			v, ok := c.valueFrom(subj, ns, k, vf)
			if ok {
				vals[k] = v
			}
			continue
		}
		vals[k] = expandRefs(str(em["value"]), vals)
	}
	out := map[string]any{}
	for k, v := range vals {
		out[k] = c.rewriteHosts(v)
	}
	return out
}

func (c *conv) valueFrom(subj, ns, k string, vf map[string]any) (string, bool) {
	var src map[string]string
	var ref map[string]any
	var what string
	switch {
	case vf["configMapKeyRef"] != nil:
		ref, what = asMap(vf["configMapKeyRef"]), "ConfigMap"
		src = c.cms[ns+"/"+str(ref["name"])]
	case vf["secretKeyRef"] != nil:
		ref, what = asMap(vf["secretKeyRef"]), "Secret"
		src = c.secrets[ns+"/"+str(ref["name"])]
	default:
		c.warn(subj, "env %s comes from the pod's fields or resources: dropped (flotila sets NOMAD_* variables, e.g. NOMAD_ALLOC_ID)", k)
		return "", false
	}
	v, ok := src[str(ref["key"])]
	if !ok {
		if ref["optional"] != true {
			c.warn(subj, "env %s: %s %s has no key %s in these manifests: dropped", k, what, str(ref["name"]), str(ref["key"]))
		}
		return "", false
	}
	if what == "Secret" {
		c.secretUsed(subj, str(ref["name"]))
	}
	return v, true
}

var clusterDNSRe = regexp.MustCompile(`[a-z0-9]\.svc(\.cluster\.local)?\b`)

var varRefRe = regexp.MustCompile(`\$\$|\$\(([A-Za-z_][A-Za-z0-9_]*)\)`)

// expandRefs fills $(VAR) from the variables defined before, as Kubernetes
// does; $$ is a $ and an unknown reference stays as it is.
func expandRefs(s string, vals map[string]string) string {
	if !strings.Contains(s, "$") {
		return s
	}
	return varRefRe.ReplaceAllStringFunc(s, func(m string) string {
		if m == "$$" {
			return "$"
		}
		if v, ok := vals[m[2:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

func hasVarRef(l []string) bool {
	return slices.ContainsFunc(l, func(s string) bool { return varRefRe.MatchString(strings.ReplaceAll(s, "$$", "")) })
}

// ---- resources ----

// resources reads requests (the reservation) and limits (memory: the
// limit, memory_max_mb), as compose strings.
func (c *conv) resources(subj string, r map[string]any) (cpu, mem, memMax string) {
	req, lim := asMap(r["requests"]), asMap(r["limits"])
	cpuQ := str(req["cpu"])
	if cpuQ == "" {
		cpuQ = str(lim["cpu"])
	}
	if cpuQ != "" {
		if f, ok := quantity(cpuQ); ok && f > 0 {
			cpu = strconv.FormatFloat(f, 'f', -1, 64)
		} else {
			c.warn(subj, "cpu %q not understood: default CPU", cpuQ)
		}
	}
	memQ := func(q string) string {
		if q == "" {
			return ""
		}
		f, ok := quantity(q)
		if !ok || f <= 0 || f > 1<<50 {
			c.warn(subj, "memory %q not understood: default memory", q)
			return ""
		}
		return strconv.FormatInt(int64(f), 10)
	}
	mem, memMax = memQ(str(req["memory"])), memQ(str(lim["memory"]))
	if mem == "" {
		mem, memMax = memMax, ""
	}
	if memMax == mem {
		memMax = ""
	}
	return cpu, mem, memMax
}

var quantityRe = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?|\.[0-9]+)(?:[eE]([0-9]+)|(Ki|Mi|Gi|Ti|Pi|Ei|m|k|M|G|T|P|E)?)$`)

// quantity reads a Kubernetes quantity ("250m", "1.5", "512Mi", "1G").
func quantity(s string) (float64, bool) {
	m := quantityRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	if m[2] != "" {
		e, _ := strconv.Atoi(m[2])
		if e > 18 {
			return 0, false
		}
		return f * math.Pow10(e), true
	}
	mult := map[string]float64{"": 1, "m": 1e-3, "k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "P": 1e15, "E": 1e18,
		"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40, "Pi": 1 << 50, "Ei": 1 << 60}[m[3]]
	return f * mult, true
}

// ---- helpers ----

// escAll writes $ as $$ in every string: the compose converter
// interpolates them, Kubernetes values are literal.
func escAll(v any) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, "$", "$$")
	case map[string]any:
		for k, e := range x {
			x[k] = escAll(e)
		}
	case []any:
		for i, e := range x {
			x[i] = escAll(e)
		}
	}
	return v
}

// lit keeps a value added after the compose conversion literal in
// flotila.yaml (${NAME} would be a placeholder there).
func lit(s string) string { return strings.ReplaceAll(s, "${", "$${") }

func litAll(l []string) []string {
	if l == nil {
		return nil
	}
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = lit(s)
	}
	return out
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func strList(v any) []string {
	l := asList(v)
	if l == nil {
		return nil
	}
	out := make([]string, 0, len(l))
	for _, e := range l {
		out = append(out, str(e))
	}
	return out
}

func toAny(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any         { l, _ := v.([]any); return l }
