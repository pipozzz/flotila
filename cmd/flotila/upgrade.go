package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pipozzz/flotila/internal/server"
)

// CLI self-update (#831): flotila upgrade (alias self-update) installs the
// release the control plane asks for (GET /api/system "cli"), -version V
// or -latest from the GitHub releases. The release's tarball for this
// OS/architecture is checked against its SHA256SUMS before anything is
// written next to the binary; the new binary must answer `version` with
// the expected release, then it replaces the running one by a rename in
// the same directory (atomic on Unix). Downloads go only to GitHub over
// HTTPS (or to -base-url, for tests and mirrors) and are size-limited.
//
// Every other command says at most once a day on stderr when this CLI is
// older than the control plane's minor (a stamp in the user's cache
// directory; FLOTILA_NO_UPDATE_CHECK=1 turns it off).

const (
	upgradeReleases = "https://github.com/pipozzz/flotila/releases"
	upgradeMaxSums  = 64 << 10  // SHA256SUMS
	upgradeMaxTar   = 256 << 20 // the release tarball
	upgradeMaxBin   = 512 << 20 // the binary inside it
	upgradeTimeout  = 10 * time.Minute
	upgradeRunCheck = 30 * time.Second // the new binary's `version`
	updateNoticeAge = 24 * time.Hour
)

// upgradeHosts: where release downloads may go (GitHub redirects asset
// downloads to its object storage).
var upgradeHosts = []string{"github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"}

var upgradeVersionPat = regexp.MustCompile(`^v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}(-[0-9A-Za-z.]{1,32})?$`)

// cmdUpgrade: flotila upgrade [-check] [-version V | -latest] [-force].
func cmdUpgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	check := fs.Bool("check", false, "only report which release would be installed; exit 1 when it differs from this CLI")
	version := fs.String("version", "", "install this release (e.g. v0.55.0) instead of the control plane's")
	latest := fs.Bool("latest", false, "install the newest GitHub release instead of the control plane's")
	force := fs.Bool("force", false, "also when it is this CLI's release or older than it")
	baseURL := fs.String("base-url", "", "releases address of a mirror over https (http only on loopback; default "+upgradeReleases+"); assets at BASE/download/vX.Y.Z/")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 || (*version != "" && *latest) {
		return errors.New("usage: flotila upgrade [-check] [-version V | -latest] [-force]")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return fmt.Errorf("upgrade: releases have no %s build; download one by hand", runtime.GOOS)
	}
	u, err := newUpgrader(*baseURL)
	if err != nil {
		return err
	}
	// Ctrl-C cancels the context, so the temporary files are removed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, upgradeTimeout)
	defer cancel()

	target, from := "", ""
	switch {
	case *version != "":
		target, from = normVersion(*version), "asked for"
		if !upgradeVersionPat.MatchString(target) {
			return fmt.Errorf("upgrade: %q is not a release version (vX.Y.Z)", *version)
		}
	case *latest:
		if target, err = u.latest(ctx); err != nil {
			return err
		}
		from = "latest release"
	default:
		c, err := newClient()
		if err != nil {
			return fmt.Errorf("%w (or use -latest / -version V)", err)
		}
		var sys struct {
			Version string `json:"version"`
			CLI     *struct {
				Recommended string `json:"recommended"`
			} `json:"cli"`
		}
		if err := c.getJSON("/api/system", &sys); err != nil {
			return err
		}
		if sys.CLI != nil {
			target = sys.CLI.Recommended
		} else if !strings.Contains(sys.Version, "-") && upgradeVersionPat.MatchString(sys.Version) {
			target = sys.Version // a control plane from before #831 (pre-releases answer no "cli")
		}
		if !upgradeVersionPat.MatchString(target) {
			return fmt.Errorf("upgrade: the control plane runs %q, not a release; use -latest or -version V", sys.Version)
		}
		from = "the control plane's"
	}

	cur := server.Version
	fmt.Printf("flotila CLI     %s\n", cur)
	fmt.Printf("target          %s (%s)\n", target, from)
	same := cur == target
	older := upgradeVersionPat.MatchString(cur) && versionOlder(target, cur)
	if *check {
		switch {
		case same:
			fmt.Println("Up to date.")
			return nil
		case older:
			fmt.Println("This CLI is newer than the target; flotila upgrade -force would install the older one.")
		default:
			fmt.Println("Run flotila upgrade to install it.")
		}
		return exitCode(1)
	}
	if (same || older) && !*force {
		if same {
			fmt.Println("Up to date.")
		} else {
			fmt.Println("This CLI is newer than the target; nothing to do (-force installs it anyway).")
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("upgrade: where is this binary: %w", err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return fmt.Errorf("upgrade: where is this binary: %w", err)
	}
	if err := u.install(ctx, target, runtime.GOOS, runtime.GOARCH, exe, os.Stdout); err != nil {
		return err
	}
	fmt.Printf("Installed flotila %s at %s.\n", target, exe)
	return nil
}

// upgrader downloads releases from base (GitHub's releases page or a
// mirror given with -base-url).
type upgrader struct {
	base   *url.URL
	custom bool // -base-url: its host (and scheme) allowed besides GitHub's
	http   *http.Client
}

func newUpgrader(base string) (*upgrader, error) {
	u := &upgrader{custom: base != ""}
	if base == "" {
		base = upgradeReleases
	}
	b, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || (b.Scheme != "https" && b.Scheme != "http") || b.Host == "" || b.User != nil {
		return nil, fmt.Errorf("upgrade: -base-url %q: an http(s) address", base)
	}
	if b.Scheme == "http" && !isLoopbackHost(b.Hostname()) {
		return nil, fmt.Errorf("upgrade: -base-url %q: https (plain http only on localhost)", base)
	}
	u.base = b
	if !u.custom && !u.allowed(b) {
		return nil, fmt.Errorf("upgrade: %s is not GitHub", base)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	u.http = &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if !u.allowed(req.URL) {
			return fmt.Errorf("redirected to %s://%s, which is not GitHub", req.URL.Scheme, req.URL.Host)
		}
		return nil
	}}
	return u, nil
}

