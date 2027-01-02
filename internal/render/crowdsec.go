package render

import (
	"time"

	"github.com/hashicorp/nomad/api"
)

// CrowdSec: a Local API (decisions, one instance) and an agent on every edge
// node reading the edge's access logs from Docker (server/crowdsec.go). The
// secrets come from each job's own variable, which the control plane writes.

const (
	CrowdSecLAPIJob  = "flotila-crowdsec"
	CrowdSecAgentJob = "flotila-crowdsec-agent"
	// CrowdSecService is the LAPI's Consul service (the agents and the
	// edge's bouncer find it there).
	CrowdSecService = "flotila-crowdsec"
	// CrowdSecCollections are what the agents install from the hub.
	CrowdSecCollections = "crowdsecurity/caddy crowdsecurity/http-cve crowdsecurity/base-http-scenarios"
	// crowdsecDisabled is taken out of them again: http-admin-interface-probing
	// bans whoever gets three 403s or 404s on paths with /admin in them, and
	// every app here has admin pages (/ghost/api/admin/...), which answer that
	// while they are set up. Scanners still meet http-probing and the rest.
	crowdsecDisabled = "crowdsecurity/http-admin-interface-probing"
	// CrowdSecAllowVar is the job of the variable with the addresses never
	// blocked (item allow, a line each), apart from the LAPI's secrets: those
	// are its env, and a change of them restarts it.
	CrowdSecAllowVar = CrowdSecLAPIJob + "/lapi"
)

// CrowdSecOpts are the settings of the two jobs.
type CrowdSecOpts struct {
	Image     string // e.g. crowdsecurity/crowdsec:v1.8.2
	Community bool   // share signals and get the community blocklist (Central API)
}

func crowdsecTask(image string) *api.Task {
	t := api.NewTask("crowdsec", "docker").SetConfig("image", image)
	t.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	return t
}

func stickyDisk(mb int) *api.EphemeralDisk {
	return &api.EphemeralDisk{Sticky: ptr(true), Migrate: ptr(true), SizeMB: ptr(mb)}
}

// CrowdSecLAPIJob renders the Local API: its database on the sticky
// ephemeral disk, the bouncer key and the machine password from its
// variable (BOUNCER_KEY_edge, AGENT_PASSWORD, optional ENROLL_KEY). The
// addresses never blocked come as the file local/allow, which the task keeps
// its allowlist to (crowdsecLAPIStart).
func CrowdSecLAPI(o CrowdSecOpts) *api.Job {
	job := api.NewServiceJob(CrowdSecLAPIJob, CrowdSecLAPIJob, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "crowdsec"}
	tg := api.NewTaskGroup("lapi", 1)
	tg.EphemeralDisk = stickyDisk(500)
	tg.Networks = []*api.NetworkResource{{DynamicPorts: []api.Port{{Label: "lapi", To: 8080}}}}
	tg.Services = []*api.Service{{
		Name: CrowdSecService, PortLabel: "lapi", Provider: "consul",
		Checks: []api.ServiceCheck{{Type: "http", Path: "/health", Interval: 10 * time.Second, Timeout: 3 * time.Second}},
	}}
	tg.Update = &api.UpdateStrategy{MinHealthyTime: ptr(5 * time.Second), HealthyDeadline: ptr(4 * time.Minute), ProgressDeadline: ptr(5 * time.Minute)}
	t := crowdsecTask(o.Image)
	t.SetConfig("ports", []string{"lapi"})
	t.SetConfig("volumes", []string{"../alloc/data/crowdsec:/var/lib/crowdsec/data"})
	t.Env = map[string]string{"DISABLE_AGENT": "true", "AGENT_USERNAME": "flotila", "ENROLL_INSTANCE_NAME": "flotila", "ENROLL_TAGS": "flotila"}
	if !o.Community {
		t.Env["DISABLE_ONLINE_API"] = "true"
	}
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", []string{crowdsecLAPIStart})
	t.Templates = []*api.Template{
		{EmbeddedTmpl: ptr(ownVar(CrowdSecLAPIJob)), DestPath: ptr("secrets/lapi.env"), Envvars: ptr(true)},
		{EmbeddedTmpl: ptr(`{{ if nomadVarExists "nomad/jobs/` + CrowdSecAllowVar + `" }}{{ with nomadVar "nomad/jobs/` + CrowdSecAllowVar + `" }}{{ .allow }}{{ end }}{{ end }}
`), DestPath: ptr("local/allow"), ChangeMode: ptr("noop")},
	}
	tg.Tasks = []*api.Task{t}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}

