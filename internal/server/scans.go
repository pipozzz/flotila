package server

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Image scanning: one replica (lease) starts a Trivy batch job over the
// images that are due, reads its output when it finishes and stores a
// result per image. Apps show the result of their image; a new critical
// vulnerability notifies; an optional policy refuses deploying an image
// whose known result is too severe.

const (
	scanBatch       = 10               // images per scan job
	scanJobTimeout  = 90 * time.Minute // a job running longer is stopped
	scanErrorRetry  = time.Hour        // a failed scan is tried again after this
	scanKeepUnused  = 30 * 24 * time.Hour
	scanLeaseLength = 2 * time.Minute
)

// scanner overrides the scan command and image (tests use a fake).
type scanner struct {
	scanCmd   string
	scanImage string
}

// Scans runs on every replica; the one holding the lease does the work.
func (s *Server) Scans(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("scans", func() { s.scansOnce() })
		}
	}
}

func (s *Server) scansOnce() {
	if s.writable() != nil {
		return
	}
	set, err := s.store.ScanSettings()
	if err != nil {
		return
	}
	st, idx, err := s.store.ScanState()
	if err != nil {
		return
	}
	if !set.Enabled && st.Job == "" {
		return
	}
	now := time.Now().UTC()
	if held, err := s.store.TakeScansLease(replicaID, now, now.Add(scanLeaseLength)); err != nil || !held {
		return
	}
	if st.Job != "" {
		if !s.finishScan(st, set, now) {
			return // still running
		}
		st.Job, st.Images, st.Started = "", nil, time.Time{}
		if err := s.store.PutScanState(st, idx); err != nil {
			return
		}
		if st, idx, err = s.store.ScanState(); err != nil {
			return
		}
	}
	if !set.Enabled {
		return
	}
	images, err := s.dueImages(set, st, now)
	if err != nil || len(images) == 0 {
		return
	}
	id := render.ScanJobID(now)
	cfg, err := s.scanDockerConfig(images)
	if err != nil {
		slog.Warn("scans: registry credentials", "err", err)
		return
	}
	if err := s.store.PutVar(render.SystemNamespace, "nomad/jobs/"+id, map[string]string{"config": cfg}); err != nil {
		slog.Warn("scans: job variable", "err", err)
		return
	}
	insecure := false
	bo := s.buildOpts()
	for _, img := range images {
		if bo.Insecure && bo.Registry != "" && registry.Parse(img).Host == strings.SplitN(bo.Registry, "/", 2)[0] {
			insecure = true
		}
	}
	job := render.ScanJob(id, images, render.ScanOpts{Image: cmp.Or(s.scanImage, set.Image), Insecure: insecure,
		IgnoreUnfixed: set.IgnoreUnfixed, Scanner: s.scanCmd})
	if _, _, err := s.nomad.Jobs().Register(job, sysW); err != nil {
		slog.Warn("scans: register", "err", err)
		s.store.PutVar(render.SystemNamespace, "nomad/jobs/"+id, nil)
		return
	}
	st.Job, st.Images, st.Started = id, images, now
	st.Requested = slices.DeleteFunc(st.Requested, func(i string) bool { return slices.Contains(images, i) })
	if err := s.store.PutScanState(st, idx); err != nil {
		s.purgeJob(id, sysW) // someone else changed the state; try again later
		s.store.PutVar(render.SystemNamespace, "nomad/jobs/"+id, nil)
	}
}

