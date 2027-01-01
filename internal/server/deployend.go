package server

import (
	"regexp"
	"strings"

	"github.com/hashicorp/nomad/api"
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
	case strings.HasPrefix(l, "deployment marked as failed") && revertedRe.MatchString(desc): // a canary aborted by hand or by an alert
		out = "the new version was aborted"
	default:
		return desc
	}
	if m := revertedRe.FindStringSubmatch(desc); m != nil {
		out += "; version " + m[1] + " runs again"
	}
	return out
}

// latestDeployment of a job's (nil: none).
func latestDeployment(deps []*api.Deployment) *api.Deployment {
	var out *api.Deployment
	for _, d := range deps {
		if out == nil || d.CreateIndex > out.CreateIndex {
			out = d
		}
	}
	return out
}

// revertedFrom is the failed deployment whose auto-revert made the job's
// version, nil for a version somebody deployed: Nomad registers the last
// stable version again as the next one.
func revertedFrom(deps []*api.Deployment, version uint64) *api.Deployment {
	for _, d := range deps {
		if d.JobVersion+1 == version && d.Status == api.DeploymentStatusFailed && revertedRe.MatchString(d.StatusDescription) {
			return d
		}
	}
	return nil
}

// unproven: the version an app's record describes waits for a promotion, or
// failed (an auto-revert runs the one before it).
func (s *Server) unproven(id string) bool {
	deps, _, err := s.nomad.Jobs().Deployments(id, false, nil)
	dep := latestDeployment(deps)
	if err != nil || dep == nil {
		return false
	}
	if dep.Status == api.DeploymentStatusFailed || revertedFrom(deps, dep.JobVersion) != nil {
		return true
	}
	if dep.Status != api.DeploymentStatusRunning {
		return false
	}
	for _, g := range dep.TaskGroups {
		if g.DesiredCanaries > 0 && !g.Promoted {
			return true
		}
	}
	return false
}
