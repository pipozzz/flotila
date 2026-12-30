package app

import (
	"fmt"
	"slices"
)

// Stable addresses: a database (StableKinds) keeps one address when it is
// restarted, moved, or another member becomes the primary, so its apps do
// not restart with it. The host is a Consul DNS name, which answers with
// the node of the member whose check passes; DNS gives no port, so every
// member listens on the same fixed one (Database.MemberPort), each on its
// own node. The containers ask the node's own resolver (bootstrap.sh).

// StableKinds are the kinds that get a stable address. (MongoDB's drivers
// follow its members themselves; the others have more than one port.)
var StableKinds = []string{"postgres", "mysql", "mariadb", "redis", "valkey"}

// DNSNodeMeta marks nodes whose containers can resolve Consul names
// (bootstrap.sh sets it once the resolver answers).
const DNSNodeMeta = "flotila_dns"

// Stable reports whether the database has a stable address.
func (d *Database) Stable() bool {
	return d.MemberPort > 0 && slices.Contains(StableKinds, d.Kind)
}

// PoolPort is the fixed port of a stable database's pooler.
func (d *Database) PoolPort() int { return d.MemberPort + 1 }

// StableHost is the host name of a Consul service's stable address.
func StableHost(service string) string { return service + ".service.consul" }

// ServiceNamesFit refuses a database whose Consul services would have names
// longer than a DNS label: Nomad does not register its job.
func (d *Database) ServiceNamesFit() error {
	longest := d.ID
	if d.HA() {
		longest = ReplicaService(d.ID)
	}
	if d.Pooler != nil {
		longest = PoolService(d.ID)
	}
	if n := len(longest) - 63; n > 0 {
		return fmt.Errorf("name: project, environment and name are %d characters too long together (%s, at most 63)", n, longest)
	}
	return nil
}