// finishScan stores the results of a finished scan job and removes it; it
// reports false while the job still runs.
func (s *Server) finishScan(st *store.ScanState, set *store.ScanSettings, now time.Time) bool {
	job, _, err := s.nomad.Jobs().Info(st.Job, sysQ)
	gone := isNotFound(err)
	if err != nil && !gone {
		return false
	}
	timedOut := now.Sub(st.Started) > scanJobTimeout
	if !gone && job.Status != nil && *job.Status != "dead" && !timedOut {
		return false
	}
	results := map[string]*store.ScanResult{}
	failure := "the scan job did not finish"
	if timedOut {
		failure = "the scan took too long and was stopped"
	}
	if !gone {
		if allocs, _, err := s.nomad.Jobs().Allocations(st.Job, true, sysQ); err == nil && len(allocs) > 0 {
			// All rotations: the package lines (SBOMs) of a batch can
			// take several MiB.
			if al, _, err := s.nomad.Allocations().Info(allocs[0].ID, sysQ); err == nil {
				if out := s.logFiles(al, "scan", "stdout", 32<<20); len(out) > 0 {
					results = parseScanOutput(string(out))
				}
			}
			if failed(allocs[0]) {
				failure = s.drillError(allocs[0])
				if ts := allocs[0].TaskStates["scan"]; ts != nil {
					for _, e := range slices.Backward(ts.Events) {
						if e.DisplayMessage != "" {
							failure = "scan: " + e.DisplayMessage
							break
						}
					}
				}
			}
		} else if err == nil {
			failure = "the scan job was not placed on any node"
		}
		s.purgeJob(st.Job, sysW)
	}
	s.store.PutVar(render.SystemNamespace, "nomad/jobs/"+st.Job, nil)
	for _, img := range st.Images {
		r := results[img]
		if r == nil {
			r = &store.ScanResult{Image: img, Error: failure}
		}
		r.Scanned = now
		prev, _ := s.store.ScanResult(img)
		if r.Error != "" && prev != nil && prev.Error == "" {
			// Keep the last good result; note the error.
			prev.Error, prev.NewCritical = r.Error, nil
			r = prev
			r.Scanned = now
		} else if r.Error == "" {
			r.NewCritical = newCritical(prev, r)
		}
		if err := s.store.PutScanResult(r); err != nil {
			slog.Warn("scans: store result", "image", img, "err", err)
		}
	}
	return true
}

// newCritical lists the critical vulnerabilities of r that prev did not have.
func newCritical(prev, r *store.ScanResult) []string {
	old := map[string]bool{}
	if prev != nil {
		for _, v := range prev.Vulns {
			old[v.ID] = true
		}
	}
	var out []string
	for _, v := range r.Vulns {
		if v.Severity == "CRITICAL" && !old[v.ID] && !slices.Contains(out, v.ID) {
			out = append(out, v.ID)
		}
	}
	return out
}

// parseScanOutput reads the scan job's output (see render/scan.go).
func parseScanOutput(out string) map[string]*store.ScanResult {
	res := map[string]*store.ScanResult{}
	var cur *store.ScanResult
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimRight(l, "\r")
		switch {
		case strings.HasPrefix(l, "@@scan "):
			cur = &store.ScanResult{Image: strings.TrimSpace(l[7:]), Counts: map[string]int{}, Vulns: []store.Vuln{}}
		case cur == nil:
		case strings.HasPrefix(l, "@@count "):
			f := strings.Fields(l[8:])
			if len(f) == 2 {
				n, _ := strconv.Atoi(f[1])
				cur.Counts[f[0]] = n
			}
		case strings.HasPrefix(l, "V\t"):
			f := strings.SplitN(l, "\t", 8)
			if len(f) < 7 || len(cur.Vulns) >= store.ScanVulnsMax {
				continue
			}
			v := store.Vuln{ID: f[1], Severity: f[2], Package: f[3], Installed: f[4], Fixed: f[5], Target: f[6]}
			if len(f) == 8 {
				v.Title = strings.TrimSpace(f[7])
			}
			cur.Vulns = append(cur.Vulns, v)
		case strings.HasPrefix(l, "@@pkgs "):
			cur.PackageCount, _ = strconv.Atoi(strings.TrimSpace(l[7:]))
			if cur.Packages == nil {
				cur.Packages = []store.Package{}
			}
		case strings.HasPrefix(l, "P\t"):
			f := strings.SplitN(l, "\t", 6)
			if len(f) < 3 || len(cur.Packages) >= render.ScanPackagesMax {
				continue
			}
			pk := store.Package{Name: f[1], Version: f[2]}
			if len(f) > 3 {
				pk.PURL = f[3]
			}
			if len(f) > 4 {
				pk.Target = f[4]
			}
			if len(f) > 5 && strings.TrimSpace(f[5]) != "" {
				pk.Licenses = strings.Split(strings.TrimSpace(f[5]), ",")
			}
			cur.Packages = append(cur.Packages, pk)
		case strings.HasPrefix(l, "@@ok "):
			if strings.TrimSpace(l[5:]) == cur.Image {
				res[cur.Image] = cur
			}
			cur = nil
		case strings.HasPrefix(l, "@@error "):
			msg := strings.TrimSpace(strings.TrimPrefix(l[8:], cur.Image))
			if msg == "" {
				msg = "the scan failed"
			}
			res[cur.Image] = &store.ScanResult{Image: cur.Image, Error: msg}
			cur = nil
		}
	}
	return res
}

