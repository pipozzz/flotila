package render

import (
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// redpandaConfig is the broker's node configuration (no secrets): the
// internal RPC and the Admin API on the loopback address only, so neither
// is reachable from outside the task, and no HTTP Proxy or Schema Registry
// (the image's default file starts both without authentication).
// developer_mode skips the start-up hardware checks (memory per core, XFS)
// that a shared node with a small reservation fails. rpk redpanda start
// turns developer_mode into --mode dev-container, which bundles
// --unsafe-bypass-fsync: redpandaTask passes --unsafe-bypass-fsync=false
// (rpk keeps a flag given on the command line), and the cluster properties
// the mode writes into redpanda.yaml are ignored because .bootstrap.yaml
// exists (redpandaBootstrap turns write caching off explicitly too).
const redpandaConfig = `redpanda:
  data_directory: %[1]q
  seed_servers: []
  rpc_server:
    address: 127.0.0.1
    port: 33145
  advertised_rpc_api:
    address: 127.0.0.1
    port: 33145
  admin:
    address: 127.0.0.1
    port: %[2]d
  developer_mode: true
rpk:
  tune_network: false
  tune_disk_scheduler: false
  tune_disk_nomerges: false
  tune_disk_irq: false
  tune_fstrim: false
  tune_cpu: false
  tune_aio_events: false
  tune_clocksource: false
  tune_swappiness: false
  enable_memory_locking: false
  tune_coredump: false
  coredump_dir: /var/lib/redpanda/coredump
`

// redpandaBootstrap is the cluster configuration Redpanda applies when it
// first starts (an empty data directory): SASL on every Kafka listener
// (which turns authorization on), the Admin API behind the same
// credentials, the user app (RP_BOOTSTRAP_USER) a superuser. Topics are
// created on first use like Kafka's default; producers are refused below
// 1 GiB of free disk (Redpanda's default is 5 GiB, too much for small
// nodes).
const redpandaBootstrap = `enable_sasl: true
admin_api_require_auth: true
http_authentication: ["BASIC"]
superusers: [%q]
auto_create_topics_enabled: true
storage_min_free_bytes: 1073741824
write_caching_default: "false"
`

// RedpandaListeners are the Kafka listeners (rpk's --kafka-addr) and what
// each advertises (--advertise-kafka-addr). The cluster listener
// advertises the address Nomad allocated (the one Consul publishes, which
// links use); the proxy listener the local end of flotila proxy; the local
// listener itself (rpk through exec).
func RedpandaListeners() (listen, advertise string) {
	listen = fmt.Sprintf("internal://0.0.0.0:%d,proxy://0.0.0.0:%d,local://127.0.0.1:%d", app.Kinds["redpanda"].Port, app.RedpandaProxyPort, app.RedpandaLocalPort)
	advertise = fmt.Sprintf("internal://${NOMAD_HOST_IP_db}:${NOMAD_HOST_PORT_db},proxy://127.0.0.1:%d,local://127.0.0.1:%d", app.RedpandaProxyLocal, app.RedpandaLocalPort)
	return listen, advertise
}

// redpandaTask starts the broker with flotila's configuration. The
// superuser's password reaches it only through the env template (from the
// database's variable), never the job spec or a command line.
func redpandaTask(task *api.Task, d *app.Database, varID string) {
	k := app.Kinds["redpanda"]
	listen, advertise := RedpandaListeners()
	// Seastar takes --memory for itself; the rest of the reservation is
	// for the process around it.
	mem := d.MemoryMB * 4 / 5
	task.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	task.SetConfig("args", []string{fmt.Sprintf(`set -e
cp /local/redpanda.yaml /etc/redpanda/redpanda.yaml
cp /local/bootstrap.yaml /etc/redpanda/.bootstrap.yaml
exec rpk redpanda start --check=false --kafka-addr %s --advertise-kafka-addr %s --smp 1 --memory %dM --reserve-memory 0M --overprovisioned --unsafe-bypass-fsync=false`, listen, advertise, mem)})
	// Redpanda flushes its logs on SIGTERM; give it the time.
	task.KillTimeout = ptr(30 * time.Second)
	task.Templates = []*api.Template{
		{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}RP_BOOTSTRAP_USER={{ printf "%s:%%s" .PASSWORD.Value | toJSON }}
{{ end }}`, varID, app.DBUser)),
			DestPath: ptr("secrets/db.env"),
			Envvars:  ptr(true),
			// The user exists once the cluster has started; a changed
			// variable needs no restart.
			ChangeMode: ptr("noop"),
		},
		{EmbeddedTmpl: ptr(fmt.Sprintf(redpandaConfig, k.DataDir, app.RedpandaAdminPort)), DestPath: ptr("local/redpanda.yaml")},
		{EmbeddedTmpl: ptr(fmt.Sprintf(redpandaBootstrap, app.DBUser)), DestPath: ptr("local/bootstrap.yaml")},
	}
}
