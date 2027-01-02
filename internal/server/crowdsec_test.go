package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

func TestEdgeImageOK(t *testing.T) {
	for img, want := range map[string]bool{
		"ghcr.io/pipozzz/flotila-caddy:2.11-2":            false,
		"ghcr.io/pipozzz/flotila-caddy:2.11-3":            true,
		"ghcr.io/pipozzz/flotila-caddy:2.12-1":            true,
		"ghcr.io/pipozzz/flotila-caddy:2.10-9":            false,
		"127.0.0.1:5000/pipozzz/flotila-caddy:0.0.0-test": true,
		"flotila-caddy:dev":                               true,
		"":                                                true,
	} {
		if got := edgeImageOK(img); got != want {
			t.Errorf("%q: %v, want %v", img, got, want)
		}
	}
}

func TestCrowdSecAllow(t *testing.T) {
	got, err := normalizeCrowdSecAllow([]string{"2001:DB8::1", "203.0.113.9/24", "198.51.100.7/32", "198.51.100.7 "})
	if err != nil || strings.Join(got, " ") != "198.51.100.7 2001:db8::1 203.0.113.0/24" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"::/0", "0.0.0.0/0", "example.com", "1.2.3.4;id"} {
		if _, err := normalizeCrowdSecAllow([]string{bad}); err == nil || !strings.HasPrefix(err.Error(), "allow: ") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	for v, want := range map[string]string{"203.0.113.77": "203.0.113.0/24", "198.51.100.0/24": "198.51.100.7", "198.51.100.8": "", "2001:db8::/32": "2001:db8::1"} {
		if a := allowOverlap(got, v); a != want {
			t.Errorf("%s: %q, want %q", v, a, want)
		}
	}
}

func TestCrowdSecJobs(t *testing.T) {
	o := render.CrowdSecOpts{Image: "crowdsecurity/crowdsec:v1.8.2"}
	l := render.CrowdSecLAPI(o)
	env := l.TaskGroups[0].Tasks[0].Env
	if *l.Namespace != render.SystemNamespace || env["DISABLE_ONLINE_API"] != "true" || env["DISABLE_AGENT"] != "true" ||
		l.TaskGroups[0].Services[0].Name != render.CrowdSecService || !*l.TaskGroups[0].EphemeralDisk.Sticky {
		t.Fatalf("lapi: %+v %+v", l, env)
	}
	if _, ok := render.CrowdSecLAPI(render.CrowdSecOpts{Image: "x", Community: true}).TaskGroups[0].Tasks[0].Env["DISABLE_ONLINE_API"]; ok {
		t.Fatal("community on, online API disabled")
	}
	a := render.CrowdSecAgent(o)
	tk := a.TaskGroups[0].Tasks[0]
	if *a.Type != "system" || a.Constraints[0].LTarget != "${meta.flotila_edge}" || tk.Consul == nil ||
		!strings.Contains(*tk.Templates[0].EmbeddedTmpl, `service "flotila-crowdsec"`) ||
		!strings.Contains(*tk.Templates[1].EmbeddedTmpl, "^/?caddy-") || tk.Env["DISABLE_LOCAL_API"] != "true" {
		t.Fatalf("agent: %+v", tk)
	}
	// Both groups wait for the Local API (#650): a prestart task over the
	// LAPI's Consul service, and the agent never starts without the URL.
	for _, g := range a.TaskGroups {
		if len(g.Tasks) != 2 {
			t.Fatalf("%s: tasks %d", *g.Name, len(g.Tasks))
		}
		w, ag := g.Tasks[1], g.Tasks[0]
		if w.Name != render.CrowdSecWaitTask || w.Lifecycle == nil || w.Lifecycle.Hook != "prestart" || w.Lifecycle.Sidecar ||
			w.Consul == nil || !strings.Contains(*w.Templates[0].EmbeddedTmpl, `service "flotila-crowdsec"`) ||
			!strings.Contains(w.Config["args"].([]string)[0], "/local/lapi") {
			t.Fatalf("%s: wait task %+v", *g.Name, w)
		}
		if args := ag.Config["args"].([]string)[0]; !strings.Contains(args, "grep -q '^LOCAL_API_URL=http' /secrets/agent.env") ||
			!strings.Contains(args, "exec /bin/bash /docker_start.sh") || *ag.Templates[0].DestPath != "secrets/agent.env" {
			t.Fatalf("%s: agent command %q", *g.Name, args)
		}
	}
	// Two groups: the socket through the host volume flotila-docker where
	// bootstrap.sh made it, a bind mount on the other nodes.
	vg, bg := a.TaskGroups[0], a.TaskGroups[1]
	vt, bt := vg.Tasks[0], bg.Tasks[0]
	if *vg.Name != "agent-docker-volume" || vg.Constraints[0].Operand != "=" || vg.Volumes["docker"].Source != render.DockerVolume ||
		!strings.Contains(*vt.Templates[1].EmbeddedTmpl, "docker_host: unix:///run/flotila-docker/docker.sock") ||
		strings.Contains(strings.Join(vt.Config["volumes"].([]string), " "), "docker.sock") {
		t.Fatalf("volume group: %+v %+v", vg, vt.Config)
	}
	if *bg.Name != "agent" || bg.Constraints[0].Operand != "is_not_set" || len(bg.Volumes) != 0 ||
		bt.Config["volumes"].([]string)[0] != "/var/run/docker.sock:/var/run/docker.sock:ro" ||
		!strings.Contains(*bt.Templates[1].EmbeddedTmpl, "docker_host: unix:///var/run/docker.sock") {
		t.Fatalf("bind group: %+v %+v", bg, bt.Config)
	}
}

// The jobs the setting registers carry their spec hash, so the re-render
// after an upgrade leaves them alone unless this release renders them
// otherwise (#639: agents from before #589 had only the bind group).
func TestCrowdSecJobsStamped(t *testing.T) {
	js := crowdsecJobs(&store.CrowdSec{Enabled: true})
	if len(js) != 2 || *js[0].ID != render.CrowdSecLAPIJob || *js[1].ID != render.CrowdSecAgentJob {
		t.Fatalf("jobs: %v", js)
	}
	for _, j := range js {
		if h := j.Meta[render.SpecMeta]; h == "" || h != render.SpecHash(j) || j.Meta["flotila"] != "crowdsec" {
			t.Fatalf("%s: meta %v", *j.ID, j.Meta)
		}
	}
	old := render.CrowdSecAgent(render.CrowdSecOpts{Image: CrowdSecImage, Community: true})
	old.TaskGroups = old.TaskGroups[1:] // only the bind group, no hash
	if render.SpecHash(old) == js[1].Meta[render.SpecMeta] {
		t.Fatal("an older agent job looks current")
	}
}
