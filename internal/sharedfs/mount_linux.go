package sharedfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// JuiceFS mounts volumes with the juicefs binary.
type JuiceFS struct {
	Binary  string // absolute path
	HostDir string // the plugin's directory on the host
	RunDir  string // roles of the mounts; gone after a reboot, as they are
	LogFile string
	Cache   string // a directory per volume, removed a day after its last mount
	Meta    string // host:port of the way to the primary (Primary.Serve)
}

func (j *JuiceFS) line(path string) []string {
	b, _ := os.ReadFile("/proc/self/mountinfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 4 && f[4] == path {
			return f
		}
	}
	return nil
}
func (j *JuiceFS) Mounted(path string) bool { return j.line(path) != nil }

// InUse: its filesystem is mounted at another path below the plugin's
// directory (Bind).
func (j *JuiceFS) InUse(path string) bool {
	at := j.line(path)
	if at == nil {
		return false
	}
	b, _ := os.ReadFile("/proc/self/mountinfo")
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 4 && f[2] == at[2] && f[4] != path && strings.HasPrefix(f[4], j.HostDir+"/") {
			return true
		}
	}
	return false
}

func (j *JuiceFS) note(path, kind string) string {
	return filepath.Join(j.RunDir, kind+strings.ReplaceAll(strings.TrimPrefix(path, j.HostDir), "/", "_"))
}
func (j *JuiceFS) Role(path string) string {
	b, _ := os.ReadFile(j.note(path, "role"))
	return string(b)
}

// Staged: Nomad stages at <dir>/staging/<namespace>/<its ID>/<usage>; the
// volume is known from the mount's role (<volume>.<random>).
func (j *JuiceFS) Staged() map[string]string {
	m := map[string]string{}
	b, _ := os.ReadFile("/proc/self/mountinfo")
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) < 5 {
			continue
		}
		if rest, ok := strings.CutPrefix(f[4], j.HostDir+"/staging/"); ok {
			role := j.Role(f[4])
			switch v, _, ok := strings.Cut(role, "."); {
			case reader(role):
			case ok:
				m[v] = f[4]
			default:
				m["?"+rest] = f[4] // nobody's: Reconcile ends it
			}
		}
	}
	return m
}

func (j *JuiceFS) url(a Attachment) string {
	return "postgres://" + a.Role + "@" + j.Meta + "/" + Database + "?sslmode=disable&connect_timeout=3&search_path=" + a.Name
}

// env: no secret is in the arguments, which every user of the machine sees.
func (j *JuiceFS) env(a Attachment) []string {
	return []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "META_PASSWORD=" + a.Pass, "JFS_RSA_PASSPHRASE=" + a.Passphrase,
		"ACCESS_KEY=" + a.AccessKey, "SECRET_KEY=" + a.SecretKey}
}

