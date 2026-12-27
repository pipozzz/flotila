package server

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/tarsafe"
)

// Copying files to and from a running instance (`flotila cp`): a tar
// stream through Nomad exec without a terminal (a TTY would mangle the
// bytes), tar running in the container. Downloads run
// `tar -cf - -C dir base` and stream its stdout as application/x-tar;
// uploads pass the request body, re-encoded entry by entry (names
// checked: nothing absolute, no "..", nothing through a symlink of the
// same archive, no devices), to `tar -xf - -C dir`. The same roles as
// the terminal (deployer for apps, admin for databases), and the same
// recording rule: each copy writes a short recording (what was copied,
// never the content) and a file_copy event; a project that requires
// recording refuses copies while the central logs are down.

const (
	fileCopyDefaultMax = 1 << 30  // bytes per copy unless ?max=
	fileCopyMaxMax     = 64 << 30 // the largest ?max=
	fileCopyPathMax    = 4096
)

var errNoTar = errors.New("tar not found in the container: copying files needs a shell and tar in the image (busybox, alpine and debian based images have them; distroless ones do not)")

// copyPath checks a container path: absolute, no NUL, bounded; cleaned.
func copyPath(p string) (string, error) {
	switch {
	case p == "":
		return "", errors.New("path: required")
	case !strings.HasPrefix(p, "/"):
		return "", errors.New("path: must be absolute")
	case strings.ContainsRune(p, 0) || strings.ContainsAny(p, "\n\r"):
		return "", errors.New("path: invalid characters")
	case len(p) > fileCopyPathMax:
		return "", fmt.Errorf("path: at most %d characters", fileCopyPathMax)
	}
	return path.Clean(p), nil
}

// tarCreateCmd archives base in dir to stdout. "--" ends the options: a
// name such as "--use-compress-program=…" is a file, never an option
// (which could run a command outside the terminal and its recording).
func tarCreateCmd(dir, base string) []string {
	return []string{"tar", "-cf", "-", "-C", dir, "--", base}
}

// splitCopyPath is the directory to run tar in and the name to archive.
func splitCopyPath(p string) (dir, base string) {
	if p == "/" {
		return "/", "."
	}
	return path.Dir(p), path.Base(p)
}

func copyMax(r *http.Request) (int64, error) {
	v := r.URL.Query().Get("max")
	if v == "" {
		return fileCopyDefaultMax, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 || n > fileCopyMaxMax {
		return 0, fmt.Errorf("max: 1-%d bytes", int64(fileCopyMaxMax))
	}
	return n, nil
}

// copyTarget resolves the instance and task a copy runs in: ?alloc= (an
// ID prefix of this app or database), else a running instance of
// ?service= (default the first) or the database's primary.
func (s *Server) copyTarget(w http.ResponseWriter, r *http.Request) (*api.Allocation, string, bool) {
	job, task, ok := s.workload(w, r)
	if !ok {
		return nil, "", false
	}
	q := r.URL.Query()
	if alloc := q.Get("alloc"); alloc != "" {
		al, err := s.findAlloc(job, alloc)
		if err != nil {
			httpErr(w, 404, err)
			return nil, "", false
		}
		if !allocHasTask(w, r, al, task) {
			return nil, "", false
		}
		if al.ClientStatus != "running" {
			httpErr(w, 409, fmt.Errorf("instance %s is %s", al.ID[:8], al.ClientStatus))
			return nil, "", false
		}
		return al, task, true
	}
	var group string
	if strings.HasPrefix(r.URL.Path, "/api/addons/") {
		d, ok := s.loadDB(w, job)
		if !ok {
			return nil, "", false
		}
		group = app.MemberGroup(d.Primary)
	} else {
		a, err := s.store.Get(job)
		if err != nil {
			httpErr(w, 500, err)
			return nil, "", false
		}
		want := q.Get("service")
		if want == "" && task != app.MainTask {
			want = a.TaskService(task) // the service whose sidecar it is
		}
		i := slices.IndexFunc(a.Services, func(sv app.Service) bool { return want == "" || sv.Name == want })
		if i < 0 {
			httpErr(w, 404, fmt.Errorf("no service %s", want))
			return nil, "", false
		}
		group = a.Services[i].Name
		if !a.Services[i].HasTask(task) {
			httpErr(w, 404, fmt.Errorf("service %s has no task %s", group, task))
			return nil, "", false
		}
	}
	stubs, _, err := s.nomad.Jobs().Allocations(job, false, store.Stale)
	if err != nil {
		httpErr(w, 502, err)
		return nil, "", false
	}
	for _, st := range stubs {
		if st.TaskGroup == group && st.ClientStatus == "running" {
			al, _, err := s.nomad.Allocations().Info(st.ID, store.Stale)
			if err != nil {
				httpErr(w, 502, err)
				return nil, "", false
			}
			return al, task, true
		}
	}
	httpErr(w, 409, fmt.Errorf("no running instance of %s", group))
	return nil, "", false
}

// statScript prints the type and size (KiB, du) of $1, or exits 3 when
// it does not exist; 127 without tar. With $2=mkdir it creates $1 first.
const statScript = `command -v tar >/dev/null 2>&1 || exit 127
[ "$2" = mkdir ] && { mkdir -p "$1" || exit 4; }
if [ -d "$1" ]; then t=dir; elif [ -e "$1" ] || [ -L "$1" ]; then t=file; else exit 3; fi
k=$(du -sk "$1" 2>/dev/null | cut -f1)
echo "$t ${k:-0}"`

type copyStat struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Type   string `json:"type,omitempty"` // dir or file
	Size   int64  `json:"size"`           // estimate (du), bytes
	Alloc  string `json:"alloc"`
}

