package server

import (
	"regexp"
	"strings"
)

var revertedRe = regexp.MustCompile(`rolling back to job version (\d+)`)

// deployEnd is Nomad's word on how a deployment failed, in flotila's own.
func deployEnd(desc string) string {
	out := ""
	switch l := strings.ToLower(desc); {
	case strings.Contains(l, "progress deadline"):
		out = "the new instances did not become healthy in time"
	case strings.Contains(l, "unhealthy allocations"):
		out = "the new instances are not healthy"
	default:
		return desc
	}
	if m := revertedRe.FindStringSubmatch(desc); m != nil {
		out += "; version " + m[1] + " runs again"
	}
	return out
}
