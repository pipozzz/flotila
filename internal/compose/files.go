package compose

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/dotenv"
)

// Configs, secrets and env files.
//
// Top-level configs and secrets with inline content (content, or
// environment: the host variable as a ${VAR} placeholder) become config
// files of the services that use them; secret: true for secrets. A file:
// source and a service's env_file name files next to the compose file,
// which only the caller can read: the CLI reads them (FileRefs, then
// ConvertFiles again with their contents), the API takes them from the
// request (the UI's upload) and warns about the rest.

// MaxRefBytes bounds a referenced file (config, secret or env file).
const MaxRefBytes = 64 << 10

// FileRef is a local file the compose file references.
type FileRef struct {
	// Path as written, cleaned: relative to the compose file's directory.
	Path string `json:"path"`
	// Kind: config, secret or env_file.
	Kind     string   `json:"kind"`
	Services []string `json:"services,omitempty"`
	// Required: an env_file with required: false is optional.
	Required bool `json:"required"`
	// Provided: its content was given.
	Provided bool `json:"provided"`
}

// fileDef is a top-level config or secret.
type fileDef struct {
	name, kind string
	content    string
	ok         bool // content known
	file       string
}

// cleanRef is a referenced path relative to the compose file's directory,
// false for absolute paths, paths outside it and placeholders.
func cleanRef(p string) (string, bool) {
	if p == "" || hasPlaceholder(p) || strings.HasPrefix(p, "~") || path.IsAbs(p) || strings.Contains(p, "\\") {
		return "", false
	}
	q := path.Clean(p)
	if q == ".." || strings.HasPrefix(q, "../") || q == "." {
		return "", false
	}
	return q, true
}

// literal keeps a file's text as text in flotila.yaml: plan/apply fill
// ${VAR} placeholders, $${ stays ${.
func literal(s string) string { return strings.ReplaceAll(s, "${", "$${") }

func (c *conv) ref(p, kind, svc string, required bool) *FileRef {
	for i := range c.refs {
		r := &c.refs[i]
		if r.Path == p && r.Kind == kind {
			if svc != "" && !slices.Contains(r.Services, svc) {
				r.Services = append(r.Services, svc)
			}
			r.Required = r.Required || required
			return r
		}
	}
	_, given := c.files[p]
	r := FileRef{Path: p, Kind: kind, Required: required, Provided: given}
	if svc != "" {
		r.Services = []string{svc}
	}
	c.refs = append(c.refs, r)
	return &c.refs[len(c.refs)-1]
}

// topFiles reads the top-level configs and secrets.
func (c *conv) topFiles(doc map[string]any) {
	c.defs = map[string]*fileDef{}
	for _, kind := range []string{"config", "secret"} {
		m, _ := doc[kind+"s"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(m)) {
			d := &fileDef{name: name, kind: kind}
			c.defs[kind+"/"+name] = d
			e, _ := m[name].(map[string]any)
			switch {
			case e == nil:
				c.warn("", "%s %s: not a definition: dropped", kind, name)
			case e["content"] != nil:
				d.content, d.ok = str(e["content"]), true
			case e["environment"] != nil:
				v := str(e["environment"])
				if nameRe.FindString(v) != v {
					c.warn("", "%s %s: environment %q is not a variable name: dropped", kind, name, v)
					continue
				}
				c.vars[v] = true
				d.content, d.ok = "${"+v+"}", true
			case e["file"] != nil:
				d.file = str(e["file"])
			case e["external"] == true:
				c.warn("", "%s %s is external: add it to the services' files by hand", kind, name)
			default:
				c.warn("", "%s %s: no file, content or environment: dropped", kind, name)
			}
		}
	}
	for _, k := range []string{"configs", "secrets"} {
		if doc[k] != nil {
			if _, ok := doc[k].(map[string]any); !ok {
				c.warn("", "top-level %s: not a map: dropped", k)
			}
		}
	}
}

// fileContent is a definition's content: inline, or the provided file.
func (c *conv) fileContent(d *fileDef, svc string) (string, bool) {
	if d.ok {
		return d.content, true
	}
	if d.file == "" {
		return "", false
	}
	p, ok := cleanRef(d.file)
	if !ok {
		c.warn(svc, "%s %s: file %s is outside the compose file's directory: not read; add its content to the service's files", d.kind, d.name, d.file)
		return "", false
	}
	c.ref(p, d.kind, svc, true)
	b, given := c.files[p]
	switch {
	case !given:
		c.warn(svc, "%s %s: file %s not read: add its content to the service's files (flotila import compose in a terminal reads it; in the UI upload it)", d.kind, d.name, p)
		return "", false
	case len(b) > app.MaxFileBytes:
		c.warn(svc, "%s %s: file %s is over %d KiB: dropped", d.kind, d.name, p, app.MaxFileBytes>>10)
		return "", false
	case !utf8.Valid(b) || slices.Contains(b, 0):
		c.warn(svc, "%s %s: file %s is not text: dropped (bake it into the image)", d.kind, d.name, p)
		return "", false
	}
	return literal(string(b)), true
}