// statCopy runs statScript; a missing tar or shell is errNoTar.
func (s *Server) statCopy(ctx context.Context, al *api.Allocation, task, p string, mkdir bool) (copyStat, error) {
	st := copyStat{Path: p, Alloc: al.ID[:8]}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	arg := ""
	if mkdir {
		arg = "mkdir"
	}
	var out, errOut limitedBuffer
	out.max, errOut.max = 4096, 4096
	code, err := s.nomad.Allocations().Exec(ctx, al, task, false, []string{"/bin/sh", "-c", statScript, "sh", p, arg}, strings.NewReader(""), &out, &errOut, nil, nil)
	if err != nil {
		if m := strings.ToLower(err.Error()); strings.Contains(m, "not found") || strings.Contains(m, "no such file") {
			return st, errNoTar
		}
		return st, err
	}
	switch code {
	case 0:
	case 3:
		return st, nil
	case 126, 127:
		return st, errNoTar
	case 4:
		return st, fmt.Errorf("cannot create %s: %s", p, strings.TrimSpace(errOut.String()))
	default:
		return st, fmt.Errorf("exit code %d: %s", code, strings.TrimSpace(errOut.String()))
	}
	f := strings.Fields(out.String())
	if len(f) < 2 {
		return st, fmt.Errorf("unexpected output %q", truncate(out.String(), 200))
	}
	st.Exists, st.Type = true, f[0]
	k, _ := strconv.ParseInt(f[1], 10, 64)
	st.Size = k * 1024
	return st, nil
}

// copyGuard applies the recording rule; nil recorder: not recorded.
func (s *Server) copyGuard(w http.ResponseWriter, r *http.Request, title string) (*recorder, bool) {
	project, _ := s.auditTarget(r)
	rc := s.startRecording(title)
	if rc == nil && s.requireRecording(project) {
		httpErr(w, 412, fmt.Errorf("terminals in project %s must be recorded, and the central logs that keep recordings are not running", project))
		return nil, false
	}
	return rc, true
}

// copyEvent records a copy: its recording (one line saying what was
// copied) and the file_copy event.
func (s *Server) copyEvent(r *http.Request, rc *recorder, al *api.Allocation, dir, p string, n int64, files int, start time.Time, runErr error) {
	id := who(r)
	project, name := s.auditTarget(r)
	d := time.Since(start)
	what := fmt.Sprintf("%s %s %s allocation %s", dir, p, map[string]string{"download": "from", "upload": "into"}[dir], al.ID[:8])
	detail := fmt.Sprintf("%s: %s", what, humanBytes(n))
	if files > 0 {
		detail += fmt.Sprintf(" in %d entries", files)
	}
	detail += sessionNote(r)
	if runErr != nil {
		detail += "; error: " + runErr.Error()
	}
	e := store.Event{Time: time.Now().UTC(), Type: "file_copy", Project: project, Name: name, User: id.Name,
		Duration: int64(d.Seconds())}
	if rc != nil {
		rc.output([]byte(fmt.Sprintf("[flotila cp by %s] %s\r\n", id.Name, detail)))
		if err := rc.finish(); err != nil {
			slog.Warn("recording: write", "id", rc.id, "err", err)
			detail += "; the recording failed: " + err.Error()
		} else {
			detail += "; recorded"
		}
		e.Recording = rc.id
	} else {
		detail += "; not recorded (central logs are not running)"
	}
	e.Detail = detail
	s.emit(e)
	slog.Info("audit", "user", id.Name, "via", id.Via, "method", "COPY", "path", r.URL.Path, "alloc", al.ID[:8], "detail", detail)
}

