package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCpRemote(t *testing.T) {
	cases := []struct {
		in     string
		remote bool
		want   cpRemote
	}{
		{"./x", false, cpRemote{}},
		{"/tmp/x", false, cpRemote{}},
		{"-", false, cpRemote{}},
		{"file.txt", false, cpRemote{}},
		{"shop/prod/web:/tmp/x", true, cpRemote{id: "shop--prod--web", path: "/tmp/x"}},
		{"shop/prod/web/worker:/tmp/x/", true, cpRemote{id: "shop--prod--web", service: "worker", path: "/tmp/x", dir: true}},
		{"shop/prod/web:1a2b3c4d:/a/../b", true, cpRemote{id: "shop--prod--web", alloc: "1a2b3c4d", path: "/b"}},
		{"db:shop/prod/pg:/var/lib", true, cpRemote{db: true, id: "shop--prod--pg", path: "/var/lib"}},
		{"shop--prod--web:/x", true, cpRemote{id: "shop--prod--web", path: "/x"}},
		{"legacy:/x", true, cpRemote{id: "legacy", path: "/x"}},
	}
	for _, c := range cases {
		got, remote, err := parseCpRemote(c.in)
		if err != nil || remote != c.remote || (remote && got != c.want) {
			t.Errorf("%s: %+v %v %v", c.in, got, remote, err)
		}
	}
	for _, bad := range []string{"shop/prod/web:tmp", "db:shop/prod/pg/x:/a", "shop/prod/web:1a2b:/x", "shop//web:/x", "a/b:/x"} {
		if _, _, err := parseCpRemote(bad); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
	r := cpRemote{id: "a--b--c", service: "web", path: "/x y"}
	if got := r.url("/stat", nil); got != "/api/apps/a--b--c/files/stat?path=%2Fx+y&service=web" {
		t.Errorf("url %s", got)
	}
	for in, want := range map[string]int64{"1G": 1 << 30, "500M": 500 << 20, "64k": 64 << 10, "4096": 4096, "2GB": 2 << 30} {
		if n, err := parseSize(in); err != nil || n != want {
			t.Errorf("size %s: %d %v", in, n, err)
		}
	}
	if _, err := parseSize("x"); err == nil {
		t.Error("size x accepted")
	}
}

func TestCpTarRoundTrip(t *testing.T) {
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "conf", "sub"), 0o755)
	os.WriteFile(filepath.Join(src, "conf", "a.txt"), []byte("alpha"), 0o600)
	os.WriteFile(filepath.Join(src, "conf", "sub", "run.sh"), []byte("#!/bin/sh\n"), 0o755)
	os.Symlink("a.txt", filepath.Join(src, "conf", "link"))
	var b bytes.Buffer
	if err := writeTar(&b, filepath.Join(src, "conf"), "conf"); err != nil {
		t.Fatal(err)
	}
	if n, err := localSize(filepath.Join(src, "conf")); err != nil || n != 15 {
		t.Fatalf("size %d %v", n, err)
	}
	dst := filepath.Join(t.TempDir(), "copy")
	n, files, err := extractTar(bytes.NewReader(b.Bytes()), "conf", dst)
	if err != nil || n != 15 || files != 5 {
		t.Fatalf("extract: %d %d %v", n, files, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(got) != "alpha" {
		t.Errorf("a.txt %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(dst, "sub", "run.sh")); fi == nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode %v", fi)
	}
	if fi, _ := os.Stat(filepath.Join(dst, "a.txt")); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("a.txt mode %v", fi)
	}
	if l, _ := os.Readlink(filepath.Join(dst, "link")); l != "a.txt" {
		t.Errorf("link %q", l)
	}
	tr := tar.NewReader(bytes.NewReader(b.Bytes()))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if h.Uid != 0 || h.Uname != "" {
			t.Errorf("%s: owner sent", h.Name)
		}
	}
}

