package server

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/tarsafe"
)

type tarEntry struct {
	name, link, body string
	typ              byte
}

func makeTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Linkname: e.link, Typeflag: e.typ, Mode: 0o640, Size: int64(len(e.body))}
		if e.typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			io.WriteString(tw, e.body)
		}
	}
	tw.Close()
	return b.Bytes()
}

func TestSanitizeTar(t *testing.T) {
	ok := makeTar(t,
		tarEntry{name: "./x/", typ: tar.TypeDir},
		tarEntry{name: "./x/a.txt", body: "hello", typ: tar.TypeReg},
		tarEntry{name: "x/l", link: "/etc/passwd", typ: tar.TypeSymlink},
		tarEntry{name: "x/h", link: "x/a.txt", typ: tar.TypeLink},
	)
	var out bytes.Buffer
	var st tarStats
	if err := sanitizeTar(bytes.NewReader(ok), &out, &st); err != nil {
		t.Fatal(err)
	}
	if st.entries != 4 || st.bytes != 5 {
		t.Fatalf("stats %+v", st)
	}
	tr := tar.NewReader(&out)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Name == "x/a.txt" {
			b, _ := io.ReadAll(tr)
			if string(b) != "hello" || h.Mode != 0o640 {
				t.Fatalf("a.txt: %q %o", b, h.Mode)
			}
		}
	}
	if strings.Join(names, ",") != "x/,x/a.txt,x/l,x/h" {
		t.Fatalf("names %v", names)
	}

	bad := map[string][]tarEntry{
		"absolute":      {{name: "/etc/passwd", body: "x", typ: tar.TypeReg}},
		"dotdot":        {{name: "../escape", body: "x", typ: tar.TypeReg}},
		"inner dotdot":  {{name: "a/../../escape", body: "x", typ: tar.TypeReg}},
		"through link":  {{name: "l", link: "/etc", typ: tar.TypeSymlink}, {name: "l/passwd", body: "x", typ: tar.TypeReg}},
		"over link":     {{name: "l", link: "/etc/passwd", typ: tar.TypeSymlink}, {name: "l", body: "x", typ: tar.TypeReg}},
		"hardlink out":  {{name: "h", link: "../../etc/shadow", typ: tar.TypeLink}},
		"hardlink abs":  {{name: "h", link: "/etc/shadow", typ: tar.TypeLink}},
		"device":        {{name: "dev", typ: tar.TypeChar}},
		"fifo":          {{name: "p", typ: tar.TypeFifo}},
		"hardlink link": {{name: "l", link: "/etc", typ: tar.TypeSymlink}, {name: "h", link: "l/shadow", typ: tar.TypeLink}},
	}
	for name, entries := range bad {
		err := sanitizeTar(bytes.NewReader(makeTar(t, entries...)), io.Discard, &tarStats{})
		if !errors.As(err, new(tarsafe.Error)) {
			t.Errorf("%s: got %v, want an unsafe entry", name, err)
		}
	}
	if err := sanitizeTar(strings.NewReader("not a tar archive at all, but long enough to be read as a header block"+strings.Repeat(" ", 600)), io.Discard, &tarStats{}); err == nil || errors.As(err, new(tarsafe.Error)) {
		t.Errorf("garbage: %v", err)
	}
}

func TestCopyPath(t *testing.T) {
	for in, want := range map[string]string{"/tmp/x/": "/tmp/x", "/a//b/../c": "/a/c", "/": "/"} {
		if got, err := copyPath(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "tmp/x", "/a\x00b", "/a\nb", "/" + strings.Repeat("a", fileCopyPathMax)} {
		if _, err := copyPath(in); err == nil {
			t.Errorf("%q: accepted", in)
		}
	}
	if d, b := splitCopyPath("/tmp/x"); d != "/tmp" || b != "x" {
		t.Errorf("split: %s %s", d, b)
	}
	if d, b := splitCopyPath("/"); d != "/" || b != "." {
		t.Errorf("split root: %s %s", d, b)
	}
	// A name that looks like an option stays a file name for tar.
	p, _ := copyPath("/tmp/--use-compress-program=id")
	d, b := splitCopyPath(p)
	cmd := tarCreateCmd(d, b)
	if i := slices.Index(cmd, "--"); i < 0 || i != len(cmd)-2 || cmd[len(cmd)-1] != "--use-compress-program=id" {
		t.Errorf("tar command %q", cmd)
	}
}

func TestLimitReader(t *testing.T) {
	l := &limitReader{r: strings.NewReader(strings.Repeat("x", 100)), max: 50}
	if _, err := io.ReadAll(l); err == nil || !l.over {
		t.Fatalf("not stopped: %v", err)
	}
}