// GET /api/{apps,dbs}/{name}/files/stat?path=[&service=&alloc=]: whether
// the path exists, a dir or a file, and its size (an estimate).
func (s *Server) statFiles(w http.ResponseWriter, r *http.Request) {
	p, err := copyPath(r.URL.Query().Get("path"))
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	r, ok := s.gateSession(w, r, "a file copy")
	if !ok {
		return
	}
	al, task, ok := s.copyTarget(w, r)
	if !ok {
		return
	}
	st, err := s.statCopy(r.Context(), al, task, p, false)
	if errors.Is(err, errNoTar) {
		httpErr(w, 422, err)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, st)
}

// countWriter counts and stops at max.
type countWriter struct {
	w      io.Writer
	n, max int64
	over   atomic.Bool
	cancel func()
}

func (c *countWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.max {
		c.over.Store(true)
		c.cancel()
		return 0, fmt.Errorf("larger than the limit of %s", humanBytes(c.max))
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// GET /api/{apps,dbs}/{name}/files?path=[&service=&alloc=&max=]: the
// path (a file or a directory) as a tar stream whose one top entry is
// its base name. Errors after the stream began come in the trailer
// X-Flotila-Error (the archive is then incomplete).
func (s *Server) downloadFiles(w http.ResponseWriter, r *http.Request) {
	p, err := copyPath(r.URL.Query().Get("path"))
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	max, err := copyMax(r)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	r, ok := s.gateSession(w, r, "a file copy")
	if !ok {
		return
	}
	al, task, ok := s.copyTarget(w, r)
	if !ok {
		return
	}
	rc, ok := s.copyGuard(w, r, fmt.Sprintf("%s copies %s from %s (allocation %s)", who(r).Name, p, r.PathValue("name"), al.ID[:8]))
	if !ok {
		return
	}
	st, err := s.statCopy(r.Context(), al, task, p, false)
	switch {
	case errors.Is(err, errNoTar):
		httpErr(w, 422, err)
		return
	case err != nil:
		httpErr(w, 502, err)
		return
	case !st.Exists:
		httpErr(w, 404, fmt.Errorf("%s: no such file or directory in instance %s", p, al.ID[:8]))
		return
	case st.Size > max:
		httpErr(w, 413, fmt.Errorf("%s is about %s, larger than the limit of %s (raise it with max)", p, humanBytes(st.Size), humanBytes(max)))
		return
	}
	start := time.Now()
	dir, base := splitCopyPath(p)
	name := strings.Map(func(c rune) rune {
		if c == '"' || c == '\\' || c < ' ' {
			return '_'
		}
		return c
	}, base)
	if name == "." || name == "/" {
		name = "root"
	}
	h := w.Header()
	h.Set("Content-Type", "application/x-tar")
	h.Set("Content-Disposition", `attachment; filename="`+name+`.tar"`)
	h.Set("X-Flotila-Type", st.Type)
	h.Set("X-Flotila-Size", strconv.FormatInt(st.Size, 10))
	h.Set("X-Flotila-Alloc", al.ID[:8])
	h.Set("Trailer", "X-Flotila-Error, X-Flotila-Bytes")
	w.WriteHeader(200)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cw := &countWriter{w: w, max: max, cancel: cancel}
	var errOut limitedBuffer
	errOut.max = 4096
	code, err := s.nomad.Allocations().Exec(ctx, al, task, false, tarCreateCmd(dir, base), strings.NewReader(""), cw, &errOut, nil, nil)
	switch {
	case cw.over.Load():
		err = fmt.Errorf("stopped: larger than the limit of %s", humanBytes(max))
	case err != nil:
	case code != 0:
		err = fmt.Errorf("tar: exit code %d: %s", code, truncate(strings.TrimSpace(errOut.String()), 500))
	}
	if err != nil {
		h.Set("X-Flotila-Error", err.Error())
	}
	h.Set("X-Flotila-Bytes", strconv.FormatInt(cw.n, 10))
	s.copyEvent(r, rc, al, "download", p, cw.n, 0, start, err)
}

// PUT /api/{apps,dbs}/{name}/files?path=[&service=&alloc=&max=]: the
// body, a tar stream, is extracted into the directory path (created when
// missing). 422 for an entry that would land outside it.
func (s *Server) uploadFiles(w http.ResponseWriter, r *http.Request) {
	p, err := copyPath(r.URL.Query().Get("path"))
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	max, err := copyMax(r)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	r, ok := s.gateSession(w, r, "a file copy")
	if !ok {
		return
	}
	if r.ContentLength > max {
		httpErr(w, 413, fmt.Errorf("the archive is larger than the limit of %s", humanBytes(max)))
		return
	}
	al, task, ok := s.copyTarget(w, r)
	if !ok {
		return
	}
	rc, ok := s.copyGuard(w, r, fmt.Sprintf("%s copies into %s of %s (allocation %s)", who(r).Name, p, r.PathValue("name"), al.ID[:8]))
	if !ok {
		return
	}
	st, err := s.statCopy(r.Context(), al, task, p, true)
	switch {
	case errors.Is(err, errNoTar):
		httpErr(w, 422, err)
		return
	case err != nil:
		httpErr(w, 502, err)
		return
	case st.Type != "dir":
		httpErr(w, 409, fmt.Errorf("%s is not a directory", p))
		return
	}
	start := time.Now()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	pr, pw := io.Pipe()
	body := &limitReader{r: r.Body, max: max}
	var stats tarStats
	sanErr := make(chan error, 1)
	go func() {
		err := sanitizeTar(body, pw, &stats)
		pw.CloseWithError(err)
		if err != nil {
			cancel()
		}
		sanErr <- err
	}()
	var errOut limitedBuffer
	errOut.max = 4096
	code, err := s.nomad.Allocations().Exec(ctx, al, task, false, []string{"tar", "-xf", "-", "-C", p}, pr, io.Discard, &errOut, nil, nil)
	pr.CloseWithError(errors.New("tar ended"))
	serr := <-sanErr
	status := 200
	switch {
	case serr != nil && body.over:
		status, err = 413, fmt.Errorf("stopped: the archive is larger than the limit of %s", humanBytes(max))
	case errors.As(serr, new(tarsafe.Error)):
		status, err = 422, serr
	case serr != nil && !errors.Is(serr, io.ErrClosedPipe) && !strings.Contains(serr.Error(), "tar ended"):
		status, err = 400, fmt.Errorf("the archive: %w", serr)
	case err != nil:
		status = 502
	case code != 0:
		status, err = 502, fmt.Errorf("tar: exit code %d: %s", code, truncate(strings.TrimSpace(errOut.String()), 500))
	}
	s.copyEvent(r, rc, al, "upload", p, stats.bytes, stats.entries, start, err)
	if err != nil {
		httpErr(w, status, err)
		return
	}
	writeJSON(w, map[string]any{"path": p, "alloc": al.ID[:8], "entries": stats.entries, "bytes": stats.bytes})
}

// limitReader fails once more than max bytes were read.
type limitReader struct {
	r    io.Reader
	n    int64
	max  int64
	over bool
}

func (l *limitReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.n += int64(n)
	if l.n > l.max {
		l.over = true
		return 0, fmt.Errorf("larger than %d bytes", l.max)
	}
	return n, err
}

type tarStats struct {
	entries int
	bytes   int64
}

// sanitizeTar copies a tar stream entry by entry: regular files,
// directories, symlinks and hard links with relative names without ".."
// (hard link targets alike), and nothing under a symlink of the same
// archive (which could point anywhere). Anything else is an unsafeEntry.
func sanitizeTar(r io.Reader, w io.Writer, st *tarStats) error {
	tr, tw := tar.NewReader(r), tar.NewWriter(w)
	var g tarsafe.Guard
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return tw.Close()
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeSymlink, tar.TypeLink:
		default:
			return tarsafe.Error{Entry: h.Name, Why: fmt.Sprintf("entry type %q is not copied (files, directories and links only)", string(h.Typeflag))}
		}
		name, link, err := g.Check(h.Name, h.Typeflag == tar.TypeSymlink, h.Typeflag == tar.TypeLink, h.Linkname)
		if err != nil {
			return err
		}
		out := &tar.Header{Name: name, Linkname: link, Mode: h.Mode & 0o7777, Uid: h.Uid, Gid: h.Gid, Uname: h.Uname, Gname: h.Gname,
			ModTime: h.ModTime.Truncate(time.Second), Typeflag: h.Typeflag}
		switch h.Typeflag {
		case tar.TypeReg:
			out.Size = h.Size
		case tar.TypeDir:
			out.Name += "/"
		}
		if err := tw.WriteHeader(out); err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg {
			n, err := io.Copy(tw, tr)
			st.bytes += n
			if err != nil {
				return err
			}
		}
		st.entries++
	}
}
