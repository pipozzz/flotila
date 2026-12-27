package main

// flotila cp: files to and from a running instance of an app or a
// database, as a tar stream through the control plane (GET/PUT
// …/files). The local side is built and extracted here with archive/tar;
// what a container sends is extracted only inside the destination.

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pipozzz/flotila/internal/tarsafe"
	"golang.org/x/term"
)

// cpRemote is the container side of a copy.
type cpRemote struct {
	db      bool
	id      string // the API's ID
	service string
	alloc   string
	task    string // a sidecar of the service (-task)
	path    string
	dir     bool // the path ended with /: a directory
}

// parseCpRemote reads [db:]TARGET[:ALLOC]:/PATH, TARGET being
// project/environment/name[/service] (an app) or project/environment/name
// (a database). ok is false for a local path.
func parseCpRemote(s string) (cpRemote, bool, error) {
	var r cpRemote
	if s == "-" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") || !strings.Contains(s, ":") {
		return r, false, nil
	}
	if rest, ok := strings.CutPrefix(s, "db:"); ok {
		r.db, s = true, rest
	}
	i := strings.Index(s, ":/")
	if i < 0 {
		return r, false, fmt.Errorf("%s: the container path must be absolute (TARGET:/path)", s)
	}
	target, p := s[:i], s[i+1:]
	if t, alloc, ok := strings.Cut(target, ":"); ok {
		if len(alloc) < 8 {
			return r, false, fmt.Errorf("%s: an instance ID has at least 8 characters", alloc)
		}
		target, r.alloc = t, alloc
	}
	parts := strings.Split(strings.ReplaceAll(target, "--", "/"), "/")
	switch {
	case len(parts) == 1 && parts[0] != "":
		r.id = parts[0] // an old record: just the name
	case len(parts) == 3, len(parts) == 4 && !r.db:
		r.id = strings.Join(parts[:3], "--")
		if len(parts) == 4 {
			r.service = parts[3]
		}
	default:
		if r.db {
			return r, false, fmt.Errorf("%s: want db:project/environment/name:/path", target)
		}
		return r, false, fmt.Errorf("%s: want project/environment/app[/service]:/path", target)
	}
	for _, x := range parts {
		if x == "" {
			return r, false, fmt.Errorf("%s: an empty name", target)
		}
	}
	r.path, r.dir = path.Clean(p), strings.HasSuffix(p, "/")
	return r, true, nil
}

func (r cpRemote) url(rest string, extra url.Values) string {
	base := "/api/apps/"
	if r.db {
		base = "/api/addons/"
	}
	q := url.Values{"path": {r.path}}
	if r.service != "" {
		q.Set("service", r.service)
	}
	if r.alloc != "" {
		q.Set("alloc", r.alloc)
	}
	if r.task != "" && !r.db {
		q.Set("task", r.task)
	}
	for k, v := range extra {
		q[k] = v
	}
	return base + url.PathEscape(r.id) + "/files" + rest + "?" + q.Encode()
}

// parseSize reads 1G, 500M, 64K or bytes.
func parseSize(s string) (int64, error) {
	s = strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(s), "B"))
	mult := int64(1)
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'K':
			mult = 1 << 10
		case 'M':
			mult = 1 << 20
		case 'G':
			mult = 1 << 30
		case 'T':
			mult = 1 << 40
		}
		if mult > 1 {
			s = s[:n-1]
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("a size like 1G, 500M or 4096")
	}
	return n * mult, nil
}

