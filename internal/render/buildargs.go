package render

import (
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// buildArgFlags are the build script's lines that collect buildctl's
// flags for source.build_args and source.build_secrets in "$@". Values
// travel base64-encoded (no shell quoting, no Nomad interpolation of
// ${...}). A Dockerfile gets --opt build-arg:NAME=value; Railpack takes
// every variable of its plan as a secret of the same name, so there a
// build argument is a secret from the env (FLOTILA_BUILD_ARG_<n>). Build
// secrets are files the build secrets' templates render.
func buildArgFlags(g *app.GitSource) string {
	var b strings.Builder
	b.WriteString("set --\n")
	keys := slices.Sorted(maps.Keys(g.BuildArgs))
	if len(keys) > 0 {
		var rp, df strings.Builder
		for i, k := range keys {
			v := base64.StdEncoding.EncodeToString([]byte(g.BuildArgs[k]))
			fmt.Fprintf(&rp, "  export FLOTILA_BUILD_ARG_%d=\"$(echo '%s' | base64 -d)\"\n  set -- \"$@\" --secret id=%s,env=FLOTILA_BUILD_ARG_%d\n", i, v, k, i)
			fmt.Fprintf(&df, "  set -- \"$@\" --opt \"build-arg:%s=$(echo '%s' | base64 -d)\"\n", k, v)
		}
		b.WriteString("if [ \"$B\" = railpack ]; then\n" + rp.String() + "else\n" + df.String() + "fi\n")
		b.WriteString(fmt.Sprintf("echo \"flotila: build arguments %s\"\n", strings.Join(keys, " ")))
	}
	for _, k := range g.BuildSecrets {
		fmt.Fprintf(&b, "set -- \"$@\" --secret id=%s,src=%s/%s\n", k, BuildSecretsDir, k)
	}
	if len(g.BuildSecrets) > 0 {
		b.WriteString(fmt.Sprintf("echo \"flotila: build secrets %s\"\n", strings.Join(g.BuildSecrets, " ")))
	}
	return b.String()
}

// railpackEnv are railpack prepare's --env flags: the names go into the
// plan's secrets, the values only steer its detection (never into the
// plan file).
func railpackEnv(g *app.GitSource) string {
	var b strings.Builder
	for i, k := range slices.Sorted(maps.Keys(g.BuildArgs)) {
		fmt.Fprintf(&b, " \\\n  --env \"%s=$FLOTILA_BUILD_ARG_%d\"", k, i)
	}
	for _, k := range g.BuildSecrets {
		fmt.Fprintf(&b, " \\\n  --env \"%s=$(cat %s/%s)\"", k, BuildSecretsDir, k)
	}
	return b.String()
}

// buildSecretTemplates render each build secret's value from the build
// group's variable (BuildSecretsPath) into a file of the task's secrets
// directory; the job spec holds only the names.
func buildSecretTemplates(a *app.App) []*api.Template {
	if a.Source == nil {
		return nil
	}
	path := BuildSecretsPath(a.ID)
	var out []*api.Template
	for _, k := range a.Source.BuildSecrets {
		out = append(out, &api.Template{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ if nomadVarExists %[1]q }}{{ with nomadVar %[1]q }}{{ range .Tuples }}{{ if eq .K %[2]q }}{{ .V }}{{ end }}{{ end }}{{ end }}{{ end }}`, path, k)),
			DestPath:     ptr("secrets/build/" + k),
			ChangeMode:   ptr("noop"),
		})
	}
	return out
}

// Items of the build group's variable (BuildSecretsPath) for git over
// SSH (#832): the app's deploy key (OpenSSH private key) and the pinned
// known_hosts. Not env names (a "-"), so never a build secret's.
const (
	SSHKeyItem        = "ssh-key"
	SSHKnownHostsItem = "ssh-known-hosts"
	SSHKeyCreatedItem = "ssh-key-created"
	// SSHDir is where the build task finds the key and known_hosts.
	SSHDir = "/secrets/ssh"
	// BuildUID is the rootless BuildKit image's user: the key file is
	// its own, mode 0600 (ssh refuses a key others can read).
	BuildUID = 1000
)

// sshTemplates render the deploy key and the pinned host keys from the
// build group's variable into the task's secrets directory; the job
// spec holds neither.
func sshTemplates(a *app.App) []*api.Template {
	if !a.Source.SSH() {
		return nil
	}
	path := BuildSecretsPath(a.ID)
	item := func(k, dest, perms string) *api.Template {
		return &api.Template{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ if nomadVarExists %[1]q }}{{ with nomadVar %[1]q }}{{ range .Tuples }}{{ if eq .K %[2]q }}{{ .V }}{{ end }}{{ end }}{{ end }}{{ end }}`, path, k)),
			DestPath:     ptr("secrets/ssh/" + dest),
			ChangeMode:   ptr("noop"),
			Perms:        ptr(perms),
			Uid:          ptr(BuildUID),
			Gid:          ptr(BuildUID),
		}
	}
	return []*api.Template{item(SSHKeyItem, "key", "0600"), item(SSHKnownHostsItem, "known_hosts", "0644")}
}

// sshCommand is GIT_SSH_COMMAND of a build over SSH: only the deploy
// key, only the pinned host keys, strict host key checking, no prompts.
const sshCommand = "ssh -F /dev/null -i " + SSHDir + "/key -o IdentitiesOnly=yes -o UserKnownHostsFile=" + SSHDir + "/known_hosts -o GlobalKnownHostsFile=/dev/null -o StrictHostKeyChecking=yes -o BatchMode=yes -o ConnectTimeout=30"

// platformFlags are the build script's lines for source.platforms: one
// BuildKit worker must offer every platform (natively or through QEMU
// binfmt handlers on the build node), checked with buildctl debug
// workers before the build so a missing emulator fails with a clear
// message; then --opt platform= makes the frontend (Dockerfile or
// Railpack) build each and push one image index.
func platformFlags(g *app.GitSource) string {
	if len(g.Platforms) == 0 {
		return ""
	}
	list := strings.Join(g.Platforms, ",")
	return fmt.Sprintf(`echo "flotila: platforms %[1]s"
WORKERS="$(buildctl-daemonless.sh debug workers 2>&1)" || { echo "flotila: buildctl debug workers: $WORKERS"; exit 1; }
HAVE=",$(echo "$WORKERS" | tr -s '[:space:]' ','),"
for P in %[2]s; do
  case "$HAVE" in
    *",$P,"*) ;;
    *) echo "flotila: platform $P is not available on the build node $FLOTILA_NODE (BuildKit offers: $(echo "$WORKERS" | tail -n +2 | tr -s '[:space:]' ' ')). Install QEMU binfmt handlers on the build nodes: docker run --privileged --rm tonistiigi/binfmt --install all"; exit 1 ;;
  esac
done
set -- "$@" --opt platform=%[1]s
`, list, strings.Join(g.Platforms, " "))
}
