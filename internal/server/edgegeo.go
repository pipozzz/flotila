package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
)

// Country rules at the edge (app.Geo): the edge job's variables geo_db_url
// and geo_db_sha256 make its caddy task download a MaxMind-format country
// database (a Nomad artifact) and set the task meta flotila_geo = "1",
// which the template needs before it renders a service's flotila_geo
// (deploy/jobs/edge.nomad.hcl). Set from the Edge page (PUT
// /api/edge/settings), which re-registers the edge job.

// minGeoEdgeImage is the first edge image with caddy-maxmind-geolocation
// (deploy/caddy/VERSION).
var minGeoEdgeImage = [3]int{2, 11, 7}

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// geoDBMax caps the download the control plane checks (a country
// database is a few MB).
const geoDBMax = 256 << 20

// geoDownload is the client the database is checked with (tests swap it).
var geoDownload = func() *http.Client { return netguard.Private.Client(2 * time.Minute) }

// edgeGeo is the running edge job's country database: the artifact's
// URL and checksum, and whether its template knows the rules (on).
type edgeGeo struct {
	URL    string `json:"geo_db_url"`
	SHA256 string `json:"geo_db_sha256"`
	On     bool   `json:"geo"`
	// Month: the file is DB-IP's of this month (2026-12), which flotila
	// keeps current (edgegeo_dbip.go).
	Month string `json:"geo_db_month,omitempty"`
}

func jobGeo(job *api.Job) edgeGeo {
	var g edgeGeo
	if job == nil {
		return g
	}
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			if t.Name != "caddy" {
				continue
			}
			g.On = t.Meta["flotila_geo"] == "1"
			for _, a := range t.Artifacts {
				if a.RelativeDest != nil && strings.HasSuffix(*a.RelativeDest, "geo/country.mmdb") {
					g.URL = deref(a.GetterSource)
					g.SHA256 = strings.TrimPrefix(a.GetterOptions["checksum"], "sha256:")
				}
			}
		}
	}
	if !g.On {
		g.URL, g.SHA256 = "", ""
	}
	g.Month = dbipMonth(g.URL)
	return g
}

var errNoGeoDB = errors.New("geo: the edge has no country database; an admin turns one on at the Edge page (Country database), one click")

// edgeKnowsGeo: a save that adds or changes country rules needs the
// edge's database (an edge job without it would refuse everyone for an
// allow list, or not know the rules at all).
func (s *Server) edgeKnowsGeo() error {
	job, _, err := s.nomad.Jobs().Info(edgeJob, &api.QueryOptions{Namespace: "default"})
	if isNotFound(err) {
		return errNoGeoDB
	}
	if err != nil {
		return fmt.Errorf("geo: the edge job: %w", err)
	}
	if !jobGeo(job).On {
		return errNoGeoDB
	}
	return nil
}

// checkGeoURL refuses what the edge's download cannot read as one file.
func checkGeoURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return errors.New("geo_db_url: an http(s) URL without credentials")
	}
	p := strings.ToLower(u.Path)
	for _, ext := range []string{".tar.gz", ".tgz", ".zip", ".tar", ".bz2", ".tbz2", ".xz", ".txz", ".zst", ".tzst"} {
		if strings.HasSuffix(p, ext) {
			return errors.New("geo_db_url: the .mmdb file itself (or .mmdb.gz), not an archive; extract it and host the .mmdb")
		}
	}
	if strings.HasSuffix(p, ".gz") && !strings.HasSuffix(u.Path, ".gz") {
		return errors.New("geo_db_url: write the .gz suffix in lower case (the edge's download only unpacks .gz)")
	}
	if u.RawQuery != "" && strings.Contains(u.RawQuery, "archive=") {
		return errors.New("geo_db_url: no archive= parameter")
	}
	return netguard.Private.CheckURL(raw)
}

// mmdbMarker starts the metadata section of a MaxMind DB file, within
// its last 128 KiB.
var mmdbMarker = []byte("\xab\xcd\xefMaxMind.com")

// verifyGeoDB downloads the file and checks its SHA-256.
func verifyGeoDB(ctx context.Context, raw, sum string) error {
	got, err := fetchGeoDB(ctx, raw)
	if err == nil && got != sum {
		err = fmt.Errorf("geo_db_sha256: the file's SHA-256 is %s", got)
	}
	return err
}

