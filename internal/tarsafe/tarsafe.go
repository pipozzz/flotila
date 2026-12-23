// Package tarsafe checks tar entry names so that extracting an archive
// stays inside its target directory: the server checks what is uploaded
// into a container (flotila cp), the CLI what a container sends back.
package tarsafe

import (
	"fmt"
	"path"
	"strings"
)

// MaxName bounds an entry name.
const MaxName = 4096

// Name cleans an entry name: relative, without "..", no NUL ("." is the
// target directory itself).
func Name(n string) (string, bool) {
	if n == "" || strings.ContainsRune(n, 0) || strings.HasPrefix(n, "/") || len(n) > MaxName {
		return "", false
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", false
		}
	}
	c := path.Clean(n)
	return c, c != ".." && !strings.HasPrefix(c, "../")
}

// Guard remembers the archive's symlinks: an entry at or under one could
// be written anywhere the link points. Names are compared without case:
// on a case-insensitive file system (macOS, where the CLI extracts what a
// container sends) "A" and "a/x" are the same directory.
type Guard struct{ links map[string]string } // folded name -> name

// Symlink notes a symlink entry (a cleaned name).
func (g *Guard) Symlink(name string) {
	if g.links == nil {
		g.links = map[string]string{}
	}
	g.links[strings.ToLower(name)] = name
}

// Under is the symlink that name is at or under ("" when none).
func (g *Guard) Under(name string) string {
	name = strings.ToLower(name)
	for f, l := range g.links {
		if name == f || strings.HasPrefix(name, f+"/") || f == "." {
			return l
		}
	}
	return ""
}

// Error is an entry refused.
type Error struct{ Entry, Why string }

func (e Error) Error() string { return fmt.Sprintf("entry %q: %s", e.Entry, e.Why) }

// Check checks one entry: its name (cleaned and returned), a hard link's
// target, nothing at or under a symlink of the same archive. symlink and
// hardlink say what the entry is; link is its target (a hard link's
// comes back cleaned).
func (g *Guard) Check(name string, symlink, hardlink bool, link string) (string, string, error) {
	n, ok := Name(name)
	if !ok {
		return "", "", Error{name, "an absolute name or one with .. would land outside the target directory"}
	}
	if l := g.Under(n); l != "" {
		return "", "", Error{name, "goes through the symlink " + l}
	}
	switch {
	case symlink:
		if link == "" || strings.ContainsRune(link, 0) {
			return "", "", Error{name, "an empty symlink"}
		}
		g.Symlink(n)
	case hardlink:
		t, ok := Name(link)
		if !ok || g.Under(t) != "" {
			return "", "", Error{name, "a hard link to " + link + " outside the archive"}
		}
		link = t
	}
	return n, link, nil
}