// allowed: an address downloads may come from: GitHub over HTTPS, or the
// mirror given with -base-url (its scheme and host).
func (u *upgrader) allowed(a *url.URL) bool {
	if a.User != nil {
		return false
	}
	if u.custom && a.Scheme == u.base.Scheme && strings.EqualFold(a.Host, u.base.Host) {
		return true
	}
	return a.Scheme == "https" && a.Port() == "" && slices.Contains(upgradeHosts, strings.ToLower(a.Hostname()))
}

// latest: the newest release's tag from the redirect of BASE/latest
// (no API call, so no rate limit).
func (u *upgrader) latest(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u.base.String()+"/latest", nil)
	if err != nil {
		return "", err
	}
	c := *u.http
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("upgrade: newest release: %w", err)
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode < 300 || resp.StatusCode >= 400 || loc == "" {
		return "", fmt.Errorf("upgrade: newest release: %s answered %s without a redirect to it", u.base.Host, resp.Status)
	}
	l, err := url.Parse(loc)
	if err != nil {
		return "", fmt.Errorf("upgrade: newest release: %w", err)
	}
	v := path.Base(l.Path)
	if !upgradeVersionPat.MatchString(v) {
		return "", fmt.Errorf("upgrade: newest release: %q is not a release version", v)
	}
	return v, nil
}

// get downloads BASE/download/<version>/<name> into w, at most max bytes.
func (u *upgrader) get(ctx context.Context, version, name string, w io.Writer, max int64) error {
	a := u.base.String() + "/download/" + url.PathEscape(version) + "/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, "GET", a, nil)
	if err != nil {
		return err
	}
	resp, err := u.http.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return fmt.Errorf("download %s: release %s has no such file", name, version)
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("download %s: %s", name, resp.Status)
	}
	if resp.ContentLength > max {
		return fmt.Errorf("download %s: %d bytes, more than %d", name, resp.ContentLength, max)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	if n > max {
		return fmt.Errorf("download %s: more than %d bytes", name, max)
	}
	return nil
}