// fileMode reads a mode: an octal string, or a number written in octal
// (0440, which YAML 1.2 reads as 440) or in decimal (288).
func fileMode(v any) (string, bool) {
	s := strings.TrimPrefix(str(v), "0o")
	if s == "" {
		return "", true
	}
	if strings.Trim(s, "01234567") == "" && len(s) >= 3 && len(s) <= 4 {
		if n, err := strconv.ParseUint(s, 8, 32); err == nil && n <= 0o777 {
			return fmt.Sprintf("0%03o", n), true
		}
		return "", false
	}
	if _, isNum := v.(json.Number); isNum {
		if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 0o777 {
			return fmt.Sprintf("0%03o", n), true
		}
	}
	return "", false
}

// serviceFiles turns a service's configs and secrets into its files.
func (c *conv) serviceFiles(n string, s map[string]any, a *appSvc) {
	for _, kind := range []string{"config", "secret"} {
		for _, e := range asList(s[kind+"s"]) {
			var src, target string
			var mode any
			m, isMap := e.(map[string]any)
			if isMap {
				src, target, mode = str(m["source"]), str(m["target"]), m["mode"]
				if m["uid"] != nil || m["gid"] != nil {
					c.warn(n, "%s %s: uid/gid dropped: flotila's files belong to root (mode keeps them readable)", kind, src)
				}
			} else {
				src = str(e)
			}
			d := c.defs[kind+"/"+src]
			if d == nil {
				c.warn(n, "%s %s is not defined at the top level: dropped", kind, src)
				continue
			}
			switch {
			case target == "" && kind == "secret":
				target = "/run/secrets/" + src
			case target == "":
				target = "/" + src
			case !strings.HasPrefix(target, "/") && kind == "secret":
				target = "/run/secrets/" + target
			case !strings.HasPrefix(target, "/"):
				target = "/" + target
			}
			content, ok := c.fileContent(d, n)
			if !ok {
				continue
			}
			f := app.File{Path: path.Clean(target), Content: content, Secret: kind == "secret"}
			if md, ok := fileMode(mode); ok {
				f.Mode = md
			} else {
				c.warn(n, "%s %s: mode %s is not octal permissions: the default 0644", kind, src, str(mode))
			}
			if a.svc.File(f.Path) != nil {
				c.warn(n, "%s %s: %s is already a file of the service: dropped", kind, src, f.Path)
				continue
			}
			a.svc.Files = append(a.svc.Files, f)
			if f.Secret && !strings.HasPrefix(content, "${") {
				c.warn(n, "secret %s: its content is in this flotila.yaml (the API hides it once applied): keep the file private", src)
			}
		}
		if s[kind+"s"] != nil && asList(s[kind+"s"]) == nil {
			c.warn(n, "%ss: not a list: dropped", kind)
		}
	}
}

// envFile is one env_file entry.
type envFile struct {
	path     string
	required bool
}

func envFileList(v any) []envFile {
	var out []envFile
	add := func(e any) {
		if m, ok := e.(map[string]any); ok {
			out = append(out, envFile{str(m["path"]), m["required"] != false})
		} else if s := str(e); s != "" {
			out = append(out, envFile{s, true})
		}
	}
	if l, ok := v.([]any); ok {
		for _, e := range l {
			add(e)
		}
	} else {
		add(v)
	}
	return out
}

// envFiles merges each service's env_file under its environment (the
// environment wins, a later file wins over an earlier one), as compose
// does; values are text (no interpolation).
func (c *conv) envFiles(services map[string]any) {
	read := false
	for _, n := range slices.Sorted(maps.Keys(services)) {
		s, _ := services[n].(map[string]any)
		if s == nil || s["env_file"] == nil {
			continue
		}
		vals := map[string]string{}
		for _, ef := range envFileList(s["env_file"]) {
			p, ok := cleanRef(ef.path)
			if !ok {
				c.warn(n, "env_file %s is outside the compose file's directory: not read; add its variables to env", ef.path)
				continue
			}
			c.ref(p, "env_file", n, ef.required)
			b, given := c.files[p]
			switch {
			case !given && !ef.required:
				continue
			case !given:
				c.warn(n, "env_file %s not read: add its variables to env (flotila import compose in a terminal reads it; in the UI upload it)", p)
				continue
			case len(b) > MaxRefBytes:
				c.warn(n, "env_file %s is over %d KiB: not read", p, MaxRefBytes>>10)
				continue
			}
			res := dotenv.Parse(b)
			if err := res.Err(); err != nil {
				c.warn(n, "env_file %s: %v (those lines skipped)", p, err)
			}
			for _, e := range res.Entries {
				vals[e.Key] = literal(e.Value)
			}
			read = true
		}
		delete(s, "env_file")
		if len(vals) == 0 {
			continue
		}
		merged := map[string]any{}
		for k, v := range vals {
			merged[k] = v
		}
		switch x := s["environment"].(type) {
		case map[string]any:
			maps.Copy(merged, x)
		case []any:
			for _, e := range x {
				k, v, ok := strings.Cut(str(e), "=")
				if ok {
					merged[strings.TrimSpace(k)] = v
				} else {
					merged[strings.TrimSpace(k)] = nil
				}
			}
		}
		s["environment"] = merged
	}
	if read {
		c.warn("", "values from env files are written into flotila.yaml as they are: keep it private, or seal the secret ones (flotila seal)")
	}
}

// cleanFiles keys the given files by their cleaned paths.
func cleanFiles(files map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for k, v := range files {
		if p, ok := cleanRef(k); ok {
			out[p] = v
		}
	}
	return out
}
