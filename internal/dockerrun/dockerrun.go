// Package dockerrun turns a `docker run` command line into a one-service
// docker-compose document, so that the compose import (internal/compose)
// converts it with exactly the same rules as a compose file.
package dockerrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

// MaxBytes bounds the command line read.
const MaxBytes = 64 << 10

// Result is the compose document (JSON, which is YAML) and what was
// dropped or changed on the way.
type Result struct {
	Compose  []byte
	Service  string
	Warnings []string
}

// valueFlags take a value (the next word or after "="). Long names
// without the dashes; short ones as "-x".
var valueFlags = map[string]string{
	"-p": "publish", "-e": "env", "-v": "volume", "-u": "user", "-w": "workdir", "-m": "memory",
	"-h": "hostname", "-l": "label", "-a": "attach", "-c": "cpu-shares",
	"publish": "", "env": "", "env-file": "", "volume": "", "mount": "", "name": "", "restart": "",
	"entrypoint": "", "user": "", "workdir": "", "memory": "", "memory-reservation": "", "cpus": "",
	"health-cmd": "", "health-interval": "", "health-timeout": "", "health-retries": "",
	"health-start-period": "", "health-start-interval": "", "cap-drop": "", "cap-add": "", "tmpfs": "",
	"shm-size": "", "add-host": "", "hostname": "", "label": "", "label-file": "", "expose": "",
	"stop-signal": "", "stop-timeout": "", "security-opt": "", "ulimit": "",
	"network": "", "net": "", "network-alias": "", "net-alias": "", "device": "", "pid": "", "ipc": "",
	"uts": "", "userns": "", "cgroupns": "", "cgroup-parent": "", "runtime": "", "gpus": "", "sysctl": "",
	"log-driver": "", "log-opt": "", "dns": "", "dns-search": "", "dns-option": "", "dns-opt": "",
	"platform": "", "pull": "", "attach": "", "cpu-shares": "", "cpuset-cpus": "", "cpuset-mems": "",
	"cpu-period": "", "cpu-quota": "", "memory-swap": "", "memory-swappiness": "", "kernel-memory": "",
	"blkio-weight": "", "device-read-bps": "", "device-write-bps": "", "device-read-iops": "",
	"device-write-iops": "", "device-cgroup-rule": "", "volumes-from": "", "volume-driver": "",
	"link": "", "mac-address": "", "ip": "", "ip6": "", "group-add": "", "isolation": "",
	"storage-opt": "", "oom-score-adj": "", "pids-limit": "", "cidfile": "", "detach-keys": "",
	"annotation": "", "env-host": "",
}

// boolFlags take no value. Short letters may be combined (-dit).
var boolFlags = map[string]string{
	"-d": "detach", "-i": "interactive", "-t": "tty", "-q": "quiet", "-P": "publish-all",
	"detach": "", "interactive": "", "tty": "", "rm": "", "quiet": "", "init": "", "read-only": "",
	"privileged": "", "publish-all": "", "no-healthcheck": "", "oom-kill-disable": "", "sig-proxy": "",
	"disable-content-trust": "", "use-api-socket": "",
}

// silent: flags about the local run only, dropped without a warning.
var silent = map[string]bool{"detach": true, "interactive": true, "tty": true, "rm": true, "quiet": true,
	"sig-proxy": true, "detach-keys": true, "attach": true, "pull": true, "disable-content-trust": true, "cidfile": true,
	"platform": true}

// hostLevel: flags that reach into the host or the Docker daemon; flotila
// never renders them (render/hostaccess_test.go).
var hostLevel = map[string]string{
	"privileged": "flotila never runs privileged containers", "cap-add": "flotila never adds capabilities",
	"device": "host devices are not available (a service's gpu takes GPUs)", "pid": "host namespaces are not available",
	"ipc": "host namespaces are not available", "uts": "host namespaces are not available",
	"userns": "host namespaces are not available", "cgroupns": "host namespaces are not available",
	"cgroup-parent": "not available", "runtime": "the cluster's runtime is used", "sysctl": "sysctls are not available",
	"gpus": "use the service's gpu setting", "network": "services reach each other by their addresses (${{app.HOSTPORT}})",
	"net": "services reach each other by their addresses (${{app.HOSTPORT}})", "use-api-socket": "the Docker socket is not available",
	"volumes-from": "use a shared volume (from) instead", "link": "services reach each other by their addresses (${{app.HOSTPORT}})",
}