// crowdsecLAPIStart runs the image's entrypoint and beside it a loop that
// makes CrowdSec's allowlist "flotila" match local/allow: at the start (the
// database may be new: the job moved without its disk) and after a change,
// again until it worked. Adding an address also lifts the bans on it.
const crowdsecLAPIStart = `sync_allow() {
  list=$(cscli allowlists inspect flotila -o raw 2>/dev/null) || {
    cscli allowlists create flotila -d "never blocked (flotila)" || return 1
    list=
  }
  have=$(echo "$list" | tail -n +2 | cut -d, -f3)
  add= del=
  for v in $1; do echo "$have" | grep -qxF "$v" || add="$add $v"; done
  for v in $have; do echo "$1" | grep -qxF "$v" || del="$del $v"; done
  [ -z "$add" ] || cscli allowlists add flotila $add || return 1
  [ -z "$del" ] || cscli allowlists remove flotila $del || return 1
}
(
  done=unset
  while sleep 3; do
    want=$(cat /local/allow) || continue
    [ "$want" = "$done" ] && continue
    cscli lapi status >/dev/null 2>&1 || continue
    sync_allow "$want" && done=$want && echo "flotila: the list of addresses never blocked is applied"
  done
) &
exec /bin/bash /docker_start.sh
`

// CrowdSecAgent renders the agents: one per edge node, reading the access
// log lines of the edge's Caddy containers (names caddy-<alloc>) through
// the Docker socket (Docker reports names with a leading slash) and
// sending alerts to the LAPI. The socket comes from the host volume
// flotila-docker (group agent-docker-volume) or, on nodes without it, a
// bind mount (group agent).
func CrowdSecAgent(o CrowdSecOpts) *api.Job {
	job := api.NewSystemJob(CrowdSecAgentJob, CrowdSecAgentJob, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "crowdsec"}
	job.Constraints = []*api.Constraint{{LTarget: "${meta.flotila_edge}", RTarget: "true", Operand: "="}}
	job.TaskGroups = []*api.TaskGroup{crowdsecAgentGroup(o, true), crowdsecAgentGroup(o, false)}
	return job
}

func crowdsecAgentGroup(o CrowdSecOpts, viaVolume bool) *api.TaskGroup {
	name, sock := "agent", "/var/run/docker.sock"
	if viaVolume {
		name, sock = "agent-docker-volume", DockerSocketDir+"/docker.sock"
	}
	tg := api.NewTaskGroup(name, 1)
	tg.Constraints = []*api.Constraint{dockerSocketConstraint(viaVolume)}
	tg.EphemeralDisk = stickyDisk(300)
	t := crowdsecTask(o.Image)
	t.Resources.MemoryMB = ptr(192)
	consulReader(t)
	binds := []string{
		"../alloc/data/crowdsec:/var/lib/crowdsec/data",
		"local/acquis.yaml:/etc/crowdsec/acquis.d/flotila.yaml:ro",
		"local/registry.yaml:/etc/crowdsec/parsers/s02-enrich/flotila-registry.yaml:ro",
	}
	if viaVolume {
		hostMount(tg, t, "docker", DockerVolume, DockerSocketDir, true)
	} else {
		binds = append([]string{"/var/run/docker.sock:/var/run/docker.sock:ro"}, binds...)
	}
	t.SetConfig("volumes", binds)
	t.Env = map[string]string{"DISABLE_LOCAL_API": "true", "AGENT_USERNAME": "flotila", "COLLECTIONS": CrowdSecCollections, "DISABLE_SCENARIOS": crowdsecDisabled}
	// Never start the agent without the Local API's address: it would
	// dial 0.0.0.0:8080 and exit 1. While the LAPI is gone from Consul
	// (it moves), the template renders no URL and restarts the task; the
	// wrapper then waits until the URL is back (the template restarts it
	// again with the new env) instead of failing.
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", []string{crowdsecAgentStart})
	t.Templates = []*api.Template{
		{EmbeddedTmpl: ptr(ownVar(CrowdSecAgentJob) + `{{ range service "` + CrowdSecService + `" }}LOCAL_API_URL=http://{{ .Address }}:{{ .Port }}
{{ end }}`), DestPath: ptr("secrets/agent.env"), Envvars: ptr(true), ChangeMode: ptr("restart")},
		{EmbeddedTmpl: ptr(`source: docker
docker_host: unix://` + sock + `
container_name_regexp:
  - ^/?caddy-[0-9a-f-]{36}$
labels:
  type: caddy
`), DestPath: ptr("local/acquis.yaml")},
		{EmbeddedTmpl: ptr(crowdsecRegistry), DestPath: ptr("local/registry.yaml"), ChangeMode: ptr("restart")},
	}
	tg.Tasks = []*api.Task{t, crowdsecWaitTask()}
	return tg
}