func (j *JuiceFS) Start(ctx context.Context, a Attachment, path string) error {
	if err := errors.Join(os.MkdirAll(path, 0o700), os.MkdirAll(j.RunDir, 0o700)); err != nil {
		return err
	}
	st := exec.CommandContext(ctx, j.Binary, "status", j.url(a))
	st.Env = j.env(a)
	if out, err := st.CombinedOutput(); err != nil {
		if reader(a.Role) || !bytes.Contains(out, []byte("database is not formatted")) {
			return fmt.Errorf("juicefs status: %w: %s", err, tail(out))
		}
		if err := j.format(ctx, a); err != nil {
			return err
		}
	}
	if err := os.WriteFile(j.note(path, "role"), []byte(a.Role), 0o600); err != nil {
		return err
	}
	args := []string{"mount", "--no-usage-report", "--metrics", "127.0.0.1:0", "--backup-meta", "0", "-o", "allow_other"}
	if reader(a.Role) {
		args = append(args, "--read-only", "--cache-size", "0")
	} else {
		dir := filepath.Join(j.Cache, a.Name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		touch(dir)
		args = append(args, "--cache-dir", dir, "--cache-size", "10240", "--free-space-ratio", "0.2")
	}
	c := exec.Command(j.Binary, append(args, j.url(a), path)...)
	c.Env = j.env(a)
	log, err := os.OpenFile(j.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	os.WriteFile(j.note(path, "pid"), []byte(strconv.Itoa(c.Process.Pid)), 0o600)
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	end := time.After(25 * time.Second)
	for !j.Mounted(path) {
		select {
		case err := <-done:
			return fmt.Errorf("juicefs mount ended: %v (see %s)", err, j.LogFile)
		case <-ctx.Done():
			return ctx.Err()
		case <-end:
			return errors.New("juicefs did not mount the volume in 25 s")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if reader(a.Role) {
		return nil
	}
	dir := filepath.Join(path, dataDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	return os.Chown(dir, a.UID, a.UID)
}

func touch(path string) { now := time.Now(); os.Chtimes(path, now, now) }

// Sweep removes the caches of volumes that have not been mounted here for age.
func (j *JuiceFS) Sweep(age time.Duration) {
	staged := j.Staged()
	l, _ := os.ReadDir(j.Cache)
	for _, d := range l {
		p := filepath.Join(j.Cache, d.Name())
		if staged[d.Name()] != "" {
			touch(p)
		} else if i, err := d.Info(); err == nil && d.IsDir() && ValidName(d.Name()) && time.Since(i.ModTime()) > age {
			os.RemoveAll(p)
		}
	}
}

func (j *JuiceFS) format(ctx context.Context, a Attachment) error {
	f, err := os.CreateTemp(j.RunDir, "key") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(a.PEM)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	c := exec.CommandContext(ctx, j.Binary, "format", "--storage", "s3", "--bucket", a.Bucket, "--trash-days", "1",
		"--encrypt-rsa-key", f.Name(), j.url(a), a.Name)
	c.Env = j.env(a)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("juicefs format: %w: %s", err, tail(out))
	}
	return nil
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	return s[max(0, len(s)-500):]
}

func (j *JuiceFS) Stop(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, j.Binary, "umount", path).Run(); err != nil || j.Mounted(path) {
		return false
	}
	// Unmounted; its process still ends its session.
	for range 50 {
		if len(j.processes(path)) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	j.forget(path)
	return true
}

func (j *JuiceFS) forget(path string) {
	os.Remove(j.note(path, "role"))
	os.Remove(j.note(path, "pid"))
}

// processes of the mount at path: a supervisor and its child.
func (j *JuiceFS) processes(path string) (pids []int) {
	l, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range l {
		b, _ := os.ReadFile(f)
		args := strings.Fields(strings.ReplaceAll(string(b), "\x00", " ")) // JuiceFS pads its command line
		if len(args) > 2 && filepath.Base(args[0]) == filepath.Base(j.Binary) && args[1] == "mount" && args[len(args)-1] == path {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(f)))
			pids = append(pids, pid)
		}
	}
	return
}

func (j *JuiceFS) Abort(path string) {
	if f := j.line(path); f != nil {
		if _, minor, ok := strings.Cut(f[2], ":"); ok {
			os.WriteFile("/sys/fs/fuse/connections/"+minor+"/abort", []byte("1"), 0)
		}
	}
	for _, pid := range j.processes(path) {
		syscall.Kill(pid, syscall.SIGKILL)
	}
	for j.Mounted(path) {
		if syscall.Unmount(path, syscall.MNT_DETACH) != nil {
			break
		}
	}
	j.forget(path)
}

func (j *JuiceFS) Bind(from, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	return syscall.Mount(from, to, "", syscall.MS_BIND, "")
}

func (j *JuiceFS) Unbind(path string) error {
	for j.Mounted(path) {
		if err := syscall.Unmount(path, syscall.MNT_DETACH); err != nil {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) { // never what is in it
		return err
	}
	return nil
}
