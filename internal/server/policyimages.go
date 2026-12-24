package server

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// The non_root container rule of guardrail policies (#677,
// app.ContainerPolicy): a service or sidecar without container.user runs
// as its image's user, read from the image's config in its registry
// through inspectImage (cached: 5 minutes per tag, a day per digest). A
// deny rule refuses only an image known to run as root; an image that
// cannot be read (registry down, no credentials, not pushed yet) is
// reported as a warning, never a refusal.

// imageUserFunc gives an image's configured user, or an error when its
// config cannot be read.
type imageUserFunc func(image string) (string, error)

// nonRootPolicies are the policies with the non_root rule that cover env.
func nonRootPolicies(ps []app.Policy, env string) []*app.Policy {
	var out []*app.Policy
	for i := range ps {
		if ps[i].NonRoot() && ps[i].AppliesTo(env) {
			out = append(out, &ps[i])
		}
	}
	return out
}

// nonRootViolations checks a's containers against the non_root rules of
// ps; user reads an image's user (each image once).
func nonRootViolations(ps []app.Policy, a *app.App, user imageUserFunc) app.Violations {
	var v app.Violations
	pols := nonRootPolicies(ps, a.Environment)
	if len(pols) == 0 {
		return v
	}
	type fact struct {
		user string
		err  error
	}
	seen := map[string]fact{}
	for _, t := range app.NonRootTargets(a) {
		if t.Image == "" {
			continue // a git app before its first build: checked when it deploys one
		}
		f, ok := seen[t.Image]
		if !ok {
			f.user, f.err = user(t.Image)
			seen[t.Image] = f
		}
		for _, p := range pols {
			switch {
			case f.err != nil:
				v.Warn = append(v.Warn, fmt.Sprintf("%s: %simage %s: its user is unknown (%s); set container.user to a non-root user", p.Name, t.Where, t.Image, truncate(f.err.Error(), 200)))
			case app.RootUser(f.user):
				m := fmt.Sprintf("%s: %simage %s runs as root; set container.user to a non-root user (uid:gid)", p.Name, t.Where, t.Image)
				if p.Warns() {
					v.Warn = append(v.Warn, m)
				} else {
					v.Deny = append(v.Deny, m)
				}
			}
		}
	}
	return v
}

// imageUser reads an image's configured user through the inspect cache.
func (s *Server) imageUser(ctx context.Context) imageUserFunc {
	return func(image string) (string, error) {
		cfg, err := s.inspectImage(ctx, image)
		if err != nil {
			slog.Debug("policy non_root: inspect", "image", image, "err", err)
			return "", err
		}
		return cfg.User, nil
	}
}

// checkNonRoot: a's containers against the non_root rules of ps.
func (s *Server) checkNonRoot(ctx context.Context, ps []app.Policy, a *app.App) app.Violations {
	if len(nonRootPolicies(ps, a.Environment)) == 0 {
		return app.Violations{}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return nonRootViolations(ps, asDeployed(a), s.imageUser(ctx))
}
