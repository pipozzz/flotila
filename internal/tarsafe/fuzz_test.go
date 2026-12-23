package tarsafe

import (
	"path"
	"strings"
	"testing"
)

// safeName: what Name and Check may return: relative, clean, no ".." part,
// no NUL.
func safeName(t *testing.T, n string) {
	t.Helper()
	if n == "" || strings.HasPrefix(n, "/") || strings.ContainsRune(n, 0) || path.Clean(n) != n || n == ".." ||
		strings.HasPrefix(n, "../") || strings.Contains(n, "/../") || strings.HasSuffix(n, "/..") {
		t.Fatalf("unsafe name %q accepted", n)
	}
	if j := path.Join("/target", n); j != "/target" && !strings.HasPrefix(j, "/target/") {
		t.Fatalf("%q lands at %s", n, j)
	}
}

func FuzzName(f *testing.F) {
	for _, s := range []string{"a", "a/b/c.txt", "./a", ".", "a/", "/etc/passwd", "../x", "a/../../x", "a/..", "a//b",
		"a/./b", "..", "...", "..a/b", "a\x00b", "\\..\\x", strings.Repeat("a/", 3000)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, n string) {
		c, ok := Name(n)
		if !ok {
			return
		}
		safeName(t, c)
		if strings.Contains("/"+n+"/", "/../") {
			t.Fatalf("%q with .. accepted", n)
		}
	})
}

// FuzzGuard runs a sequence of entries, one per line "<type> <name>
// [<link>]" (type f, d, s symlink, h hard link), through one Guard: an
// accepted entry is never at or under an accepted symlink, and a hard
// link's target is a safe name outside them.
func FuzzGuard(f *testing.F) {
	for _, s := range []string{
		"d a\nf a/b\ns a/l /etc\nf a/l/x",
		"s l .\nf x",
		"s . /\nf a",
		"h a/h ../etc/passwd",
		"s l target\nh h l",
		"s l target\nh h l/x",
		"f a\ns a b\nf a/c",
		"s a/./b c\nf a/b/d",
		"s l\x00 x",
		"s l ",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, script string) {
		if len(script) > 16<<10 {
			t.Skip()
		}
		var g Guard
		var links []string
		under := func(n string) bool {
			for _, l := range links {
				if n == l || l == "." || strings.HasPrefix(n, l+"/") {
					return true
				}
			}
			return false
		}
		for _, line := range strings.Split(script, "\n") {
			typ, rest, _ := strings.Cut(line, " ")
			name, link, _ := strings.Cut(rest, " ")
			sym, hard := typ == "s", typ == "h"
			n, l, err := g.Check(name, sym, hard, link)
			if err != nil {
				continue
			}
			safeName(t, n)
			if under(n) {
				t.Fatalf("%q accepted under a symlink of %v", name, links)
			}
			switch {
			case sym:
				if l == "" || strings.ContainsRune(l, 0) {
					t.Fatalf("symlink %q -> %q accepted", name, l)
				}
				links = append(links, n)
			case hard:
				safeName(t, l)
				if under(l) {
					t.Fatalf("hard link %q -> %q through a symlink", name, l)
				}
			}
		}
	})
}
