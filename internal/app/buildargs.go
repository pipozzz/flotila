package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Bounds of a git source's build arguments and build secrets.
const (
	MaxBuildArgs     = 50
	MaxBuildArgValue = 4096
)

// GitAuthSecret is the BuildKit secret id of the clone token (Dockerfiles
// that fetch private modules use it); no build secret takes the name.
const GitAuthSecret = "GIT_AUTH_TOKEN"

// validateBuildArgs checks source.build_args and source.build_secrets:
// env-style names, plain values without NUL, a name in one list only.
// Whether a secret's name is in the app's env is checked when a build
// starts (the env may come from env groups or a later PUT).
func (g *GitSource) validateBuildArgs() []error {
	var errs []error
	if len(g.BuildArgs) > MaxBuildArgs {
		errs = append(errs, fmt.Errorf("source.build_args: at most %d", MaxBuildArgs))
	}
	for _, k := range slices.Sorted(maps.Keys(g.BuildArgs)) {
		v := g.BuildArgs[k]
		if !envRe.MatchString(k) {
			errs = append(errs, fmt.Errorf("source.build_args: invalid name %q (letters, digits, _; not starting with a digit)", k))
		}
		if len(v) > MaxBuildArgValue || strings.ContainsRune(v, 0) {
			errs = append(errs, fmt.Errorf("source.build_args.%s: a value of at most %d bytes", k, MaxBuildArgValue))
		}
	}
	if len(g.BuildSecrets) > MaxBuildArgs {
		errs = append(errs, fmt.Errorf("source.build_secrets: at most %d", MaxBuildArgs))
	}
	seen := map[string]bool{}
	for _, k := range g.BuildSecrets {
		switch {
		case !envRe.MatchString(k):
			errs = append(errs, fmt.Errorf("source.build_secrets: invalid name %q (an env key of the app)", k))
		case k == GitAuthSecret:
			errs = append(errs, errors.New("source.build_secrets: "+GitAuthSecret+" is the clone token's secret"))
		case seen[k]:
			errs = append(errs, fmt.Errorf("source.build_secrets: %s twice", k))
		case hasKey(g.BuildArgs, k):
			errs = append(errs, fmt.Errorf("source.build_secrets: %s is also a build argument", k))
		}
		seen[k] = true
	}
	return errs
}

func hasKey(m map[string]string, k string) bool { _, ok := m[k]; return ok }

// BuildSecretValues picks the build secrets' values out of the app's env
// (resolved, with env groups and references, when the app has them). A
// name not in the env is an error: the build would get an empty secret.
func (g *GitSource) BuildSecretValues(env map[string]string) (map[string]string, error) {
	if g == nil || len(g.BuildSecrets) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(g.BuildSecrets))
	var missing []string
	for _, k := range g.BuildSecrets {
		v, ok := env[k]
		if !ok {
			missing = append(missing, k)
			continue
		}
		out[k] = v
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("source.build_secrets: %s not in the app's env", strings.Join(missing, ", "))
	}
	return out, nil
}