// install downloads release version for goos/goarch, checks it and puts
// it in place of exe. exe is untouched unless every step succeeded.
func (u *upgrader) install(ctx context.Context, version, goos, goarch, exe string, out io.Writer) error {
	asset := fmt.Sprintf("flotila_%s_%s_%s.tar.gz", strings.TrimPrefix(version, "v"), goos, goarch)
	fmt.Fprintf(out, "Downloading %s\n", asset)
	var sums bytes.Buffer
	if err := u.get(ctx, version, "SHA256SUMS", &sums, upgradeMaxSums); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	want, err := sumFor(sums.Bytes(), asset)
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	tgz, err := os.CreateTemp("", "flotila-upgrade-*.tar.gz")
	if err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	defer os.Remove(tgz.Name())
	defer tgz.Close()
	h := sha256.New()
	if err := u.get(ctx, version, asset, io.MultiWriter(tgz, h), upgradeMaxTar); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if got := h.Sum(nil); !bytes.Equal(got, want) {
		return fmt.Errorf("upgrade: checksum mismatch for %s: SHA256SUMS says %x, the download is %x; nothing was changed", asset, want, got)
	}
	fmt.Fprintln(out, "Checksum verified (SHA256SUMS)")
	if _, err := tgz.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}

	// The new binary goes next to the old one, so the rename is atomic.
	dir := filepath.Dir(exe)
	mode := os.FileMode(0o755)
	if st, err := os.Stat(exe); err == nil {
		mode = st.Mode().Perm() | 0o500
	}
	tmp, err := os.CreateTemp(dir, ".flotila-upgrade-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("upgrade: cannot write to %s: run it as the directory's owner (sudo flotila upgrade), or reinstall with the install script", dir)
		}
		return fmt.Errorf("upgrade: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err := extractBinary(tgz, tmp); err != nil {
		return fmt.Errorf("upgrade: %s: %w", asset, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if err := checkNewBinary(ctx, tmp.Name(), version); err != nil {
		return fmt.Errorf("upgrade: the downloaded binary does not run here: %w; nothing was changed", err)
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		return fmt.Errorf("upgrade: replace %s: %w", exe, err)
	}
	keep = true
	return nil
}

// sumFor finds name's SHA-256 in a sha256sum listing ("<hex>  name" or
// "<hex> *name").
func sumFor(sums []byte, name string) ([]byte, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 2 || strings.TrimPrefix(f[1], "*") != name {
			continue
		}
		b, err := hex.DecodeString(f[0])
		if err != nil || len(b) != sha256.Size {
			return nil, fmt.Errorf("SHA256SUMS: a malformed line for %s", name)
		}
		return b, nil
	}
	return nil, fmt.Errorf("%s is not listed in the release's SHA256SUMS (no build for this OS/architecture?)", name)
}

// extractBinary copies the regular file "flotila" of a release tarball
// into w (at most upgradeMaxBin bytes).
func extractBinary(r io.Reader, w io.Writer) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			return errors.New("no flotila binary in it")
		}
		if err != nil {
			return err
		}
		if path.Clean(strings.TrimPrefix(hd.Name, "./")) != "flotila" {
			continue
		}
		if hd.Typeflag != tar.TypeReg {
			return errors.New("flotila in it is not a regular file")
		}
		if hd.Size > upgradeMaxBin {
			return fmt.Errorf("flotila in it is %d bytes, more than %d", hd.Size, upgradeMaxBin)
		}
		n, err := io.Copy(w, io.LimitReader(tr, upgradeMaxBin+1))
		if err != nil {
			return err
		}
		if n > upgradeMaxBin {
			return fmt.Errorf("flotila in it is more than %d bytes", upgradeMaxBin)
		}
		return nil
	}
}

