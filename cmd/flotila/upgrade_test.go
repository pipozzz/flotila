package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func init() { updateNoticeOn = false }

// fakeRelease: a release server like GitHub's: /latest redirects to the
// tag, /download/<v>/<file> serves the assets.
type fakeRelease struct {
	latest string
	files  map[string][]byte // "<v>/<name>"
	hits   []string
}

func (f *fakeRelease) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits = append(f.hits, r.URL.Path)
	if r.URL.Path == "/releases/latest" {
		http.Redirect(w, r, "/releases/tag/"+f.latest, http.StatusFound)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/releases/download/"); ok {
		if b, ok := f.files[rest]; ok {
			w.Write(b)
			return
		}
	}
	http.NotFound(w, r)
}

// releaseTar: a tarball whose "flotila" is a script printing version.
func releaseTar(t *testing.T, script string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Name: "flotila", Mode: 0o755, Size: int64(len(script)), Typeflag: tar.TypeReg})
	tw.Write([]byte(script))
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

func sums(files map[string][]byte) []byte {
	var b strings.Builder
	for n, c := range files {
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(c), n)
	}
	return []byte(b.String())
}

func newFake(t *testing.T, version string, tgz []byte, sumsOverride []byte) (*fakeRelease, *upgrader) {
	t.Helper()
	asset := "flotila_" + strings.TrimPrefix(version, "v") + "_linux_amd64.tar.gz"
	s := sums(map[string][]byte{asset: tgz, "bootstrap.sh": []byte("#!/bin/sh\n")})
	if sumsOverride != nil {
		s = sumsOverride
	}
	f := &fakeRelease{latest: version, files: map[string][]byte{version + "/" + asset: tgz, version + "/SHA256SUMS": s}}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	u, err := newUpgrader(ts.URL + "/releases")
	if err != nil {
		t.Fatal(err)
	}
	return f, u
}

func oldExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "flotila")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func leftovers(t *testing.T, exe string) {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Dir(exe))
	if len(ents) != 1 {
		t.Errorf("files next to the binary: %v", ents)
	}
}

func TestUpgradeInstalls(t *testing.T) {
	tgz := releaseTar(t, "#!/bin/sh\necho 'flotila CLI     v9.1.2'\n")
	_, u := newFake(t, "v9.1.2", tgz, nil)
	v, err := u.latest(context.Background())
	if err != nil || v != "v9.1.2" {
		t.Fatalf("latest: %q %v", v, err)
	}
	exe := oldExe(t)
	var out bytes.Buffer
	if err := u.install(context.Background(), v, "linux", "amd64", exe, &out); err != nil {
		t.Fatalf("install: %v\n%s", err, out.String())
	}
	b, _ := os.ReadFile(exe)
	if !strings.Contains(string(b), "v9.1.2") {
		t.Fatalf("binary not replaced: %q", b)
	}
	if st, _ := os.Stat(exe); st.Mode().Perm()&0o100 == 0 {
		t.Errorf("mode %v", st.Mode())
	}
	if !strings.Contains(out.String(), "Checksum verified") {
		t.Errorf("output: %s", out.String())
	}
	leftovers(t, exe)
}

func TestUpgradeRefuses(t *testing.T) {
	good := releaseTar(t, "#!/bin/sh\necho 'flotila CLI     v9.1.2'\n")
	asset := "flotila_9.1.2_linux_amd64.tar.gz"
	cases := map[string]struct {
		tgz  []byte
		sums []byte
		arch string
		want string
	}{
		"checksum mismatch": {tgz: good, sums: sums(map[string][]byte{asset: []byte("something else")}), want: "checksum mismatch"},
		"not listed":        {tgz: good, sums: sums(map[string][]byte{"other.tar.gz": good}), want: "not listed"},
		"malformed sum":     {tgz: good, sums: []byte("zz  " + asset + "\n"), want: "malformed"},
		"no asset":          {tgz: good, arch: "arm64", want: "not listed"},
		"wrong version":     {tgz: releaseTar(t, "#!/bin/sh\necho 'flotila CLI     v1.0.0'\n"), want: "does not print v9.1.2"},
		"longer version":    {tgz: releaseTar(t, "#!/bin/sh\necho 'flotila CLI     v9.1.23'\n"), want: "does not print v9.1.2"},
		"binary fails":      {tgz: releaseTar(t, "#!/bin/sh\nexit 3\n"), want: "does not run here"},
		"not a tarball":     {tgz: []byte("hello"), want: "linux_amd64.tar.gz: "},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := c.sums
			if s == nil {
				s = sums(map[string][]byte{asset: c.tgz})
			}
			_, u := newFake(t, "v9.1.2", c.tgz, s)
			arch := c.arch
			if arch == "" {
				arch = "amd64"
			}
			exe := oldExe(t)
			err := u.install(context.Background(), "v9.1.2", "linux", arch, exe, io.Discard)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if b, _ := os.ReadFile(exe); string(b) != "old" {
				t.Fatalf("binary changed: %q", b)
			}
			leftovers(t, exe)
		})
	}
}

