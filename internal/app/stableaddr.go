package app

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// Stable addresses: a database with replicas (FailoverKinds) keeps one
// address whichever member is the primary, so its apps do not restart when
// that changes. The host is a Consul DNS name, which answers with the node
// of the member whose check passes; DNS gives no port, so every member
// listens on the same fixed one (Database.MemberPort), each on its own
// node. The containers ask the node's own resolver (bootstrap.sh).

// DNSNodeMeta marks nodes whose containers can resolve Consul names
// (bootstrap.sh sets it once the resolver answers).
const DNSNodeMeta = "flotila_dns"

// Stable reports whether the database has a stable address.
func (d *Database) Stable() bool {
	return d.HA() && d.MemberPort > 0 && slices.Contains(FailoverKinds, d.Kind)
}

// PoolPort is the fixed port of a stable database's pooler.
func (d *Database) PoolPort() int { return d.MemberPort + 1 }

// StableName is the Consul service of a database's stable address: the
// service itself, or a shortened name when it does not fit a DNS label
// (63 characters; the job then registers that name too).
func StableName(service string) string {
	const label = 63
	if len(service) <= label {
		return service
	}
	sum := sha256.Sum256([]byte(service))
	h := "-" + hex.EncodeToString(sum[:5])
	return strings.TrimRight(service[:label-len(h)], "-") + h
}

// StableHost is the host name of a Consul service's stable address.
func StableHost(service string) string { return StableName(service) + ".service.consul" }