// fetchGeoDB downloads the file as the edge will, checks that it is (or,
// .gz, unpacks to) a MaxMind DB file and returns its SHA-256.
func fetchGeoDB(ctx context.Context, raw string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	res, err := geoDownload().Do(req)
	if err != nil {
		return "", fmt.Errorf("geo_db_url: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("geo_db_url: %w (404)", errGeoGone)
	}
	if res.StatusCode != 200 {
		return "", fmt.Errorf("geo_db_url: answered %s", res.Status)
	}
	h := sha256.New()
	body := io.TeeReader(io.LimitReader(res.Body, geoDBMax+1), h)
	var r io.Reader = body
	// As Nomad's downloader (go-getter) decides: the path's suffix, case
	// and all (checkGeoURL refuses other spellings).
	u, _ := url.Parse(raw)
	gz := u != nil && strings.HasSuffix(u.Path, ".gz")
	if gz {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return "", errors.New("geo_db_url: not a gzip file")
		}
		r = io.LimitReader(zr, geoDBMax)
	}
	tail, n, err := lastBytes(r, 128<<10)
	if err != nil {
		return "", fmt.Errorf("geo_db_url: reading it: %w", err)
	}
	if _, err := io.Copy(io.Discard, body); err != nil { // the rest of a .gz
		return "", fmt.Errorf("geo_db_url: reading it: %w", err)
	}
	if n > geoDBMax {
		return "", fmt.Errorf("geo_db_url: larger than %d MiB", geoDBMax>>20)
	}
	if !bytes.Contains(tail, mmdbMarker) {
		return "", errors.New("geo_db_url: not a MaxMind DB (.mmdb) file")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var errGeoGone = errors.New("there is no file at the URL")

// lastBytes reads r to the end and keeps its last max bytes.
func lastBytes(r io.Reader, max int) ([]byte, int64, error) {
	buf := make([]byte, 0, 2*max)
	chunk := make([]byte, 32<<10)
	var total int64
	for {
		k, err := r.Read(chunk)
		total += int64(k)
		buf = append(buf, chunk[:k]...)
		if len(buf) > 2*max-len(chunk) {
			buf = append(buf[:0], buf[len(buf)-max:]...)
		}
		if err == io.EOF {
			return buf, total, nil
		}
		if err != nil {
			return nil, total, err
		}
	}
}

// geoUsers: services with country rules ("app/service", at most n).
func (s *Server) geoUsers(n int) ([]string, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range names {
		a, err := s.store.Get(id)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			if sv.Geo.Edge() != "" && len(out) < n {
				out = append(out, a.ID+"/"+sv.Name)
			}
		}
	}
	return out, nil
}

// setEdgeGeo checks the database and registers the edge job with it
// (url "": without one). The code is the HTTP status of an error.
func (s *Server) setEdgeGeo(ctx context.Context, rawURL, sum, by string) (int, error) {
	rawURL, sum = strings.TrimSpace(rawURL), strings.ToLower(strings.TrimSpace(sum))
	c, _ := componentByKey("edge")
	job := s.installedJob(c)
	if job == nil {
		return 409, errors.New("geo_db_url: install the edge first")
	}
	cur := jobGeo(job)
	if rawURL == "" {
		sum = ""
		if cur.URL == "" {
			return 0, nil
		}
		users, err := s.geoUsers(5)
		if err != nil {
			return 500, err
		}
		if len(users) > 0 {
			return 409, fmt.Errorf("geo_db_url: services have country rules (%s); remove them first, or an allow list would refuse everyone", strings.Join(users, ", "))
		}
	} else {
		if err := checkGeoURL(rawURL); err != nil {
			return 422, err
		}
		if !sha256Re.MatchString(sum) {
			return 422, errors.New("geo_db_sha256: the file's SHA-256 (64 hex characters)")
		}
		if rawURL == cur.URL && sum == cur.SHA256 {
			return 0, nil
		}
		if err := verifyGeoDB(ctx, rawURL, sum); err != nil {
			return 422, err
		}
	}
	src := componentFile(c)
	if src == "" {
		return 409, fmt.Errorf("%s cannot be installed from here", c.Title)
	}
	p, code, err := s.componentJob(c, src, map[string]string{"geo_db_url": rawURL, "geo_db_sha256": sum})
	if err != nil {
		return code, err
	}
	if rawURL != "" && !geoImageOK(jobImages(p.job)) {
		return 409, errors.New("geo_db_url: the edge image predates country rules; update the edge on the Components page first")
	}
	if _, err := s.registerComponent(p, by); err != nil {
		return 502, err
	}
	return 0, nil
}

// geoImageOK: the edge runs a versioned image with the module (custom
// tags are trusted).
func geoImageOK(images []string) bool {
	for _, img := range images {
		m := edgeTagRe.FindStringSubmatch(img)
		if m == nil || !strings.Contains(img, "flotila-caddy") {
			continue
		}
		for i := range 3 {
			n, _ := strconv.Atoi(m[i+1])
			if n != minGeoEdgeImage[i] {
				return n > minGeoEdgeImage[i]
			}
		}
	}
	return true
}

// geoChanged reports whether a save adds or changes country rules.
func geoChanged(a, old *app.App) bool { return app.GeoChanged(a, old) }
