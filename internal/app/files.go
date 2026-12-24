package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Config files per service: a service's Files are written into its
// containers at their paths (nginx.conf, a Prometheus config, app.yaml),
// so a config change needs no new image.
//
// Content is kept like env, outside the app record: in the control
// plane's variable FilesPath(app, service), which no task reads. Before
// each deploy the control plane resolves the references in it
// (${{app.KEY}}, ${{secret:…}}; ${{db.URL}} stays for the node) and
// writes the result into the service's link variable (nomad/jobs/<app>/
// <service>, item FileKey(path)); a Nomad template renders it from there
// into the task's secrets/ directory and the docker driver binds it,
// read-only, at the path. The content never enters the template's text,
// so {{ }} in a file is plain text. A secret file's content is never
// returned by the API (only its hash), like env values.

// File is one config file of a service.
type File struct {
	// Path is the absolute path in the container (/etc/nginx/nginx.conf).
	Path string `json:"path"`
	// Content is the file's text. For a secret file it is write-only: an
	// update without it keeps the stored content.
	Content string `json:"content,omitempty"`
	// Mode: octal permissions, default 0644.
	Mode string `json:"mode,omitempty"`
	// Secret: the content is never shown again (API, exports, diffs).
	Secret bool `json:"secret,omitempty"`
	// Hash of the content (ContentHash), set by the control plane: how
	// the API, exports and deploy diffs show a file's content.
	Hash string `json:"content_sha256,omitempty"`
}

// Limits: the contents of a service's files share one Nomad variable
// (64 KiB), twice (FilesPath and the link variable, next to the link
// passwords and the resolved env).
const (
	MaxFiles           = 20
	MaxFileBytes       = 32 << 10
	MaxServiceFileSize = 48 << 10
	// MaxResolvedFileSize bounds a service's files after references are
	// replaced (values can be longer than the references).
	MaxResolvedFileSize = 56 << 10
	DefaultFileMode     = "0644"
)

// FilesPath is the control plane's variable with the contents of a
// service's files (items FileKey(path)).
func FilesPath(appID, service string) string { return "flotila/files/" + appID + "/" + service }

// FileKey is the variable item of a file: "_" + a hash of its path, so
// it never clashes with a database ID (link passwords) or an env name.
func FileKey(path string) string {
	sum := sha256.Sum256([]byte(path))
	return "_file_" + hex.EncodeToString(sum[:8])
}

// ContentHash is how a file's content is shown when it is not: equal
// contents, equal hashes.
func ContentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

// FileMode is the file's mode with the default.
func (f *File) FileMode() string {
	if f.Mode == "" {
		return DefaultFileMode
	}
	if len(f.Mode) == 3 {
		return "0" + f.Mode
	}
	return f.Mode
}

// HasRefs is true when the content references other values.
func (f *File) HasRefs() bool {
	return envRefRe.MatchString(f.Content) || secretRefRe.MatchString(f.Content)
}

// HasFiles is true when any service has a config file.
func (a *App) HasFiles() bool {
	for _, sv := range a.Services {
		if len(sv.Files) > 0 {
			return true
		}
	}
	return false
}

// HasFileRefs is true when any file references other values.
func (a *App) HasFileRefs() bool {
	for _, sv := range a.Services {
		for i := range sv.Files {
			if sv.Files[i].HasRefs() {
				return true
			}
		}
	}
	return false
}

// File finds a file of the service by path.
func (sv *Service) File(path string) *File {
	for i := range sv.Files {
		if sv.Files[i].Path == path {
			return &sv.Files[i]
		}
	}
	return nil
}

// KeepFiles fills the content of secret files sent without it from the
// previous version of the service (GET never returns it), and sets each
// file's hash.
func (sv *Service) KeepFiles(prev *Service) error {
	for i := range sv.Files {
		f := &sv.Files[i]
		if f.Secret && f.Content == "" {
			var p *File
			if prev != nil {
				p = prev.File(f.Path)
			}
			if p == nil {
				return fmt.Errorf("service %s: file %s: secret, but no content given and none stored", sv.Name, f.Path)
			}
			f.Content = p.Content
		}
		f.Hash = ContentHash(f.Content)
	}
	return nil
}

// HideSecretFiles removes the content of secret files (the API shows
// their hash only).
func (a *App) HideSecretFiles() {
	for i := range a.Services {
		sv := &a.Services[i]
		if !slices.ContainsFunc(sv.Files, func(f File) bool { return f.Secret }) {
			continue
		}
		sv.Files = slices.Clone(sv.Files)
		for j := range sv.Files {
			if sv.Files[j].Secret {
				sv.Files[j].Content = ""
			}
		}
	}
}

