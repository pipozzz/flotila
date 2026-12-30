package render

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// stableNet are the network settings of a container that connects to a
// stable database address: it gives up a connection to a node that died
// after about 25 s (Linux: 15 minutes), also one that only waits for an
// answer when the client asks for keepalives (most drivers do). The
// failover takes longer than that, so by the time a new primary is there,
// the client has noticed.
var stableNet = map[string]string{
	"net.ipv4.tcp_retries2":         "6",
	"net.ipv4.tcp_keepalive_time":   "15",
	"net.ipv4.tcp_keepalive_intvl":  "5",
	"net.ipv4.tcp_keepalive_probes": "3",
}

// stableClient lets task resolve stable addresses: its DNS server is the
// node's resolver on the Docker bridge (bootstrap.sh), which asks Consul
// for .consul and the node's DNS servers for the rest.
func stableClient(task *api.Task) {
	task.SetConfig("dns_servers", []string{"${attr.driver.docker.bridge_ip}"})
	task.SetConfig("sysctl", []map[string]string{maps.Clone(stableNet)})
	c := api.NewConstraint("${meta."+app.DNSNodeMeta+"}", "=", "true")
	if !slices.ContainsFunc(task.Constraints, func(o *api.Constraint) bool { return *o == *c }) {
		task.Constrain(c)
	}
}

// stableLinks makes task a stableClient when one of links has a stable
// address.
func stableLinks(task *api.Task, links []app.DBLink) {
	if slices.ContainsFunc(links, func(l app.DBLink) bool { return l.Port > 0 }) {
		stableClient(task)
	}
}

// linkInstances sets $a to what a link connects to: the stable address,
// or the service's instances in Consul (addrInstances).
func linkInstances(l app.DBLink) string {
	svc := linkService(l)
	if l.Port == 0 {
		return addrInstances(svc)
	}
	port := l.Port
	if l.Pooled {
		port++ // app.Database.PoolPort
	}
	return fmt.Sprintf(`{{ $a := sprig_list (sprig_dict "Address" %q "Port" %d) }}`, app.StableHost(svc), port)
}

// linkRange ranges over them.
func linkRange(l app.DBLink) string { return linkInstances(l) + "{{ range $a }}" }

// stableServices registers the services of a task group under the names of
// their stable addresses too, where those differ (app.StableName).
func stableServices(tg *api.TaskGroup) {
	for _, s := range slices.Clone(tg.Services) {
		if n := app.StableName(s.Name); n != s.Name {
			c := *s
			c.Name = n
			tg.Services = append(tg.Services, &c)
		}
	}
}

// fixedPort makes the group's port label a fixed one.
func fixedPort(tg *api.TaskGroup, label string, port, to int) {
	n := tg.Networks[0]
	n.DynamicPorts = nil
	n.ReservedPorts = []api.Port{{Label: label, Value: port, To: to}}
}