// appImages maps each image apps run to those apps.
func (s *Server) appImages() (map[string][]*app.App, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := map[string][]*app.App{}
	for _, n := range names {
		if a, err := s.store.Get(n); err == nil && a.Image != "" {
			out[a.Image] = append(out[a.Image], a)
		}
	}
	return out, nil
}

// dueImages picks the next images to scan (pickDue). It also forgets
// results of images no app has run for a while.
func (s *Server) dueImages(set *store.ScanSettings, st *store.ScanState, now time.Time) ([]string, error) {
	inUse, err := s.appImages()
	if err != nil {
		return nil, err
	}
	results, err := s.store.ListScanResults()
	if err != nil {
		return nil, err
	}
	have := map[string]*store.ScanResult{}
	for _, r := range results {
		have[r.Image] = r
		if _, used := inUse[r.Image]; !used && now.Sub(r.Scanned) > scanKeepUnused {
			s.store.DeleteScanResult(r.Image)
		}
	}
	rescan := time.Duration(cmp.Or(max(set.RescanHours, 0), 24)) * time.Hour
	return pickDue(st.Requested, inUse, have, rescan, now), nil
}

// pickDue orders the images to scan: requested ones an app runs, those
// never scanned, requested ones no app runs yet (queueScan: an image a
// license policy refused without an SBOM; after the never-scanned ones so
// refused deploys cannot starve the apps' first scans), then the oldest
// results; at most scanBatch.
func pickDue(requested []string, inUse map[string][]*app.App, have map[string]*store.ScanResult, rescan time.Duration, now time.Time) []string {
	var due, unused []string
	for _, img := range requested {
		if _, used := inUse[img]; !used {
			if !slices.Contains(unused, img) {
				unused = append(unused, img)
			}
		} else if !slices.Contains(due, img) {
			due = append(due, img)
		}
	}
	var never, old []string
	for img := range inUse {
		r := have[img]
		switch {
		case slices.Contains(due, img):
		case r == nil:
			never = append(never, img)
		case r.Error != "" && now.Sub(r.Scanned) > scanErrorRetry, now.Sub(r.Scanned) > rescan:
			old = append(old, img)
		}
	}
	slices.Sort(never)
	slices.SortFunc(old, func(a, b string) int { return have[a].Scanned.Compare(have[b].Scanned) })
	due = append(append(append(due, never...), unused...), old...)
	return due[:min(len(due), scanBatch)]
}

// scanDockerConfig is a docker config.json with the credentials of the
// images' registries.
func (s *Server) scanDockerConfig(images []string) (string, error) {
	auths := map[string]map[string]string{}
	for _, img := range images {
		items, err := s.pullAuthItems(img)
		if err != nil {
			return "", err
		}
		if items == nil {
			continue
		}
		host := registry.Parse(img).Host
		auths[host] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(items["username"] + ":" + items["password"]))}
	}
	b, err := json.Marshal(map[string]any{"auths": auths})
	return string(b), err
}