// Downloads follow redirects only to GitHub (or the -base-url mirror).
func TestUpgradeHosts(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer evil.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/x", http.StatusFound)
	}))
	defer redir.Close()
	u, err := newUpgrader(redir.URL)
	if err != nil {
		t.Fatal(err)
	}
	err = u.get(context.Background(), "v1.0.0", "SHA256SUMS", io.Discard, 100)
	if err == nil || !strings.Contains(err.Error(), "not GitHub") {
		t.Fatalf("redirect to another host: %v", err)
	}

	d, _ := newUpgrader("")
	for a, want := range map[string]bool{
		"https://github.com/pipozzz/flotila/releases/download/v1/x": true,
		"https://objects.githubusercontent.com/x":                   true,
		"https://release-assets.githubusercontent.com/x":            true,
		"http://github.com/x":                                       false,
		"https://github.com:8443/x":                                 false,
		"https://evil.example/x":                                    false,
		"https://github.com.evil.example/x":                         false,
		"https://user@github.com/x":                                 false,
	} {
		p, _ := url.Parse(a)
		if got := d.allowed(p); got != want {
			t.Errorf("allowed(%s) = %v, want %v", a, got, want)
		}
	}
	for _, b := range []string{"ftp://x", "http://mirror.example/releases"} {
		if _, err := newUpgrader(b); err == nil {
			t.Errorf("base %s accepted", b)
		}
	}
}

func TestUpgradeSizeLimit(t *testing.T) {
	_, u := newFake(t, "v9.1.2", bytes.Repeat([]byte("a"), 200), nil)
	err := u.get(context.Background(), "v9.1.2", "flotila_9.1.2_linux_amd64.tar.gz", io.Discard, 100)
	if err == nil || !strings.Contains(err.Error(), "more than 100") {
		t.Fatalf("err = %v", err)
	}
}

func TestVersionOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.9.0", "v0.10.0", true},
		{"v0.10.0", "v0.9.0", false},
		{"v1.2.3", "v1.2.3", false},
		{"v1.2.3-rc.1", "v1.2.3", true},
		{"v1.2.3", "v1.2.3-rc.1", false},
		{"v1.2.2", "v1.2.3-rc.1", true},
		{"v1.2.3-rc.1", "v1.2.3-rc.2", true},
	} {
		if got := versionOlder(c.a, c.b); got != c.want {
			t.Errorf("versionOlder(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

func TestUpdateNotice(t *testing.T) {
	if m := updateNotice("v0.54.9", "v0.55.0", "v0.55.2"); !strings.Contains(m, "v0.55.2") || !strings.Contains(m, "flotila upgrade") {
		t.Errorf("older minor: %q", m)
	}
	for _, c := range [][3]string{{"v0.55.0", "v0.55.0", "v0.55.2"}, {"v0.56.0", "v0.55.0", "v0.55.0"}, {"v0.1.0", "junk", "v0.55.0"}} {
		if m := updateNotice(c[0], c[1], c[2]); m != "" {
			t.Errorf("%v: %q", c, m)
		}
	}
}

func TestCmdUpgradeCheck(t *testing.T) {
	_, u := newFake(t, "v9.1.2", releaseTar(t, "#!/bin/sh\n"), nil)
	err := cmdUpgrade([]string{"-check", "-latest", "-base-url", u.base.String()})
	if code, ok := err.(exitCode); !ok || code != 1 {
		t.Fatalf("-check of a newer release: %v, want exit 1", err)
	}
	if err := cmdUpgrade([]string{"-version", "nope", "-base-url", u.base.String()}); err == nil || !strings.Contains(err.Error(), "not a release") {
		t.Fatalf("-version nope: %v", err)
	}
	if err := cmdUpgrade([]string{"-version", "v1.0.0", "-latest"}); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("both: %v", err)
	}
}