func cmdCp(args []string) error {
	fs := flag.NewFlagSet("cp", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, "usage:"+devUsage) }
	maxS := fs.String("max", "1G", "the largest copy (1G, 500M...)")
	quiet := fs.Bool("q", false, "no progress line")
	task := fs.String("task", "", "a sidecar of the app's service (default: the app's own task)")
	sf := addSessionFlags(fs)
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: flotila cp SRC DST, one of them [db:]project/environment/name[/service][:instance]:/path")
	}
	max, err := parseSize(*maxS)
	if err != nil {
		return fmt.Errorf("-max: %w", err)
	}
	src, srcRemote, err := parseCpRemote(pos[0])
	if err != nil {
		return err
	}
	dst, dstRemote, err := parseCpRemote(pos[1])
	if err != nil {
		return err
	}
	src.task, dst.task = *task, *task
	if srcRemote == dstRemote {
		return errors.New("cp: one side is a container (TARGET:/path), the other a local path or -")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	remote := dst
	if srcRemote {
		remote = src
	}
	kind := "apps"
	if remote.db {
		kind = "addons"
	}
	if err := c.sessionReady(kind, remote.id, sf); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	p := newProgress(*quiet)
	if srcRemote {
		return c.cpDownload(ctx, src, pos[1], max, p)
	}
	return c.cpUpload(ctx, pos[0], dst, max, p)
}

// progress prints a line on stderr while bytes flow (when it is a
// terminal).
type progress struct {
	on    bool
	n     atomic.Int64
	total int64
	done  chan struct{}
}

func newProgress(quiet bool) *progress {
	return &progress{on: !quiet && term.IsTerminal(int(os.Stderr.Fd())), done: make(chan struct{})}
}

func (p *progress) start(verb string) {
	if !p.on {
		return
	}
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-p.done:
				return
			case <-t.C:
				line := fmt.Sprintf("%s %s", verb, cpBytes(p.n.Load()))
				if p.total > 0 {
					line += " of about " + cpBytes(p.total)
				}
				fmt.Fprintf(os.Stderr, "\r%s\x1b[K", line)
			}
		}
	}()
}

func (p *progress) stop() {
	select {
	case <-p.done:
	default:
		close(p.done)
		if p.on {
			fmt.Fprint(os.Stderr, "\r\x1b[K")
		}
	}
}

type countReader struct {
	r io.Reader
	p *progress
}

func (c countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.p.n.Add(int64(n))
	return n, err
}

func cpBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// send makes a request without the client's overall timeout (a copy
// takes as long as it takes).
func (c *client) send(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	authorize(req.Header, c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-tar")
	}
	resp, err := (&http.Client{Transport: c.http.Transport}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("%s (HTTP %d)", apiError(b), resp.StatusCode)
	}
	return resp, nil
}

type cpStat struct {
	Exists bool   `json:"exists"`
	Type   string `json:"type"`
	Size   int64  `json:"size"`
}

func (c *client) cpStat(r cpRemote) (cpStat, error) {
	var st cpStat
	err := c.getJSON(r.url("/stat", nil), &st)
	return st, err
}