// crowdsecRegistry leaves the build registry's domain out of the scenarios.
// Docker asks without a password first (401) and a push asks for every
// layer it might skip (404), which reads as password guessing and probing:
// the cluster's own nodes got banned and could not pull. Its logins are
// random (newRegistryPassword), so there is nothing to guess.
//
// Nor do the requests of flotila's own UI count: one page asks for dozens of
// different API paths (the template gallery for a hundred logos), which reads
// as an aggressive crawl, and banned the admin who opened it from every
// domain of the cluster. A refused POST (401) still counts, so guessing
// passwords does too, and so does everything outside /api/ and /assets/. A
// refused GET does not: images carry no token, so for someone signed in with
// the install token every logo answers 401. One instance's tags are enough:
// a line per replica would restart the agents on every upgrade.
const crowdsecRegistry = `name: flotila/registry-whitelist
description: "Docker clients of flotila's build registry, and flotila's own UI"
filter: "evt.Meta.service == 'http'"
whitelist:
  reason: "flotila build registry or UI"
  expression:
    - "false"
{{- range service "flotila-registry|any" }}{{ range .Tags }}{{ if . | contains "flotila.domain=" }}
    - "evt.Meta.target_fqdn == '{{ . | replaceAll "flotila.domain=" "" }}'"
{{- end }}{{ end }}{{ end }}
{{- with service "flotila|any" }}{{ range (index . 0).Tags }}{{ if . | contains "flotila.domain=" }}
    - "evt.Meta.target_fqdn == '{{ . | replaceAll "flotila.domain=" "" }}' && !(evt.Meta.http_status == '401' && evt.Meta.http_verb == 'POST') && (evt.Meta.http_path startsWith '/api/' || evt.Meta.http_path startsWith '/assets/')"
{{- end }}{{ end }}{{ end }}
`

// CrowdSecWaitTask is the agent's prestart task waiting for the Local API.
const CrowdSecWaitTask = "wait-lapi"

// crowdsecAgentStart is the agent's command: the image's entrypoint
// (/docker_start.sh) once secrets/agent.env has LOCAL_API_URL.
const crowdsecAgentStart = `n=0
until grep -q '^LOCAL_API_URL=http' /secrets/agent.env 2>/dev/null; do
  [ $((n % 15)) -eq 0 ] && echo "flotila: waiting for the CrowdSec Local API in Consul"
  n=$((n+1))
  sleep 2
done
LOCAL_API_URL=$(sed -n 's/^LOCAL_API_URL=//p' /secrets/agent.env | head -1)
export LOCAL_API_URL
exec /bin/bash /docker_start.sh
`

// crowdsecWaitTask holds the agent until the Local API is healthy in
// Consul (#650), so a fresh install or a new edge node starts the agent
// once, with the address, instead of failing its first start. It watches
// a template over the service like depends-on does and gives up after
// 10 minutes (Nomad restarts the group then).
func crowdsecWaitTask() *api.Task {
	t := api.NewTask(CrowdSecWaitTask, "docker").
		SetConfig("image", dependsImage).
		SetLifecycle(&api.TaskLifecycle{Hook: api.TaskLifecycleHookPrestart, Sidecar: false})
	t.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(`{{ range service "` + CrowdSecService + `" }}{{ .Address }}:{{ .Port }}
{{ end }}`),
		DestPath:   ptr("local/lapi"),
		ChangeMode: ptr("noop"),
	}}
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", []string{`end=$(($(date +%s)+600)); n=0
until [ -s /local/lapi ]; do
  if [ "$(date +%s)" -ge "$end" ]; then
    echo "flotila: gave up waiting for the CrowdSec Local API after 600s" >&2
    exit 1
  fi
  [ $((n % 6)) -eq 0 ] && echo "flotila: waiting for the CrowdSec Local API in Consul"
  n=$((n+1))
  sleep 5
done
echo "flotila: the CrowdSec Local API is up at $(head -1 /local/lapi)"
`})
	t.Resources = &api.Resources{CPU: ptr(20), MemoryMB: ptr(32)}
	consulReader(t)
	return t
}