// Split splits a command line like a POSIX shell would for these needs:
// single and double quotes, backslash escapes, backslash-newline
// continuations, `#comment` inline comments; it stops at an unquoted ;, &&, || or | (the rest is
// another command) and reports it.
func Split(s string) (words []string, rest bool, err error) {
	var cur strings.Builder
	in := false // a word started (also an empty quoted one)
	flush := func() {
		if in {
			words = append(words, cur.String())
		}
		cur.Reset()
		in = false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
				continue
			}
			if i+1 < len(s) && s[i+1] == '\r' && i+2 < len(s) && s[i+2] == '\n' {
				i += 2
				continue
			}
			if i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				in = true
			}
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, false, errors.New("unterminated single quote")
			}
			cur.WriteString(s[i+1 : i+1+j])
			in = true
			i += j + 1
		case c == '"':
			i++
			for ; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`\n", s[i+1]) >= 0 {
					i++
					if s[i] == '\n' {
						continue
					}
				}
				cur.WriteByte(s[i])
			}
			if i >= len(s) {
				return nil, false, errors.New("unterminated double quote")
			}
			in = true
		case c == '`' && !in && strings.HasPrefix(s[i+1:], "#"):
			// `#optional`: a comment in a command substitution, which
			// READMEs use to mark optional flags inline. It expands to
			// nothing.
			j := strings.IndexByte(s[i+1:], '`')
			if j < 0 {
				return nil, false, errors.New("unterminated backquote")
			}
			i += j + 1
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			flush()
		case c == '#' && !in:
			// A comment to the end of the line.
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == ';' || c == '|' || c == '&':
			flush()
			return words, true, nil
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	flush()
	return words, false, nil
}