var (
	filePathRe = regexp.MustCompile(`^(/[A-Za-z0-9._@+=-]+)+$`)
	fileModeRe = regexp.MustCompile(`^0?[0-7]{3}$`)
	// Paths Nomad or the kernel own in a container.
	reservedFileDirs = []string{"/alloc", "/local", "/secrets", "/proc", "/sys", "/dev"}
)

// under reports whether p is dir or inside it.
func under(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func (sv *Service) validateFiles(pre string) []error {
	if len(sv.Files) == 0 {
		return nil
	}
	var errs []error
	if len(sv.Files) > MaxFiles {
		errs = append(errs, fmt.Errorf(pre+"files: at most %d", MaxFiles))
	}
	total := 0
	var paths []string
	for _, f := range sv.Files {
		p := pre + "file " + f.Path + ": "
		total += len(f.Content)
		switch {
		case !filePathRe.MatchString(f.Path):
			errs = append(errs, fmt.Errorf(pre+"file %q: path must be absolute (letters, digits and . _ @ + = -)", f.Path))
			continue
		case slices.ContainsFunc(strings.Split(f.Path[1:], "/"), func(s string) bool { return s == "." || s == ".." }):
			errs = append(errs, errors.New(p+"no . or .. in the path"))
			continue
		case slices.ContainsFunc(reservedFileDirs, func(d string) bool { return under(f.Path, d) }):
			errs = append(errs, fmt.Errorf(p+"not under %s", strings.Join(reservedFileDirs, ", ")))
			continue
		}
		if f.Mode != "" && !fileModeRe.MatchString(f.Mode) {
			errs = append(errs, errors.New(p+"mode: octal like 0644"))
		}
		if len(f.Content) > MaxFileBytes {
			errs = append(errs, fmt.Errorf(p+"at most %d KiB", MaxFileBytes>>10))
		}
		if !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) {
			errs = append(errs, errors.New(p+"text only (UTF-8)"))
		}
		for _, q := range paths {
			if under(f.Path, q) || under(q, f.Path) {
				errs = append(errs, fmt.Errorf(p+"collides with file %s", q))
			}
		}
		for _, v := range sv.Volumes {
			if under(f.Path, v.Path) || under(v.Path, f.Path) {
				errs = append(errs, fmt.Errorf(p+"collides with volume %s (%s)", v.Name, v.Path))
			}
		}
		paths = append(paths, f.Path)
	}
	if total > MaxServiceFileSize {
		errs = append(errs, fmt.Errorf(pre+"files: at most %d KiB together", MaxServiceFileSize>>10))
	}
	return errs
}

// FileDBRef is a database reference in a file (${{db.URL}}, ${{db.HOST}}):
// rendered on the node, where the database's address is known. Part is
// "" for the connection URL, else a part of DBRefParts.
type FileDBRef struct {
	Link DBLink `json:"link"`
	Part string `json:"part,omitempty"`
	// Addr: an app's service address (${{api.HOSTPORT}}) instead of a
	// database; Link is empty then.
	Addr *AddrRef `json:"addr,omitempty"`
}

// ResolvedFile is a file as of one deploy: its text with app and secret
// references replaced, split at its database references (len(Segments)
// = len(DBs)+1).
type ResolvedFile struct {
	Path     string
	Mode     string
	Key      string
	Segments []string
	DBs      []FileDBRef
}

// Item is the link variable item of the file: the text when it has no
// database reference, else the segments as a JSON array.
func (f *ResolvedFile) Item() string {
	if len(f.DBs) == 0 {
		return strings.Join(f.Segments, "")
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(f.Segments)
	return strings.TrimSpace(b.String())
}

// ResolvedFiles are an app's files as of one deploy, by service. Set by
// the control plane, never stored in the app record.
type ResolvedFiles struct {
	Services map[string][]ResolvedFile
	// Passwords of the databases the files reference, by database ID
	// (items of the link variable, like explicit links).
	Passwords map[string]string
	// Digest changes whenever a file does: it is in the job's meta, so a
	// changed file or referenced value makes a new job version.
	Digest string
}

// SetDigest computes Digest from the files.
func (r *ResolvedFiles) SetDigest() {
	b, _ := json.Marshal(r.Services)
	sum := sha256.Sum256(b)
	r.Digest = hex.EncodeToString(sum[:8])
}