// scanBlocked refuses an image whose known scan result reaches the
// policy's severity. Images not scanned yet pass.
func (s *Server) scanBlocked(image string) error {
	if image == "" {
		return nil
	}
	set, err := s.store.ScanSettings()
	if err != nil || !set.Enabled || set.BlockSeverity == "" {
		return nil
	}
	r, err := s.store.ScanResult(image)
	if err != nil || r.Counts == nil {
		return nil
	}
	limit := store.SeverityRank(set.BlockSeverity)
	var found []string
	for _, sev := range store.Severities[:limit+1] {
		if n := r.Counts[sev]; n > 0 {
			found = append(found, fmt.Sprintf("%d %s", n, strings.ToLower(sev)))
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("image %s has known vulnerabilities (%s); the scanning policy blocks %s or worse",
		image, strings.Join(found, ", "), strings.ToLower(set.BlockSeverity))
}

// scanEvents are the scans since from that found new critical
// vulnerabilities, once per app running the image.
func (s *Server) scanEvents(from time.Time) []event {
	results, err := s.store.ListScanResults()
	if err != nil {
		return nil
	}
	var inUse map[string][]*app.App
	var out []event
	for _, r := range results {
		if len(r.NewCritical) == 0 || r.Scanned.Before(from) {
			continue
		}
		if inUse == nil {
			if inUse, err = s.appImages(); err != nil {
				return nil
			}
		}
		ids := r.NewCritical
		more := ""
		if len(ids) > 5 {
			ids, more = ids[:5], fmt.Sprintf(" and %d more", len(r.NewCritical)-5)
		}
		noun := "vulnerabilities"
		if len(r.NewCritical) == 1 {
			noun = "vulnerability"
		}
		for _, a := range inUse[r.Image] {
			out = append(out, event{Key: fmt.Sprintf("scan/%s/%s/%d", a.ID, r.Image, r.Scanned.Unix()), Event: "vulnerabilities_found",
				Name: a.ID, Project: a.Project, Time: r.Scanned,
				Detail: fmt.Sprintf("%d new critical %s in %s: %s%s", len(r.NewCritical), noun, r.Image, strings.Join(ids, ", "), more)})
		}
	}
	return out
}

// API

type scanningView struct {
	store.ScanSettings
	DefaultImage string    `json:"default_image"`
	Job          string    `json:"job,omitempty"`
	Scanning     []string  `json:"scanning,omitempty"`
	Started      time.Time `json:"started,omitzero"`
	Requested    []string  `json:"requested,omitempty"`
}

func (s *Server) getScanning(w http.ResponseWriter, r *http.Request) {
	set, err := s.store.ScanSettings()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	st, _, _ := s.store.ScanState()
	v := scanningView{ScanSettings: *set, DefaultImage: render.DefaultScanImage}
	if st != nil {
		v.Job, v.Scanning, v.Started, v.Requested = st.Job, st.Images, st.Started, st.Requested
	}
	if v.RescanHours == 0 {
		v.RescanHours = 24
	}
	writeJSON(w, v)
}

func (s *Server) putScanning(w http.ResponseWriter, r *http.Request) {
	var set store.ScanSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&set); err != nil {
		httpErr(w, 400, err)
		return
	}
	set.Image = strings.TrimSpace(set.Image)
	set.BlockSeverity = strings.ToUpper(strings.TrimSpace(set.BlockSeverity))
	if set.BlockSeverity != "" && !slices.Contains(store.Severities[:4], set.BlockSeverity) {
		httpErr(w, 422, errors.New("block_severity: one of CRITICAL, HIGH, MEDIUM, LOW, or empty"))
		return
	}
	if set.RescanHours < 0 || set.RescanHours > 24*30 {
		httpErr(w, 422, errors.New("rescan_hours: 1-720 (0 = 24)"))
		return
	}
	if strings.ContainsAny(set.Image, " \t\n\"'") {
		httpErr(w, 422, errors.New("image: not a valid image reference"))
		return
	}
	if err := s.store.PutScanSettings(&set); err != nil {
		httpErr(w, 502, err)
		return
	}
	s.getScanning(w, r)
}

// scanSummary is one app's line in GET /api/scans.
type scanSummary struct {
	App     string         `json:"app"`
	Project string         `json:"project"`
	Image   string         `json:"image"`
	Scanned *time.Time     `json:"scanned"`
	Counts  map[string]int `json:"counts,omitempty"`
	Worst   string         `json:"worst,omitempty"`
	Error   string         `json:"error,omitempty"`
}

func (s *Server) listScans(w http.ResponseWriter, r *http.Request) {
	inUse, err := s.appImages()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	id := who(r)
	out := []scanSummary{}
	for img, apps := range inUse {
		var res *store.ScanResult
		for _, a := range apps {
			if !id.sees(a.Project) {
				continue
			}
			if res == nil {
				if res, _ = s.store.ScanResult(img); res == nil {
					res = &store.ScanResult{}
				}
			}
			sum := scanSummary{App: a.ID, Project: a.Project, Image: img, Counts: res.Counts, Error: res.Error}
			if !res.Scanned.IsZero() {
				t := res.Scanned
				sum.Scanned, sum.Worst = &t, res.Worst()
			}
			out = append(out, sum)
		}
	}
	slices.SortFunc(out, func(a, b scanSummary) int { return strings.Compare(a.App, b.App) })
	writeJSON(w, out)
}

func (s *Server) getAppScan(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	set, _ := s.store.ScanSettings()
	st, _, _ := s.store.ScanState()
	out := map[string]any{"image": a.Image, "enabled": set != nil && set.Enabled, "result": nil,
		"queued": st != nil && (slices.Contains(st.Requested, a.Image) || slices.Contains(st.Images, a.Image))}
	if set != nil && set.BlockSeverity != "" {
		out["block_severity"] = set.BlockSeverity
	}
	if a.Image != "" {
		if res, err := s.store.ScanResult(a.Image); err == nil {
			out["result"] = res
			out["worst"] = res.Worst()
		}
	}
	writeJSON(w, out)
}

// scanRequestMax caps the images waiting for a scan on request.
const scanRequestMax = 100

// errScanQueueFull: too many images no app runs wait for a scan.
var errScanQueueFull = errors.New("too many images wait for a scan; try again later")

// queueScan asks for a scan of image on the next round (also an image no
// app runs yet: the license policy's missing: deny needs its SBOM first).
// capped: image is not an app's, so it counts against scanRequestMax (an
// app's own image is always queued).
func (s *Server) queueScan(image string, capped bool) error {
	for range 5 {
		st, idx, err := s.store.ScanState()
		if err != nil {
			return err
		}
		if slices.Contains(st.Requested, image) || slices.Contains(st.Images, image) {
			return nil
		}
		if capped && len(st.Requested) >= scanRequestMax {
			return errScanQueueFull
		}
		st.Requested = append(st.Requested, image)
		if err := s.store.PutScanState(st, idx); err == nil {
			return nil
		}
	}
	return errors.New("the scan state keeps changing; try again")
}

// scanApp asks for a scan of the app's image on the next round.
func (s *Server) scanApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if a.Image == "" {
		httpErr(w, 409, errors.New("the app has no image yet"))
		return
	}
	if set, err := s.store.ScanSettings(); err != nil || !set.Enabled {
		httpErr(w, 409, errors.New("image scanning is off (Edge → Image scanning, or PUT /api/scanning)"))
		return
	}
	if err := s.queueScan(a.Image, false); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]string{"image": a.Image, "status": "queued"})
}
