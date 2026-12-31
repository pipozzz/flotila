package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// aclVarPaths reads the variable paths the control plane's policy lets it
// write, per namespace, from deploy/acl/flotila-cp.hcl.
func aclVarPaths(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile("../../deploy/acl/flotila-cp.hcl")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	nsRe := regexp.MustCompile(`(?m)^namespace "([^"]+)" \{`)
	pathRe := regexp.MustCompile(`path "([^"]+)"\s*\{\s*capabilities\s*=\s*\[([^\]]*)\]`)
	src := string(b)
	for _, m := range nsRe.FindAllStringSubmatchIndex(src, -1) {
		ns := src[m[2]:m[3]]
		body, depth := src[m[1]:], 1
		for i, r := range body {
			if r == '{' {
				depth++
			} else if r == '}' {
				if depth--; depth == 0 {
					body = body[:i]
					break
				}
			}
		}
		for _, p := range pathRe.FindAllStringSubmatch(body, -1) {
			if strings.Contains(p[2], `"write"`) {
				out[ns] = append(out[ns], p[1])
			}
		}
	}
	return out
}

// aclAllows: a path matches one of the policy's paths (Nomad's globs: * is
// any run of characters, / included).
func aclAllows(paths []string, path string) bool {
	for _, p := range paths {
		re := "^" + strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, ".*") + "$"
		if regexp.MustCompile(re).MatchString(path) {
			return true
		}
	}
	return false
}

// Every variable the control plane writes in flotila-system is covered by
// its ACL policy: a missing path works in the integration test (no ACLs)
// and fails with 403 on a real cluster (log drains did, #582).
func TestControlPlanePolicyVariablePaths(t *testing.T) {
	paths := aclVarPaths(t)
	sys := paths[render.SystemNamespace]
	if len(sys) == 0 {
		t.Fatalf("no variable paths for %s in flotila-cp.hcl", render.SystemNamespace)
	}
	db, a := "shop--prod--main", "shop--prod--web"
	for _, p := range []string{
		primaryVar,
		store.EnvPath(render.BackupJobID(db)),
		store.EnvPath(render.WALJobID(db)),
		store.EnvPath(render.RestoreJobID(db)),
		store.EnvPath(render.CopySnapshotsJobID(db)),
		store.EnvPath(render.DrillJobID(db)),
		store.EnvPath(render.PinJobID(db)),
		store.EnvPath(render.ImportJobID(db)),
		store.EnvPath(render.UpgradeJobID(db)),
		store.EnvPath(render.DumpJobID(db)),
		store.EnvPath(render.RepoKeyJobID("primary")),
		store.EnvPath(render.ScanJobID(time.Unix(1700000000, 0))),
		render.BuildPushAuthPath(a),
		render.BuildSecretsPath(a),
		logCollectorVar,
		"nomad/jobs/" + render.CrowdSecLAPIJob,
		"nomad/jobs/" + render.CrowdSecAgentJob,
		store.MetricsScrapeVarPath,
	} {
		if !aclAllows(sys, p) {
			t.Errorf("flotila-cp.hcl: no write on %s in namespace %s", p, render.SystemNamespace)
		}
	}
	for _, p := range []string{store.EdgeVarPath, store.EdgeCertsPath, store.EdgeClientCAsPath, store.ProbeVarPath, registryVarPath, render.LinkPath(a, "web"), store.EnvPath(a)} {
		if !aclAllows(paths["default"], p) {
			t.Errorf("flotila-cp.hcl: no write on %s in namespace default", p)
		}
	}
	// The policy stays narrow there: no wildcard over every job's secrets.
	for _, p := range sys {
		if p == "nomad/jobs/*" || p == "*" || p == "nomad/*" {
			t.Errorf("flotila-cp.hcl: %s in %s", p, render.SystemNamespace)
		}
	}
}

// Nomad refuses a job with a csi_plugin block without this capability.
func TestControlPlanePolicyRegistersCSIPlugin(t *testing.T) {
	b, err := os.ReadFile("../../deploy/acl/flotila-cp.hcl")
	if err != nil {
		t.Fatal(err)
	}
	_, sys, _ := strings.Cut(string(b), `namespace "flotila-system"`)
	sys, _, _ = strings.Cut(sys, "variables {")
	if !strings.Contains(sys, `"csi-register-plugin"`) || !strings.Contains(string(b), `host_volume "`+render.StorageVolume+`"`) || !strings.Contains(string(b), "plugin {") {
		t.Error("flotila-cp.hcl: the shared storage plugin job needs csi-register-plugin, its host volume and plugin read")
	}
}
