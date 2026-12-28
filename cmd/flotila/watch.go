package main

// flotila deploy -dir DIR -watch (#846): poll the files an upload of DIR
// would take (their sizes, modification times and modes, no new
// dependency), wait until they have been quiet for -debounce, then upload,
// build and deploy them in one round, printed as one line. Rounds never
// overlap: what changes during one is picked up after it as a single new
// round, so the newest state wins and states in between are skipped.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
)

// watchOpts are -watch's settings.
type watchOpts struct {
	debounce    time.Duration // quiet time before a round
	onceHealthy bool          // exit after the first healthy deploy
	interval    time.Duration // how often the directory is looked at
}

// snapshotDir fingerprints what an upload of dir would take: the same
// file list as packDir (git's view, the ignore files, no .git) with each
// file's size, modification time and mode. It returns the number of files.
func snapshotDir(dir string) (string, int, error) {
	files, err := uploadFiles(dir)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n := 0
	for _, rel := range files {
		fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil || (!fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0) {
			continue // deleted (still tracked), or not something packDir sends
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00%o\n", rel, fi.Size(), fi.ModTime().UnixNano(), fi.Mode())
		n++
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// debouncer decides when a round starts: once the fingerprint differs
// from the one the last round uploaded and has not changed for wait.
type debouncer struct {
	wait  time.Duration
	done  string    // the fingerprint the last round started from
	seen  string    // the newest fingerprint observed
	since time.Time // when seen was first observed
}

// observe records a look at the directory and says whether a round
// should start now.
func (d *debouncer) observe(fp string, now time.Time) bool {
	if fp != d.seen {
		d.seen, d.since = fp, now
	}
	return d.seen != d.done && now.Sub(d.since) >= d.wait
}

// started marks fp as uploaded: it starts no round again.
func (d *debouncer) started(fp string) { d.done = fp }

// watchFatal is an error that ends watching (the server refused the
// upload for a reason another change does not fix).
type watchFatal struct{ err error }

func (e watchFatal) Error() string { return e.err.Error() }
func (e watchFatal) Unwrap() error { return e.err }

// fatalUpload: whether an upload's HTTP status ends watching. Freezes
// (423) and a source too big (413, fixed by an ignore file) wait for the
// next change, rate limits (429), timeouts (408), server errors and no
// answer are retried (retryUpload); other refusals (403 protected
// environment or role, 404, 409 not an uploadable app) and a change held
// for approval (202: each save would ask again) end it.
func fatalUpload(code int) bool {
	switch code {
	case 408, 413, 423, 429:
		return false
	}
	return code == 202 || (code >= 400 && code < 500)
}

// retryUpload: whether an upload that failed with this status is tried
// again (after uploadRetry) without a new change.
func retryUpload(code int) bool {
	return code == 0 || code == 408 || code == 429 || code >= 500
}

// uploadRetry is the wait before an upload is tried again.
var uploadRetry = 10 * time.Second

// uploadErr is an upload that failed but does not end watching.
type uploadErr struct {
	code int
	err  error
}

func (e uploadErr) Error() string { return e.err.Error() }
func (e uploadErr) Unwrap() error { return e.err }

// watchCheck refuses -watch for an app it cannot serve: an image app, or
// one in a protected environment (every save would wait for approvals).
func (c *client) watchCheck(id string) error {
	var cur struct {
		App struct {
			Project     string          `json:"project"`
			Environment string          `json:"environment"`
			Source      json.RawMessage `json:"source"`
		} `json:"app"`
	}
	if err := c.getJSON(appPath(id), &cur); err != nil {
		return err
	}
	if len(cur.App.Source) == 0 || string(cur.App.Source) == "null" {
		return errors.New("-watch builds with a git app's builder; an image app deploys -image IMAGE")
	}
	if cur.App.Project == "" {
		return nil
	}
	var p struct {
		Protected []struct {
			Environment string `json:"environment"`
		} `json:"protected"`
	}
	if err := c.getJSON("/api/projects/"+url.PathEscape(cur.App.Project), &p); err != nil {
		return err
	}
	for _, pe := range p.Protected {
		if pe.Environment == cur.App.Environment {
			return fmt.Errorf("environment %s of %s is protected: its changes wait for approvals, so -watch does not deploy there (use an unprotected environment, or flotila deploy -dir once as its admin)", cur.App.Environment, cur.App.Project)
		}
	}
	return nil
}

// watchDeploy runs -watch until Ctrl-C (after the running round; a second
// one quits at once), a fatal refusal, or with onceHealthy the first
// healthy deploy.
func (c *client) watchDeploy(id, dir string, o watchOpts) error {
	if o.interval <= 0 {
		o.interval = 500 * time.Millisecond
	}
	if err := c.watchCheck(id); err != nil {
		return err
	}
	fp, _, err := snapshotDir(dir)
	if err != nil {
		return err
	}
	var stopping, inRound atomic.Bool
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer func() { signal.Stop(sig); close(sig) }()
	go func() {
		for range sig {
			if !inRound.Load() { // idle: the loop ends at its next look
				stopping.Store(true)
				continue
			}
			if stopping.Swap(true) {
				os.Exit(130)
			}
			fmt.Fprintln(os.Stderr, "\nStopping after this round (Ctrl-C again to quit now)…")
		}
	}()
	// The first round starts at once (its quiet time has passed).
	d := &debouncer{wait: o.debounce, seen: fp}
	fmt.Fprintf(os.Stderr, "Watching %s for changes (Ctrl-C to stop)…\n", dir)
	for round, warned := 0, false; ; {
		if stopping.Load() {
			return nil
		}
		fp, _, err := snapshotDir(dir)
		if err != nil {
			if !warned { // e.g. the directory in the middle of a checkout
				fmt.Fprintln(os.Stderr, "Cannot read the directory:", err)
				warned = true
			}
			time.Sleep(o.interval)
			continue
		}
		warned = false
		if !d.observe(fp, time.Now()) {
			time.Sleep(o.interval)
			continue
		}
		inRound.Store(true)
		if stopping.Load() { // Ctrl-C while the directory was read
			return nil
		}
		d.started(fp)
		round++
		healthy, err := c.watchRound(os.Stdout, id, dir, round)
		inRound.Store(false)
		if err != nil {
			var fe watchFatal
			if errors.As(err, &fe) {
				return fe.err
			}
			fmt.Fprintln(os.Stderr, err)
			var ue uploadErr
			if errors.As(err, &ue) && retryUpload(ue.code) && !stopping.Load() {
				fmt.Fprintf(os.Stderr, "Trying again in %s…\n", uploadRetry)
				d.started("") // the same state is uploaded again
				for t := time.Now(); time.Since(t) < uploadRetry && !stopping.Load(); {
					time.Sleep(o.interval)
				}
				continue
			}
		}
		if healthy && o.onceHealthy {
			return nil
		}
		if !stopping.Load() {
			fmt.Fprintln(os.Stderr, "Watching for changes…")
		}
	}
}

// watchRound uploads dir, waits for its build and deployment and prints
// the round as one line on w. It reports whether the deploy is healthy;
// a watchFatal error ends watching, others are printed and watching goes
// on.
func (c *client) watchRound(w io.Writer, id, dir string, round int) (bool, error) {
	start := time.Now()
	took := func() string { return time.Since(start).Round(time.Second).String() }
	fmt.Fprintf(w, "%s #%d: ", start.Format("15:04:05"), round)
	data, n, err := packDir(dir)
	if err != nil {
		fmt.Fprintln(w, "not uploaded")
		return false, err
	}
	before := c.jobVersion(id)
	out, code, err := c.do("POST", appPath(id, "/source"), data)
	if err != nil {
		fmt.Fprintln(w, "upload refused")
		if fatalUpload(code) {
			return false, watchFatal{err}
		}
		return false, uploadErr{code, err}
	}
	var r struct {
		BuildID string `json:"build_id"`
	}
	json.Unmarshal(out, &r)
	if r.BuildID == "" {
		fmt.Fprintln(w, "uploaded, no build started")
		return false, watchFatal{errors.New("the server started no build for the upload")}
	}
	fmt.Fprintf(w, "%d files (%.1f MiB) → build %s ", n, float64(len(data))/(1<<20), r.BuildID)
	tick := func() { fmt.Fprint(w, ".") }
	if err := c.pollBuild(id, r.BuildID, tick, func(why string) { fmt.Fprintf(w, "\n%s\n", why) }); err != nil {
		fmt.Fprintf(w, " failed (%s)\n", took())
		return false, err
	}
	fmt.Fprint(w, " built → rollout ")
	msg, err := c.pollDeployment(id, before, tick, func(why string) { fmt.Fprintf(w, "\n%s\n", why) })
	if err != nil {
		fmt.Fprintf(w, " failed (%s)\n", took())
		return false, err
	}
	fmt.Fprintf(w, " %s (%s)\n", msg, took())
	return true, nil
}

// flagSet: whether a flag was given on the command line.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}
