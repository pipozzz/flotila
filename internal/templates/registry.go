package templates

// Template registries: a base URL serving index.json (built by BuildIndex,
// optionally signed with ed25519 in index.json.sig) and the template
// files it lists by path and sha256. A GitHub repository URL is read
// through raw.githubusercontent.com at a ref.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/pipozzz/flotila/internal/app"
)

// IndexSchema is the index format this flotila reads.
const IndexSchema = 1

// Index is a registry's index.json.
type Index struct {
	Schema    int          `json:"schema"`
	Templates []IndexEntry `json:"templates"`
}

type IndexEntry struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"` // relative to the index
	SHA256      string `json:"sha256"`
}

const (
	maxIndex = 1 << 20
	maxFile  = 256 << 10
	// fetchParallel files are downloaded at once: a registry of hundreds
	// of templates takes seconds, not a round trip each.
	fetchParallel = 8
)

// GitHubRaw serves the files of GitHub repositories (a variable for tests).
var GitHubRaw = "https://raw.githubusercontent.com/"

var (
	refRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)
	ghRepoRe = regexp.MustCompile(`^/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
	shaRe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	relRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
)

// BaseURL turns a registry's URL and ref into the URL its paths are
// relative to (ending in /). A github.com repository URL takes ref
// (default main); any other URL is used as it is and ref must be empty.
func BaseURL(raw, ref string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("url %q: an http(s) URL", raw)
	}
	if ref != "" && (!refRe.MatchString(ref) || strings.Contains(ref, "..")) {
		return "", fmt.Errorf("ref %q: a branch, tag or commit", ref)
	}
	if u.Host == "github.com" || u.Host == "www.github.com" {
		m := ghRepoRe.FindStringSubmatch(u.Path)
		if m == nil {
			return "", fmt.Errorf("url %q: https://github.com/<owner>/<repo>", raw)
		}
		if ref == "" {
			ref = "main"
		}
		return GitHubRaw + m[1] + "/" + m[2] + "/" + ref + "/", nil
	}
	if ref != "" {
		return "", errors.New("ref: only for github.com repositories (put the version in the URL)")
	}
	u.RawQuery, u.Fragment = "", ""
	s := u.String()
	s = strings.TrimSuffix(s, "index.json")
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s, nil
}

// ParsePublicKey reads a base64 ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("public_key: a base64 ed25519 public key (flotila templates keygen)")
	}
	return ed25519.PublicKey(b), nil
}

// Fetched is what a registry serves now.
type Fetched struct {
	Revision string // sha256 of index.json
	Signed   bool
	Entries  []IndexEntry
	// Sources of the templates that were downloaded and checked; an entry
	// missing here was either unchanged (have said so) or failed (Problems).
	Sources  map[string][]byte
	Problems map[string]string // template name → why it was skipped
}

// Fetch reads a registry's index (checking its signature when pub is set),
// then every template file the index lists unless have(name, sha256) says
// the caller already has it. A file whose hash, name or version differs
// from the index, or that does not parse, is a problem of that template
// only; a bad index or signature fails the whole fetch.
func Fetch(ctx context.Context, c *http.Client, base string, pub ed25519.PublicKey, have func(name, sum string) bool) (*Fetched, error) {
	idx, err := get(ctx, c, base+"index.json", maxIndex)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(idx)
	f := &Fetched{Revision: hex.EncodeToString(sum[:]), Sources: map[string][]byte{}, Problems: map[string]string{}}
	if pub != nil {
		sig, err := get(ctx, c, base+"index.json.sig", 4096)
		if err != nil {
			return nil, fmt.Errorf("signature: %w", err)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
		if err != nil || !ed25519.Verify(pub, idx, raw) {
			return nil, errors.New("index.json.sig does not verify with the registry's public key")
		}
		f.Signed = true
	}
	var ix Index
	if err := json.Unmarshal(idx, &ix); err != nil {
		return nil, fmt.Errorf("index.json: %w", err)
	}
	if ix.Schema != IndexSchema {
		return nil, fmt.Errorf("index.json: schema %d (this flotila reads %d)", ix.Schema, IndexSchema)
	}
	seen := map[string]bool{}
	var missing []IndexEntry
	for _, e := range ix.Templates {
		if err := checkEntry(e); err != nil {
			return nil, fmt.Errorf("index.json: %w", err)
		}
		if seen[e.Name] {
			return nil, fmt.Errorf("index.json: template %s twice", e.Name)
		}
		seen[e.Name] = true
		f.Entries = append(f.Entries, e)
		if have == nil || !have(e.Name, e.SHA256) {
			missing = append(missing, e)
		}
	}
	var (
		wg  sync.WaitGroup
		mu  sync.Mutex // f.Sources and f.Problems
		sem = make(chan struct{}, fetchParallel)
	)
	for _, e := range missing {
		sem <- struct{}{}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			b, err := get(ctx, c, base+e.Path, maxFile)
			if err == nil {
				err = CheckEntrySource(e, b)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				f.Problems[e.Name] = err.Error()
				return
			}
			f.Sources[e.Name] = b
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("downloaded %d of %d templates: %w", len(f.Sources), len(missing), err)
	}
	return f, nil
}

func checkEntry(e IndexEntry) error {
	switch {
	case app.ValidSegment("template", e.Name) != nil:
		return app.ValidSegment("template", e.Name)
	case !versionRe.MatchString(e.Version):
		return fmt.Errorf("template %s: version %q", e.Name, e.Version)
	case !shaRe.MatchString(e.SHA256):
		return fmt.Errorf("template %s: sha256", e.Name)
	case !relRe.MatchString(e.Path) || strings.Contains(e.Path, "..") || strings.Contains(e.Path, "//"):
		return fmt.Errorf("template %s: path %q (relative, no ..)", e.Name, e.Path)
	}
	return nil
}

// CheckEntrySource checks a downloaded file against its index entry and
// returns nil when it is the template the index promises.
func CheckEntrySource(e IndexEntry, b []byte) error {
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != e.SHA256 {
		return errors.New("sha256 differs from the index")
	}
	t, err := Parse(b)
	if err != nil {
		return err
	}
	if t.Name != e.Name {
		return fmt.Errorf("file says name %s", t.Name)
	}
	if t.Version != e.Version {
		return fmt.Errorf("file says version %q, the index %q", t.Version, e.Version)
	}
	return nil
}

// errNotFound marks a 404 of get; it adds nothing to the message.
var errNotFound = notFound{}

type notFound struct{}

func (notFound) Error() string { return "" }

func get(ctx context.Context, c *http.Client, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("GET %s: %s%w", u, resp.Status, errNotFound)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("GET %s: larger than %d bytes", u, limit)
	}
	return b, nil
}

// ---- for registry maintainers (flotila templates index|keygen) ----

// BuildIndex reads templates/<name>/template.yaml under dir and returns
// index.json. Each template needs a version and its directory's name.
func BuildIndex(dir string) ([]byte, error) {
	files, err := filepath.Glob(filepath.Join(dir, "templates", "*", "template.yaml"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no templates/<name>/template.yaml under %s", dir)
	}
	sort.Strings(files)
	ix := Index{Schema: IndexSchema, Templates: []IndexEntry{}}
	var errs []error
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		dirName := filepath.Base(filepath.Dir(f))
		t, err := Parse(b)
		switch {
		case err != nil:
		case t.Name != dirName:
			err = fmt.Errorf("name %s differs from its directory", t.Name)
		case t.Version == "":
			err = errors.New("version: required in a registry")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f, err))
			continue
		}
		sum := sha256.Sum256(b)
		ix.Templates = append(ix.Templates, IndexEntry{Name: t.Name, Version: t.Version, Title: t.Title,
			Description: t.Description, Path: path.Join("templates", dirName, "template.yaml"), SHA256: hex.EncodeToString(sum[:])})
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	slices.SortFunc(ix.Templates, func(a, b IndexEntry) int { return strings.Compare(a.Name, b.Name) })
	out, _ := json.MarshalIndent(ix, "", "  ")
	return append(out, '\n'), nil
}

// GenerateKey returns a new key pair: the private key to keep (base64,
// for -key) and the public key to give flotila (base64).
func GenerateKey() (private, public string) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	return base64.StdEncoding.EncodeToString(priv), base64.StdEncoding.EncodeToString(pub)
}

// Sign returns index.json.sig for index with a private key from GenerateKey.
func Sign(private string, index []byte) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(private))
	if err != nil || len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("private key: base64 ed25519 (flotila templates keygen)")
	}
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.PrivateKey(b), index)) + "\n"), nil
}
