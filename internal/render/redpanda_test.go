package render

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestRedpanda(t *testing.T) {
	d := drillDB("redpanda", "")
	d.Backup = nil
	d.MemoryMB = 1000
	job := DBJob(d)
	g := job.TaskGroups[0]
	rp := g.Tasks[0]
	if rp.Name != "redpanda" || rp.Config["image"] != "redpandadata/redpanda:v26.2.8" || *rp.VolumeMounts[0].Destination != "/var/lib/redpanda/data" {
		t.Fatalf("redpanda task %v", rp.Config)
	}
	// Two published ports: the cluster listener (Consul) and the proxy
	// listener (the tunnel); the Admin API and the local listener none.
	if p := g.Networks[0].DynamicPorts; len(p) != 2 || p[0].Label != "db" || p[0].To != 9092 || p[1].Label != "proxy" || p[1].To != app.RedpandaProxyPort {
		t.Fatalf("ports %+v", p)
	}
	if ports := rp.Config["ports"].([]string); len(ports) != 2 || ports[1] != "proxy" {
		t.Fatalf("docker ports %v", ports)
	}
	if len(g.Services) != 1 || g.Services[0].PortLabel != "db" {
		t.Fatalf("services %+v", g.Services)
	}
	args := rp.Config["args"].([]string)[0]
	for _, want := range []string{
		"--kafka-addr internal://0.0.0.0:9092,proxy://0.0.0.0:9093,local://127.0.0.1:9094",
		// The cluster listener advertises the address Consul publishes.
		"--advertise-kafka-addr internal://${NOMAD_HOST_IP_db}:${NOMAD_HOST_PORT_db},proxy://127.0.0.1:9092,local://127.0.0.1:9094",
		"--memory 800M", "--smp 1", "--overprovisioned",
		"cp /local/bootstrap.yaml /etc/redpanda/.bootstrap.yaml",
		// developer_mode makes rpk apply dev-container mode, which
		// bundles --unsafe-bypass-fsync unless the flag is given.
		"--unsafe-bypass-fsync=false",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("start lacks %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "dev-container") {
		t.Errorf("dev-container mode:\n%s", args)
	}

	// The password: only in the env template from the database's variable,
	// never in the job spec.
	js, _ := json.Marshal(job)
	if strings.Contains(string(js), "PASSWORD.Value") != true || strings.Count(string(js), "RP_BOOTSTRAP_USER") != 1 {
		t.Fatalf("bootstrap user template missing")
	}
	env := rp.Templates[0]
	if *env.DestPath != "secrets/db.env" || !*env.Envvars ||
		*env.EmbeddedTmpl != `{{ with nomadVar "nomad/jobs/shop--production--main" }}RP_BOOTSTRAP_USER={{ printf "app:%s" .PASSWORD.Value | toJSON }}
{{ end }}` {
		t.Fatalf("env template %s", *env.EmbeddedTmpl)
	}
	for k := range rp.Env {
		if strings.Contains(k, "PASS") {
			t.Fatalf("password-like env in the spec: %v", rp.Env)
		}
	}

	// The node and cluster configuration: Admin API and RPC on loopback,
	// no HTTP Proxy or Schema Registry, SASL and Admin API auth on.
	cfg, boot := *rp.Templates[1].EmbeddedTmpl, *rp.Templates[2].EmbeddedTmpl
	if *rp.Templates[1].DestPath != "local/redpanda.yaml" || *rp.Templates[2].DestPath != "local/bootstrap.yaml" {
		t.Fatalf("config paths")
	}
	if !strings.Contains(cfg, "admin:\n    address: 127.0.0.1\n    port: 9644") || !strings.Contains(cfg, "rpc_server:\n    address: 127.0.0.1") ||
		strings.Contains(cfg, "pandaproxy") || strings.Contains(cfg, "schema_registry") || strings.Contains(cfg, "0.0.0.0") {
		t.Fatalf("node config:\n%s", cfg)
	}
	for _, want := range []string{"enable_sasl: true", "admin_api_require_auth: true", `superusers: ["app"]`, `write_caching_default: "false"`} {
		if !strings.Contains(boot, want) {
			t.Errorf("bootstrap lacks %q:\n%s", want, boot)
		}
	}
	if strings.Contains(cfg+boot, "{{") {
		t.Fatalf("template actions in the configuration")
	}

	// Links: the brokers as host:port, credentials and mechanism next to it.
	a := &app.App{ID: "shop--prod--web", Databases: []app.DBLink{{DB: "shop--prod--events", Name: "events", Kind: "redpanda", Env: "KAFKA_BROKERS",
		EnvParts: map[string]string{"hostport": "BROKER"}}}}
	tmpl := *linkTemplate(a, "p").EmbeddedTmpl
	for _, want := range []string{
		`{{ range service "shop--prod--events" }}KAFKA_BROKERS={{ printf "%s:%d" .Address .Port | toJSON }}`,
		`KAFKA_USERNAME={{ "app" | toJSON }}`,
		`KAFKA_PASSWORD={{ (index $v "shop--prod--events").Value | toJSON }}`,
		`KAFKA_SASL_MECHANISM={{ "SCRAM-SHA-256" | toJSON }}`,
		`BROKER={{ printf "%s:%d" .Address .Port | toJSON }}`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("link template lacks %s\n%s", want, tmpl)
		}
	}
}