// Convert reads a docker run command line.
func Convert(cmdline string) (*Result, error) {
	if len(cmdline) > MaxBytes {
		return nil, fmt.Errorf("the command is longer than %d KiB", MaxBytes>>10)
	}
	words, rest, err := Split(cmdline)
	if err != nil {
		return nil, err
	}
	res := &Result{}
	warn := func(f string, a ...any) { res.Warnings = append(res.Warnings, fmt.Sprintf(f, a...)) }
	if rest {
		warn("only the first command is read: what follows ;, && or | is ignored")
	}
	// The command: [sudo] docker|podman [container] run|create
	i := 0
	for i < len(words) && (words[i] == "sudo" || words[i] == "$" || strings.Contains(words[i], "=") && !strings.HasPrefix(words[i], "-")) {
		i++ // sudo, a prompt, VAR=value prefixes
	}
	if i < len(words) && (path.Base(words[i]) == "docker" || path.Base(words[i]) == "podman" || path.Base(words[i]) == "nerdctl") {
		i++
		if i < len(words) && words[i] == "container" {
			i++
		}
		if i >= len(words) || (words[i] != "run" && words[i] != "create") {
			return nil, errors.New("not a docker run command: give e.g. docker run -p 8080:80 nginx:1.27")
		}
		i++
	} else if i < len(words) && (words[i] == "run" || words[i] == "create") {
		i++
	}
	svc := map[string]any{}
	env := map[string]any{}
	var ports, volumes, envFiles, capDrop, secOpt, tmpfs, hosts, expose []string
	labels := map[string]any{}
	ulimits := map[string]any{}
	health := map[string]any{}
	topVolumes := map[string]any{}
	var name, image string
	var command []string
	set := func(flag, val string) {
		switch flag {
		case "publish":
			ports = append(ports, val)
		case "env":
			k, v, ok := strings.Cut(val, "=")
			if !ok {
				// From the shell's environment where docker ran.
				env[k] = "${" + k + "}"
				warn("env %s: its value came from your shell; set it in flotila", k)
			} else {
				env[k] = v
			}
		case "env-file":
			envFiles = append(envFiles, val)
		case "volume":
			volumes = append(volumes, val)
			src, _, _ := strings.Cut(val, ":")
			if src != "" && !strings.ContainsAny(src[:1], "/.~$") && strings.Contains(val, ":") {
				topVolumes[src] = map[string]any{}
			}
		case "mount":
			m, err := mount(val)
			if err != "" {
				warn("--mount %s: %s", val, err)
				return
			}
			if m["type"] == "tmpfs" {
				t := fmt.Sprint(m["target"])
				if sz, ok := m["size"]; ok {
					t += ":size=" + fmt.Sprint(sz)
				}
				tmpfs = append(tmpfs, t)
				return
			}
			if m["type"] == "volume" && m["source"] != nil {
				topVolumes[fmt.Sprint(m["source"])] = map[string]any{}
			}
			delete(m, "size")
			raw, _ := json.Marshal(m)
			volumes = append(volumes, "\x00"+string(raw))
		case "name":
			name = val
		case "restart":
			svc["restart"] = val
		case "entrypoint":
			svc["entrypoint"] = []string{val}
		case "user":
			svc["user"] = val
		case "workdir":
			svc["working_dir"] = val
		case "memory":
			svc["mem_limit"] = val
		case "memory-reservation":
			svc["mem_reservation"] = val
		case "cpus":
			svc["cpus"] = val
		case "health-cmd":
			health["test"] = []string{"CMD-SHELL", val}
		case "health-interval", "health-timeout", "health-start-period", "health-start-interval":
			health[strings.ReplaceAll(strings.TrimPrefix(flag, "health-"), "-", "_")] = val
		case "health-retries":
			health["retries"] = val
		case "cap-drop":
			capDrop = append(capDrop, val)
		case "security-opt":
			secOpt = append(secOpt, val)
		case "tmpfs":
			tmpfs = append(tmpfs, val)
		case "shm-size":
			svc["shm_size"] = val
		case "add-host":
			hosts = append(hosts, val)
		case "hostname":
			svc["hostname"] = val
		case "label":
			k, v, _ := strings.Cut(val, "=")
			labels[k] = v
		case "expose":
			expose = append(expose, val)
		case "stop-signal":
			svc["stop_signal"] = val
		case "stop-timeout":
			svc["stop_grace_period"] = val + "s"
		case "ulimit":
			k, v, _ := strings.Cut(val, "=")
			soft, hard, ok := strings.Cut(v, ":")
			if ok {
				ulimits[k] = map[string]any{"soft": soft, "hard": hard}
			} else {
				ulimits[k] = v
			}
		case "init":
			svc["init"] = true
		case "read-only":
			svc["read_only"] = true
		case "no-healthcheck":
			health["disable"] = true
		case "publish-all":
			warn("--publish-all: publish the ports you need with -p")
		default:
			if why, ok := hostLevel[flag]; ok {
				warn("--%s dropped: %s", flag, why)
			} else if !silent[flag] {
				warn("--%s dropped: flotila has no equivalent", flag)
			}
		}
	}
	for ; i < len(words); i++ {
		w := words[i]
		if w == "--" {
			i++
			break
		}
		if !strings.HasPrefix(w, "-") || w == "-" {
			break
		}
		if strings.HasPrefix(w, "--") {
			f, val, hasVal := strings.Cut(w[2:], "=")
			if _, ok := valueFlags[f]; ok {
				if !hasVal {
					if i+1 >= len(words) {
						return nil, fmt.Errorf("--%s needs a value", f)
					}
					i++
					val = words[i]
				}
				set(f, val)
				continue
			}
			if _, ok := boolFlags[f]; ok {
				if hasVal && (val == "false" || val == "0") {
					continue
				}
				set(f, "")
				continue
			}
			// Unknown: a value after "=" is unambiguous; otherwise assume a switch.
			warn("--%s dropped: not a docker run option flotila knows", f)
			continue
		}
		// Short flags: -p 80:80, -p80:80, -dit, -e=K=V.
		for j := 1; j < len(w); j++ {
			short := "-" + w[j:j+1]
			if long, ok := valueFlags[short]; ok {
				val := strings.TrimPrefix(w[j+1:], "=")
				if val == "" {
					if i+1 >= len(words) {
						return nil, fmt.Errorf("%s needs a value", short)
					}
					i++
					val = words[i]
				}
				set(long, val)
				break
			}
			if long, ok := boolFlags[short]; ok {
				set(long, "")
				continue
			}
			warn("%s dropped: not a docker run option flotila knows", short)
			break
		}
	}
	if i >= len(words) {
		return nil, errors.New("no image: the command needs one, e.g. docker run nginx:1.27")
	}
	image = words[i]
	command = words[i+1:]
	svc["image"] = image
	if len(command) > 0 {
		svc["command"] = command
	}
	if len(env) > 0 {
		svc["environment"] = env
	}
	if len(envFiles) > 0 {
		svc["env_file"] = envFiles
	}
	if len(ports) > 0 {
		svc["ports"] = ports
	}
	if len(expose) > 0 {
		svc["expose"] = expose
	}
	if len(volumes) > 0 {
		var vs []any
		for _, v := range volumes {
			if strings.HasPrefix(v, "\x00") {
				var m map[string]any
				_ = json.Unmarshal([]byte(v[1:]), &m)
				vs = append(vs, m)
			} else {
				vs = append(vs, v)
			}
		}
		svc["volumes"] = vs
	}
	if len(capDrop) > 0 {
		svc["cap_drop"] = capDrop
	}
	if len(secOpt) > 0 {
		svc["security_opt"] = secOpt
	}
	if len(tmpfs) > 0 {
		svc["tmpfs"] = tmpfs
	}
	if len(hosts) > 0 {
		svc["extra_hosts"] = hosts
	}
	if len(labels) > 0 {
		svc["labels"] = labels
	}
	if len(ulimits) > 0 {
		svc["ulimits"] = ulimits
	}
	if len(health) > 0 {
		if health["test"] == nil && health["disable"] == nil {
			warn("--health-* options without --health-cmd keep the image's HEALTHCHECK command")
		}
		svc["healthcheck"] = health
	}
	if name == "" {
		base := path.Base(strings.SplitN(image, "@", 2)[0])
		if k := strings.LastIndex(base, ":"); k > 0 {
			base = base[:k]
		}
		name = base
	}
	res.Service = name
	doc := map[string]any{"services": map[string]any{name: svc}}
	if len(topVolumes) > 0 {
		doc["volumes"] = topVolumes
	}
	res.Compose, err = json.Marshal(doc)
	return res, err
}

// mount reads --mount type=volume,source=x,target=/y[,readonly] into the
// compose long volume syntax.
func mount(v string) (map[string]any, string) {
	m := map[string]any{"type": "volume"}
	for _, kv := range strings.Split(v, ",") {
		k, val, _ := strings.Cut(kv, "=")
		switch strings.ToLower(k) {
		case "type":
			m["type"] = val
		case "source", "src":
			m["source"] = val
		case "target", "destination", "dst":
			m["target"] = val
		case "readonly", "ro":
			if val == "" || val == "true" || val == "1" {
				m["read_only"] = true
			}
		case "volume-nocopy":
			if val == "" || val == "true" || val == "1" {
				m["volume"] = map[string]any{"nocopy": true}
			}
		case "tmpfs-size":
			m["size"] = val
		}
	}
	if m["target"] == nil {
		return nil, "a target is needed"
	}
	switch m["type"] {
	case "volume", "bind", "tmpfs":
	default:
		return nil, fmt.Sprintf("type %v is not supported", m["type"])
	}
	return m, ""
}