// checkNewBinary runs `bin version` without the user's sign-in (so it
// asks no server) and expects it to print version.
func checkNewBinary(ctx context.Context, bin, version string) error {
	ctx, cancel := context.WithTimeout(ctx, upgradeRunCheck)
	defer cancel()
	cfg, err := os.MkdirTemp("", "flotila-upgrade-cfg-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cfg)
	cmd := exec.CommandContext(ctx, bin, "version")
	cmd.WaitDelay = 5 * time.Second // a child holding the output open
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "FLOTILA_URL", "FLOTILA_TOKEN", "FLOTILA_OIDC", "FLOTILA_CONFIG":
			continue
		}
		cmd.Env = append(cmd.Env, e)
	}
	cmd.Env = append(cmd.Env, "FLOTILA_CONFIG="+filepath.Join(cfg, "config.json"), "FLOTILA_NO_ANNOUNCEMENTS=1", "FLOTILA_NO_UPDATE_CHECK=1")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("`version`: %w", err)
	}
	if !slices.Contains(strings.Fields(buf.String()), version) {
		return fmt.Errorf("`version` does not print %s", version)
	}
	return nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func normVersion(v string) string {
	if v != "" && v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

// versionOlder: a is an older release than b (vX.Y.Z[-pre]; a pre-release
// is older than its release).
func versionOlder(a, b string) bool {
	pa, preA, _ := strings.Cut(strings.TrimPrefix(a, "v"), "-")
	pb, preB, _ := strings.Cut(strings.TrimPrefix(b, "v"), "-")
	na, nb := strings.Split(pa, "."), strings.Split(pb, ".")
	for i := 0; i < 3 && i < len(na) && i < len(nb); i++ {
		x, _ := strconv.Atoi(na[i])
		y, _ := strconv.Atoi(nb[i])
		if x != y {
			return x < y
		}
	}
	if preA == "" || preB == "" {
		return preA != "" && preB == ""
	}
	return preA < preB // rc.1 < rc.2 (lexical: enough for our tags)
}

// updateNoticeSkip: commands that print no update notice.
var updateNoticeSkip = []string{"login", "logout", "completion", "__complete", "help", "version", "upgrade", "self-update"}

// updateNoticeOn: false in tests (no stamp files in the user's cache).
var updateNoticeOn = true

// maybeUpdateNotice prints, at most once a day per server, that this CLI
// is older than the control plane's minor; it never fails the command.
func maybeUpdateNotice(cmd string) {
	if !updateNoticeOn || slices.Contains(updateNoticeSkip, cmd) || os.Getenv("FLOTILA_NO_UPDATE_CHECK") != "" || !upgradeVersionPat.MatchString(server.Version) {
		return
	}
	cfg := loadConfig()
	base, token := os.Getenv("FLOTILA_URL"), os.Getenv("FLOTILA_TOKEN")
	if base == "" {
		base = cfg.URL
		if token == "" {
			token = cfg.Token
		}
	}
	if base == "" || token == "" {
		return
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return
	}
	sum := sha256.Sum256([]byte(base))
	stamp := filepath.Join(dir, "flotila", "update-check-"+hex.EncodeToString(sum[:8]))
	var st struct {
		Checked time.Time `json:"checked"`
	}
	if b, err := os.ReadFile(stamp); err == nil {
		json.Unmarshal(b, &st)
	}
	now := time.Now()
	if now.Sub(st.Checked) < updateNoticeAge && !st.Checked.After(now) {
		return
	}
	st.Checked = now
	if b, err := json.Marshal(st); err == nil && os.MkdirAll(filepath.Dir(stamp), 0o700) == nil {
		os.WriteFile(stamp, b, 0o600)
	}
	c := newClientFrom(base, token)
	c.http.Timeout = 3 * time.Second
	var sys struct {
		CLI *struct {
			Min         string `json:"min"`
			Recommended string `json:"recommended"`
		} `json:"cli"`
	}
	if c.getJSON("/api/system", &sys) != nil || sys.CLI == nil {
		return
	}
	if msg := updateNotice(server.Version, sys.CLI.Min, sys.CLI.Recommended); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
	}
}

// updateNotice: the line printed when cur is older than min ("" when not).
func updateNotice(cur, min, rec string) string {
	if !upgradeVersionPat.MatchString(min) || !upgradeVersionPat.MatchString(rec) || !versionOlder(cur, min) {
		return ""
	}
	return fmt.Sprintf("flotila: this CLI is %s, the control plane runs %s: run `flotila upgrade` (FLOTILA_NO_UPDATE_CHECK=1 hides this)", cur, rec)
}