func TestExtractTarRefuses(t *testing.T) {
	mk := func(hs ...*tar.Header) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, h := range hs {
			tw.WriteHeader(h)
			if h.Size > 0 {
				tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
			}
		}
		tw.Close()
		return b.Bytes()
	}
	base := t.TempDir()
	cases := map[string][]byte{
		"dotdot":    mk(&tar.Header{Name: "x/../../evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}),
		"absolute":  mk(&tar.Header{Name: "/evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}),
		"not top":   mk(&tar.Header{Name: "other/evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}),
		"via link":  mk(&tar.Header{Name: "x/l", Typeflag: tar.TypeSymlink, Linkname: base}, &tar.Header{Name: "x/l/evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644}),
		"hard link": mk(&tar.Header{Name: "x/h", Typeflag: tar.TypeLink, Linkname: "../evil"}),
	}
	for name, archive := range cases {
		if _, _, err := extractTar(bytes.NewReader(archive), "x", filepath.Join(base, "out-"+name)); err == nil {
			t.Errorf("%s: extracted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "evil")); err == nil {
		t.Error("evil written outside")
	}
}

// TestExtractTarStaysInRoot: a symlink already in the destination, or one
// of the archive under another spelling (one directory on macOS's
// case-insensitive file system), is never followed out of the root.
func TestExtractTarStaysInRoot(t *testing.T) {
	mk := func(hs ...*tar.Header) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, h := range hs {
			tw.WriteHeader(h)
			if h.Size > 0 {
				tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
			}
		}
		tw.Close()
		return b.Bytes()
	}
	outside := t.TempDir()
	dst := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dst, "d")); err != nil {
		t.Fatal(err)
	}
	// Downloading "/" (top ".") into an existing directory that has a
	// symlink out of it.
	archive := mk(&tar.Header{Name: "d/evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644})
	if _, _, err := extractTar(bytes.NewReader(archive), ".", dst); err == nil {
		t.Error("wrote through a symlink out of the destination")
	}
	archive = mk(&tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "d/target"})
	os.WriteFile(filepath.Join(outside, "target"), []byte("secret"), 0o600)
	if _, _, err := extractTar(bytes.NewReader(archive), ".", dst); err == nil {
		t.Error("hard-linked a file through a symlink out of the destination")
	}
	// The archive's own symlink under another case.
	archive = mk(&tar.Header{Name: "x/L", Typeflag: tar.TypeSymlink, Linkname: outside},
		&tar.Header{Name: "x/l/evil", Typeflag: tar.TypeReg, Size: 1, Mode: 0o644})
	if _, _, err := extractTar(bytes.NewReader(archive), "x", filepath.Join(t.TempDir(), "out")); err == nil {
		t.Error("case variant of a symlink accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil")); err == nil {
		t.Error("evil written outside")
	}
	// A symlink inside the root that stays inside is still fine.
	archive = mk(&tar.Header{Name: "x/sub", Typeflag: tar.TypeDir, Mode: 0o755},
		&tar.Header{Name: "x/link", Typeflag: tar.TypeSymlink, Linkname: "sub"},
		&tar.Header{Name: "x/sub/f", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644},
		&tar.Header{Name: "x/hard", Typeflag: tar.TypeLink, Linkname: "x/sub/f"})
	out := filepath.Join(t.TempDir(), "ok")
	if _, files, err := extractTar(bytes.NewReader(archive), "x", out); err != nil || files != 4 {
		t.Fatalf("inside: %d %v", files, err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "link", "f")); string(b) != "xx" {
		t.Errorf("through the inner link: %q", b)
	}
}

// TestCpHTTP runs both directions against a fake server that keeps the
// "container" in a temporary directory.
func TestCpHTTP(t *testing.T) {
	box := t.TempDir()
	os.MkdirAll(filepath.Join(box, "srv", "data"), 0o755)
	os.WriteFile(filepath.Join(box, "srv", "data", "x.txt"), []byte("from the box"), 0o644)
	var failTrailer bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(box, filepath.FromSlash(r.URL.Query().Get("path")))
		switch {
		case strings.HasSuffix(r.URL.Path, "/files/stat"):
			fi, err := os.Stat(p)
			typ := "file"
			if err == nil && fi.IsDir() {
				typ = "dir"
			}
			json.NewEncoder(w).Encode(map[string]any{"exists": err == nil, "type": typ})
		case r.Method == "GET":
			w.Header().Set("Trailer", "X-Flotila-Error")
			w.Header().Set("X-Flotila-Size", "12")
			writeTar(w, p, filepath.Base(p))
			if failTrailer {
				w.Header().Set("X-Flotila-Error", "tar: exit code 1: boom")
			}
		case r.Method == "PUT":
			os.MkdirAll(p, 0o755)
			n, files, err := extractTar(r.Body, ".", p)
			if err != nil {
				http.Error(w, `{"error":"`+err.Error()+`"}`, 422)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"entries": files, "bytes": n})
		}
	}))
	defer srv.Close()
	c := newClientFrom(srv.URL, "t")
	ctx := context.Background()
	remote := func(s string) cpRemote {
		r, ok, err := parseCpRemote(s)
		if !ok || err != nil {
			t.Fatal(s, err)
		}
		return r
	}
	local := t.TempDir()
	// Out: into an existing directory under its own name.
	if err := c.cpDownload(ctx, remote("a/b/c:/srv/data"), local, 1<<20, newProgress(true)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(local, "data", "x.txt")); string(b) != "from the box" {
		t.Fatalf("downloaded %q", b)
	}
	// Out: a new name.
	if err := c.cpDownload(ctx, remote("a/b/c:/srv/data/x.txt"), filepath.Join(local, "y.txt"), 1<<20, newProgress(true)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(local, "y.txt")); string(b) != "from the box" {
		t.Fatalf("renamed %q", b)
	}
	// An error in the trailer.
	failTrailer = true
	if err := c.cpDownload(ctx, remote("a/b/c:/srv/data"), t.TempDir(), 1<<20, newProgress(true)); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("trailer: %v", err)
	}
	failTrailer = false
	// In: into an existing directory, and under a new name.
	os.WriteFile(filepath.Join(local, "up.txt"), []byte("up"), 0o600)
	if err := c.cpUpload(ctx, filepath.Join(local, "up.txt"), remote("a/b/c:/srv"), 1<<20, newProgress(true)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(box, "srv", "up.txt")); string(b) != "up" {
		t.Fatalf("uploaded %q", b)
	}
	if err := c.cpUpload(ctx, filepath.Join(local, "data"), remote("a/b/c:/srv/copy"), 1<<20, newProgress(true)); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(box, "srv", "copy", "x.txt")); string(b) != "from the box" {
		t.Fatalf("uploaded dir %q", b)
	}
	// Too large for -max.
	if err := c.cpUpload(ctx, filepath.Join(local, "data"), remote("a/b/c:/srv/"), 4, newProgress(true)); err == nil {
		t.Fatal("max not applied")
	}
}
