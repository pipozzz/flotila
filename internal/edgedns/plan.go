package edgedns

import "sort"

// RemoveAfter is how many failed checks in a row take a node's address out
// of DNS (one failed check can be a blip; a new healthy node goes in at once).
const RemoveAfter = 2

// Node is one look at an edge node.
type Node struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PublicIP string `json:"public_ip,omitempty"`
	Healthy  bool   `json:"healthy"`
	Reason   string `json:"reason,omitempty"` // why not healthy
	Failures int    `json:"failures,omitempty"`
	InDNS    bool   `json:"in_dns"`
}

// Want decides the addresses the records should have. failures are the
// failed checks in a row so far (by node ID), current the addresses in DNS
// now. It fills in each node's Failures and InDNS. With no healthy node at
// all it keeps current (an empty answer would take every site down) and
// kept is true.
func Want(nodes []Node, failures map[string]int, current []string) (want []string, kept bool) {
	inDNS := map[string]bool{}
	for _, ip := range current {
		inDNS[ip] = true
	}
	set := map[string]bool{}
	healthy := false
	for i := range nodes {
		n := &nodes[i]
		if n.Healthy {
			n.Failures = 0
		} else {
			n.Failures = failures[n.ID] + 1
		}
		if n.PublicIP == "" {
			continue
		}
		if n.Healthy {
			healthy = true
			set[n.PublicIP] = true
		} else if inDNS[n.PublicIP] && n.Failures < RemoveAfter {
			set[n.PublicIP] = true // not yet
		}
	}
	if !healthy {
		set = map[string]bool{}
		for _, ip := range current {
			set[ip] = true
		}
		kept = true
	}
	for ip := range set {
		want = append(want, ip)
	}
	sort.Strings(want)
	for i := range nodes {
		nodes[i].InDNS = nodes[i].PublicIP != "" && set[nodes[i].PublicIP]
	}
	return want, kept
}

// Diff is what turns records into want: addresses to add and records to
// remove (those not wanted, and duplicates).
func Diff(records []Record, want []string) (add []string, remove []Record) {
	w := map[string]bool{}
	for _, ip := range want {
		w[ip] = true
	}
	have := map[string]bool{}
	for _, r := range records {
		if !w[r.Content] || have[r.Content] {
			remove = append(remove, r)
			continue
		}
		have[r.Content] = true
	}
	for _, ip := range want {
		if !have[ip] {
			add = append(add, ip)
		}
	}
	return add, remove
}

// Addresses are the addresses of records, sorted and without duplicates.
func Addresses(records []Record) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, r := range records {
		if !seen[r.Content] {
			seen[r.Content] = true
			out = append(out, r.Content)
		}
	}
	sort.Strings(out)
	return out
}