// cpDownload: the container's path into local (a directory it goes
// into, a new name, or - for the tar stream on stdout).
func (c *client) cpDownload(ctx context.Context, r cpRemote, local string, max int64, p *progress) error {
	resp, err := c.send(ctx, "GET", r.url("", url.Values{"max": {strconv.FormatInt(max, 10)}}), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	p.total, _ = strconv.ParseInt(resp.Header.Get("X-Flotila-Size"), 10, 64)
	p.start("Downloading")
	defer p.stop()
	body := countReader{resp.Body, p}
	trailerErr := func(err error) error {
		io.Copy(io.Discard, resp.Body) // the trailer comes after the body
		if m := resp.Trailer.Get("X-Flotila-Error"); m != "" {
			return errors.New(m)
		}
		return err
	}
	if local == "-" {
		if _, err := io.Copy(os.Stdout, body); err != nil {
			return trailerErr(err)
		}
		return trailerErr(nil)
	}
	_, base := path.Split(r.path)
	if r.path == "/" {
		base = "."
	}
	root := local
	if fi, err := os.Stat(local); err == nil && fi.IsDir() && base != "." {
		root = filepath.Join(local, base)
	}
	n, files, err := extractTar(body, base, root)
	if err != nil {
		return trailerErr(err)
	}
	if err := trailerErr(nil); err != nil {
		return err
	}
	p.stop()
	fmt.Fprintf(os.Stderr, "Copied %s (%d entries, %s) to %s\n", r.path, files, cpBytes(n), root)
	return nil
}

// extractTar writes the entries of the stream named top or top/... into
// root (top itself becomes root). Nothing outside root is written:
// absolute names, "..", names through a symlink of the archive and
// entries not under top are refused, and everything below root is
// written through an os.Root, which refuses to follow any symlink out of
// it (one of the archive's under another spelling on a case-insensitive
// file system, or one that was there before).
func extractTar(r io.Reader, top, root string) (int64, int, error) {
	tr := tar.NewReader(r)
	var g tarsafe.Guard
	var n int64
	files := 0
	type dirTime struct {
		rel string // "." is root itself
		t   time.Time
	}
	var dirs []dirTime
	var dir *os.Root // root, opened when the first entry below it comes
	defer func() {
		if dir != nil {
			dir.Close()
		}
	}()
	openDir := func() error {
		if dir != nil {
			return nil
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return err
		}
		d, err := os.OpenRoot(root)
		dir = d
		return err
	}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, files, err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name, link, err := g.Check(h.Name, h.Typeflag == tar.TypeSymlink, h.Typeflag == tar.TypeLink, h.Linkname)
		if err != nil {
			return n, files, err
		}
		rel, ok := underTop(name, top)
		if !ok {
			return n, files, fmt.Errorf("entry %q is not under %s", h.Name, top)
		}
		mode := os.FileMode(h.Mode) & 0o777
		if rel == "." {
			// top itself: root, the path the user named.
			switch h.Typeflag {
			case tar.TypeDir:
				if err := os.MkdirAll(root, 0o755); err != nil {
					return n, files, err
				}
				os.Chmod(root, mode|0o700) // keep it writable for what follows
				dirs = append(dirs, dirTime{".", h.ModTime})
			case tar.TypeReg:
				if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
					return n, files, err
				}
				removeLink(root)
				f, err := os.OpenFile(root, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
				if err != nil {
					return n, files, err
				}
				w, err := io.Copy(f, tr)
				n += w
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				if err != nil {
					return n, files, err
				}
				os.Chmod(root, mode)
				os.Chtimes(root, h.ModTime, h.ModTime)
			case tar.TypeSymlink:
				if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
					return n, files, err
				}
				os.Remove(root)
				if err := os.Symlink(link, root); err != nil {
					return n, files, err
				}
			case tar.TypeLink:
				return n, files, fmt.Errorf("entry %q: a hard link as the copied path itself", h.Name)
			default:
				fmt.Fprintf(os.Stderr, "skipped %s: not a file, directory or link\n", h.Name)
				continue
			}
			files++
			continue
		}
		if err := openDir(); err != nil {
			return n, files, err
		}
		dst := filepath.FromSlash(rel)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := dir.MkdirAll(dst, 0o755); err != nil {
				return n, files, err
			}
			dir.Chmod(dst, mode|0o700) // keep it writable for what follows
			dirs = append(dirs, dirTime{dst, h.ModTime})
		case tar.TypeReg:
			if err := dir.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return n, files, err
			}
			if fi, err := dir.Lstat(dst); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				dir.Remove(dst) // write a file, not through a link
			}
			f, err := dir.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return n, files, err
			}
			w, err := io.Copy(f, tr)
			n += w
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return n, files, err
			}
			dir.Chmod(dst, mode)
			dir.Chtimes(dst, h.ModTime, h.ModTime)
		case tar.TypeSymlink:
			if err := dir.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return n, files, err
			}
			dir.Remove(dst)
			if err := dir.Symlink(link, dst); err != nil {
				return n, files, err
			}
		case tar.TypeLink:
			lrel, ok := underTop(link, top)
			if !ok || lrel == "." {
				return n, files, fmt.Errorf("entry %q: a hard link to %s outside %s", h.Name, link, top)
			}
			dir.Remove(dst)
			if err := dir.Link(filepath.FromSlash(lrel), dst); err != nil {
				return n, files, err
			}
		default:
			fmt.Fprintf(os.Stderr, "skipped %s: not a file, directory or link\n", h.Name)
			continue
		}
		files++
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if dirs[i].rel == "." {
			os.Chtimes(root, dirs[i].t, dirs[i].t)
		} else if dir != nil {
			dir.Chtimes(dirs[i].rel, dirs[i].t, dirs[i].t)
		}
	}
	return n, files, nil
}

