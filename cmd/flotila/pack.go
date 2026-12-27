package main

// Packing a directory for flotila deploy -dir: the files git would commit
// (tracked and untracked, without what .gitignore leaves out) when the
// directory is in a git work tree, else every file; then without what the
// directory's .dockerignore and .flotilaignore exclude, and never .git.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// maxUpload matches the server's limit (compressed).
const maxUpload = 100 << 20

// packDir returns the tar.gz of dir's build context and its file count.
func packDir(dir string) ([]byte, int, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, 0, err
	}
	if !st.IsDir() {
		return nil, 0, fmt.Errorf("%s is not a directory", dir)
	}
	files, err := uploadFiles(dir)
	if err != nil {
		return nil, 0, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	n := 0
	for _, rel := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		fi, err := os.Lstat(full)
		if err != nil {
			continue // tracked but deleted
		}
		link := ""
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(full); err != nil {
				return nil, 0, err
			}
		case !fi.Mode().IsRegular():
			continue
		}
		hd, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return nil, 0, err
		}
		hd.Name = rel
		hd.Uid, hd.Gid, hd.Uname, hd.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(hd); err != nil {
			return nil, 0, err
		}
		if fi.Mode().IsRegular() {
			f, err := os.Open(full)
			if err != nil {
				return nil, 0, err
			}
			_, err = io.Copy(tw, f)
			f.Close()
			if err != nil {
				return nil, 0, err
			}
		}
		n++
		if buf.Len() > maxUpload {
			return nil, 0, fmt.Errorf("the source is over %d MiB compressed: leave out what the build does not need (.dockerignore)", maxUpload>>20)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, 0, err
	}
	if err := zw.Close(); err != nil {
		return nil, 0, err
	}
	if n == 0 {
		return nil, 0, fmt.Errorf("no files to upload in %s", dir)
	}
	if buf.Len() > maxUpload {
		return nil, 0, fmt.Errorf("the source is over %d MiB compressed: leave out what the build does not need (.dockerignore)", maxUpload>>20)
	}
	return buf.Bytes(), n, nil
}

// uploadFiles lists what packDir uploads from dir (slash paths, sorted):
// contextFiles without .git and what the ignore files exclude. Files that
// git tracks but that are deleted are still listed.
func uploadFiles(dir string) ([]string, error) {
	files, err := contextFiles(dir)
	if err != nil {
		return nil, err
	}
	sets := uploadIgnoreRules(dir)
	out := files[:0]
	for _, rel := range files {
		if rel == ".git" || strings.HasPrefix(rel, ".git/") || ignoredAny(sets, rel) {
			continue
		}
		out = append(out, rel)
	}
	return out, nil
}

// uploadIgnoreRules: the rules of dir's .dockerignore and of its
// .flotilaignore (same syntax, for what only the upload leaves out). Each
// file is read on its own, so a "!" line in one never brings back what
// the other excludes.
func uploadIgnoreRules(dir string) [][]ignoreRule {
	var sets [][]ignoreRule
	for _, name := range []string{".dockerignore", ".flotilaignore"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			sets = append(sets, parseIgnore(string(b)))
		}
	}
	return sets
}

// ignoredAny: whether any of the rule sets excludes p.
func ignoredAny(sets [][]ignoreRule, p string) bool {
	for _, rules := range sets {
		if ignored(rules, p) {
			return true
		}
	}
	return false
}

// contextFiles lists dir's files as slash paths relative to it: from git
// when dir is in a work tree, else by walking it with its own .gitignore.
func contextFiles(dir string) ([]string, error) {
	if git, err := exec.LookPath("git"); err == nil {
		cmd := exec.Command(git, "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
		var out bytes.Buffer
		cmd.Stdout = &out
		if cmd.Run() == nil {
			var files []string
			for _, f := range strings.Split(out.String(), "\x00") {
				if f != "" {
					files = append(files, f)
				}
			}
			sort.Strings(files)
			return files, nil
		}
	}
	var rules []ignoreRule
	if b, err := os.ReadFile(filepath.Join(dir, ".gitignore")); err == nil {
		rules = parseGitignore(string(b))
	}
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if ignored(rules, rel) {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	return files, err
}

// ignoreRule is one .dockerignore line: a pattern relative to the root
// (*, ?, [..] within a path segment, ** across them) that also excludes
// what is under a matched directory; "!" brings matches back. The last
// matching line wins.
type ignoreRule struct {
	re  *regexp.Regexp
	neg bool
}

func parseIgnore(text string) []ignoreRule {
	var rules []ignoreRule
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		neg := strings.HasPrefix(l, "!")
		l = path.Clean(strings.TrimPrefix(strings.TrimPrefix(l, "!"), "/"))
		if l == "." {
			continue
		}
		re, err := regexp.Compile("^" + globRe(l) + "(/.*)?$")
		if err != nil {
			continue
		}
		rules = append(rules, ignoreRule{re: re, neg: neg})
	}
	return rules
}

// parseGitignore reads a .gitignore as ignore rules: there a pattern
// without a slash (but at its end) matches at any depth.
func parseGitignore(text string) []ignoreRule {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		pat, neg := strings.CutPrefix(l, "!")
		if !strings.Contains(strings.TrimSuffix(pat, "/"), "/") {
			pat = "**/" + pat
		}
		if neg {
			pat = "!" + pat
		}
		lines[i] = pat
	}
	return parseIgnore(strings.Join(lines, "\n"))
}

func globRe(g string) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		switch c := g[i]; {
		case strings.HasPrefix(g[i:], "**/"):
			b.WriteString("(.*/)?")
			i += 2
		case strings.HasPrefix(g[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			if j := strings.IndexByte(g[i:], ']'); j > 0 {
				b.WriteString(strings.Replace(g[i:i+j+1], "[!", "[^", 1))
				i += j
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

func ignored(rules []ignoreRule, p string) bool {
	out := false
	for _, r := range rules {
		if r.re.MatchString(p) {
			out = !r.neg
		}
	}
	return out
}