// underTop is name relative to top ("." for top itself).
func underTop(name, top string) (string, bool) {
	if top == "." {
		return name, true
	}
	if name == top {
		return ".", true
	}
	rest, ok := strings.CutPrefix(name, top+"/")
	return rest, ok
}

// removeLink removes a symlink at p so a file is not written through it.
func removeLink(p string) {
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		os.Remove(p)
	}
}

// cpUpload: local (a file, a directory, or - for a tar stream on stdin)
// into the container: into the remote directory when it is one (or the
// path ends with /), else under the remote path's name.
func (c *client) cpUpload(ctx context.Context, local string, r cpRemote, max int64, p *progress) error {
	q := url.Values{"max": {strconv.FormatInt(max, 10)}}
	var body io.Reader
	dest := r.path
	if local == "-" {
		body = os.Stdin
	} else {
		fi, err := os.Lstat(local)
		if err != nil {
			return err
		}
		size, err := localSize(local)
		if err != nil {
			return err
		}
		if size > max {
			return fmt.Errorf("%s is %s, larger than -max %s", local, cpBytes(size), cpBytes(max))
		}
		p.total = size
		name := filepath.Base(filepath.Clean(local))
		st, err := c.cpStat(r)
		if err != nil {
			return err
		}
		switch {
		case st.Exists && st.Type == "dir", r.dir: // into it (created when missing)
			dest = path.Join(r.path, name)
		case st.Exists && fi.IsDir():
			return fmt.Errorf("%s is a file in the container; a directory cannot replace it", r.path)
		default: // a new name, or a file to replace: into the parent under that name
			name = path.Base(r.path)
			r.path = path.Dir(r.path)
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(writeTar(pw, local, name)) }()
		body = pr
	}
	p.start("Uploading")
	defer p.stop()
	resp, err := c.send(ctx, "PUT", r.url("", q), countReader{body, p})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct {
		Entries int   `json:"entries"`
		Bytes   int64 `json:"bytes"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	p.stop()
	fmt.Fprintf(os.Stderr, "Copied %s (%d entries, %s) to %s\n", local, out.Entries, cpBytes(out.Bytes), dest)
	return nil
}

// localSize is the size of the regular files at p.
func localSize(p string) (int64, error) {
	var n int64
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			n += fi.Size()
		}
		return nil
	})
	return n, err
}

// writeTar writes local (a file or a directory, symlinks as links) as a
// tar stream whose top entry is name. Owners are not sent: what lands in
// the container belongs to the user tar runs as there.
func writeTar(w io.Writer, local, name string) error {
	tw := tar.NewWriter(w)
	local = filepath.Clean(local)
	err := filepath.WalkDir(local, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(local, p)
		if err != nil {
			return err
		}
		entry := name
		if rel != "." {
			entry = name + "/" + filepath.ToSlash(rel)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		if fi.Mode()&os.ModeSymlink != 0 {
			if link, err = os.Readlink(p); err != nil {
				return err
			}
		} else if !fi.Mode().IsRegular() && !fi.IsDir() {
			fmt.Fprintf(os.Stderr, "skipped %s: not a file, directory or link\n", p)
			return nil
		}
		h, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return err
		}
		h.Name, h.Uid, h.Gid, h.Uname, h.Gname = entry, 0, 0, "", ""
		h.ModTime = h.ModTime.Truncate(time.Second)
		h.AccessTime, h.ChangeTime, h.Format = time.Time{}, time.Time{}, tar.FormatUnknown
		if fi.IsDir() {
			h.Name += "/"
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			f.Close()
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return tw.Close()
}
