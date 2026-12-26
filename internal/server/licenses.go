package server

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// License policy (app.LicensePolicy, a guardrail policy's "licenses"): the
// licenses of the packages in an app's image, from the SBOM the image scan
// keeps (sbom.go), against allow/deny lists of SPDX identifiers.
//
// When: an image new to the app (a create, an image change in putApp, a
// build in prepareBuild), not every save, as a license is fixed only by a
// new image and a policy added later must not block an env change.
// Violations now are listed per project (policyViolations), per app
// (GET /api/apps/{name}/licenses, CSV) and on the Security page
// (GET /api/scans/licenses). Only the app's own image is scanned, so
// sidecar images are not checked.
//
// No SBOM yet (scanning off, or the image not scanned yet): the policy's
// "missing" decides, default warn, so a scan that has not run never holds
// a deploy; deny refuses such image apps, and only warns for images
// flotila builds (a build is deployed before any scan can see it).

// licenseListMax: offending packages named in a message.
const licenseListMax = 10

// sbomCache reads each image's SBOM once per request (nil: none yet).
type sbomCache struct {
	s *Server
	m map[string]*store.SBOM
}

func (s *Server) newSBOMCache() *sbomCache { return &sbomCache{s: s, m: map[string]*store.SBOM{}} }

func (c *sbomCache) get(image string) (*store.SBOM, error) {
	if sb, ok := c.m[image]; ok {
		return sb, nil
	}
	sb, err := c.s.store.ScanPackages(image)
	if errors.Is(err, store.ErrNotFound) {
		sb, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.m[image] = sb
	return sb, nil
}

// licensePolicies are the policies with license rules that cover env.
func licensePolicies(ps []app.Policy, env string) []*app.Policy {
	var out []*app.Policy
	for i := range ps {
		if ps[i].Licenses != nil && ps[i].AppliesTo(env) {
			out = append(out, &ps[i])
		}
	}
	return out
}

// offendingPackages are the packages of sb the rules refuse.
func offendingPackages(lp *app.LicensePolicy, sb *store.SBOM) []store.Package {
	var out []store.Package
	for _, p := range sb.Packages {
		if !lp.Allows(p.Licenses) {
			out = append(out, p)
		}
	}
	return out
}

// licenseViolations checks image (built: flotila built it) against the
// license rules of ps that cover env. sb is its SBOM (nil: none yet).
func licenseViolations(ps []app.Policy, env, image string, built bool, sb *store.SBOM) app.Violations {
	var v app.Violations
	if image == "" {
		return v
	}
	for _, p := range licensePolicies(ps, env) {
		add := func(m string, deny bool) {
			m = p.Name + ": " + m
			if deny && !p.Warns() {
				v.Deny = append(v.Deny, m)
			} else {
				v.Warn = append(v.Warn, m)
			}
		}
		if sb == nil {
			switch p.Licenses.MissingMode() {
			case app.MissingAllow:
			case app.MissingDeny:
				if built {
					add(fmt.Sprintf("image %s has no SBOM yet: its licenses are checked after its first scan", image), false)
				} else {
					add(fmt.Sprintf("image %s has no SBOM yet: the license policy needs one; with image scanning on it is queued for a scan, deploy it again once scanned", image), true)
				}
			default:
				add(fmt.Sprintf("image %s has no SBOM yet: its licenses are not checked until it is scanned", image), false)
			}
			continue
		}
		bad := offendingPackages(p.Licenses, sb)
		if len(bad) == 0 {
			continue
		}
		var names []string
		for _, b := range bad[:min(len(bad), licenseListMax)] {
			// Package data comes from the image: kept short in messages
			// (they reach events and notifications).
			names = append(names, fmt.Sprintf("%s %s (%s)", truncate(b.Name, 80), truncate(b.Version, 40), truncate(strings.Join(app.LicenseNames(b.Licenses), ", "), 120)))
		}
		more := ""
		if len(bad) > licenseListMax {
			more = fmt.Sprintf(" and %d more", len(bad)-licenseListMax)
		}
		pl := "s"
		if len(bad) == 1 {
			pl = ""
		}
		add(fmt.Sprintf("image %s: %d package%s with licenses the policy does not allow: %s%s", image, len(bad), pl, strings.Join(names, "; "), more), true)
	}
	return v
}

// checkLicenses: a's image against the license rules, when it is new to
// the app (old: the stored record, nil for a new app). noSBOM: the rules
// apply and the image has no SBOM yet.
func (s *Server) checkLicenses(ps []app.Policy, a, old *app.App) (v app.Violations, noSBOM bool, err error) {
	if a.Image == "" || (old != nil && old.Image == a.Image) || len(licensePolicies(ps, a.Environment)) == 0 {
		return app.Violations{}, false, nil
	}
	sb, err := s.newSBOMCache().get(a.Image)
	if err != nil {
		return app.Violations{}, false, err
	}
	return licenseViolations(ps, a.Environment, a.Image, a.Source != nil, sb), sb == nil, nil
}

// queueLicenseScan: an image refused for want of an SBOM (missing: deny)
// is queued for a scan, so it can be deployed once scanned (the scan loop
// scans only what apps run, or what is asked for).
func (s *Server) queueLicenseScan(image string) {
	if set, err := s.store.ScanSettings(); err != nil || !set.Enabled {
		return
	}
	if err := s.queueScan(image, true); err != nil {
		slog.Warn("license policy: queue a scan", "image", image, "err", err)
	}
}

// planAppViolations: what a plan shows for an app change, license rules
// for a new image and non_root rules included (an SBOM that cannot be read is left out: the
// apply checks again).
func (s *Server) planAppViolations(ps []app.Policy, want, cur *app.App) app.Violations {
	v := appViolations(ps, want)
	if lic, _, err := s.checkLicenses(ps, want, cur); err == nil {
		v.Deny, v.Warn = append(v.Deny, lic.Deny...), append(v.Warn, lic.Warn...)
	}
	nr := s.checkNonRoot(context.Background(), ps, want)
	v.Deny, v.Warn = append(v.Deny, nr.Deny...), append(v.Warn, nr.Warn...)
	cv := s.appCapacity(context.Background(), ps, want, cur) // capacity.go
	v.Deny, v.Warn = append(v.Deny, cv.Deny...), append(v.Warn, cv.Warn...)
	if w, err := s.checkEnvSchema(want, cur); err != nil { // envschema.go
		v.Deny = append(v.Deny, err.Error())
	} else {
		v.Warn = append(v.Warn, w...)
	}
	return v
}

// planDBViolations: dbViolations and whether its servers fit (capacity.go).
func (s *Server) planDBViolations(ps []app.Policy, want, cur *app.Database) app.Violations {
	v := dbViolations(ps, want)
	cv := s.dbCapacity(context.Background(), ps, want, cur)
	v.Deny, v.Warn = append(v.Deny, cv.Deny...), append(v.Warn, cv.Warn...)
	return v
}

// licenseView is an app's license report (GET /api/apps/{name}/licenses).
type licenseView struct {
	App       string           `json:"app"`
	Project   string           `json:"project"`
	Image     string           `json:"image"`
	SBOM      bool             `json:"sbom"`
	Scanned   *time.Time       `json:"scanned,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Packages  int              `json:"packages"`
	Unknown   int              `json:"unknown"`
	Licenses  []licenseCount   `json:"licenses"`
	Policies  []string         `json:"policies"`
	Deny      []string         `json:"deny,omitempty"`
	Warn      []string         `json:"warn,omitempty"`
	List      []licensePackage `json:"list,omitempty"`
}

type licenseCount struct {
	License  string `json:"license"`
	Packages int    `json:"packages"`
}

// licensePackage is one package with its verdict: allowed, warned (only
// warn policies refuse it), denied; "" without license policies.
type licensePackage struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Licenses []string `json:"licenses"`
	PURL     string   `json:"purl,omitempty"`
	Target   string   `json:"target,omitempty"`
	Status   string   `json:"status,omitempty"`
	Refused  []string `json:"refused_by,omitempty"`
}

// licenseReport builds a's report (list: with each package).
func licenseReport(a *app.App, ps []app.Policy, sb *store.SBOM, list bool) licenseView {
	v := licenseView{App: a.ID, Project: a.Project, Image: a.Image, Licenses: []licenseCount{}, Policies: []string{}}
	lps := licensePolicies(ps, a.Environment)
	for _, p := range lps {
		v.Policies = append(v.Policies, p.Name)
	}
	viol := licenseViolations(ps, a.Environment, a.Image, a.Source != nil, sb)
	v.Deny, v.Warn = viol.Deny, viol.Warn
	if sb == nil {
		return v
	}
	t := sb.Scanned
	v.SBOM, v.Scanned, v.Truncated, v.Packages = true, &t, sb.Truncated, len(sb.Packages)
	counts := map[string]int{}
	for _, p := range sb.Packages {
		if len(p.Licenses) == 0 {
			v.Unknown++
		}
		for _, l := range app.LicenseNames(p.Licenses) {
			counts[l]++
		}
		if !list {
			continue
		}
		lp := licensePackage{Name: p.Name, Version: p.Version, Licenses: app.LicenseNames(p.Licenses), PURL: p.PURL, Target: p.Target}
		if len(lps) > 0 {
			lp.Status = "allowed"
			for _, pol := range lps {
				if pol.Licenses.Allows(p.Licenses) {
					continue
				}
				lp.Refused = append(lp.Refused, pol.Name)
				if !pol.Warns() {
					lp.Status = "denied"
				} else if lp.Status != "denied" {
					lp.Status = "warned"
				}
			}
		}
		v.List = append(v.List, lp)
	}
	for l, n := range counts {
		v.Licenses = append(v.Licenses, licenseCount{License: l, Packages: n})
	}
	slices.SortFunc(v.Licenses, func(a, b licenseCount) int {
		return cmp.Or(b.Packages-a.Packages, strings.Compare(a.License, b.License))
	})
	return v
}

// appLicenses: GET /api/apps/{name}/licenses[?format=csv] → the licenses
// of the app's image and what the license policies say about each package.
func (s *Server) appLicenses(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	ps, err := s.policiesFor(a.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var sb *store.SBOM
	if a.Image != "" {
		if sb, err = s.newSBOMCache().get(a.Image); err != nil {
			httpErr(w, 502, err)
			return
		}
	}
	csvOut := r.URL.Query().Get("format") == "csv"
	v := licenseReport(a, ps, sb, true)
	if !csvOut {
		writeJSON(w, v)
		return
	}
	if sb == nil {
		httpErr(w, 404, errors.New("no SBOM for the app's image yet: it is made by image scanning (Security)"))
		return
	}
	file := strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(a.ID) + "-licenses.csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, file))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	writeLicenseCSV(w, v)
}

// writeLicenseCSV writes a report's packages, one row per package.
func writeLicenseCSV(w http.ResponseWriter, v licenseView) {
	cw := csv.NewWriter(w)
	cw.Write([]string{"package", "version", "licenses", "status", "refused_by", "purl", "target", "image"})
	for _, p := range v.List {
		cw.Write(csvCells(p.Name, p.Version, strings.Join(p.Licenses, " | "), p.Status, strings.Join(p.Refused, " "), p.PURL, p.Target, v.Image))
	}
	cw.Flush()
}

// csvCells makes values safe for a spreadsheet: a cell starting with
// = + - @ (or a tab or carriage return) would be read as a formula, so it
// gets a leading quote (CSV/formula injection). Package names, versions
// and licenses come from the image, so from whoever built it.
func csvCells(vals ...string) []string {
	for i, s := range vals {
		if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
			vals[i] = "'" + s
		}
	}
	return vals
}

// scanLicenses: GET /api/scans/licenses → each app the caller sees: its
// image's licenses and what the license policies say (Security page).
func (s *Server) scanLicenses(w http.ResponseWriter, r *http.Request) {
	inUse, err := s.appImages()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	id := who(r)
	cache := s.newSBOMCache()
	pols := map[string][]app.Policy{}
	out := []licenseView{}
	for img, apps := range inUse {
		for _, a := range apps {
			if !id.sees(a.Project) {
				continue
			}
			ps, ok := pols[a.Project]
			if !ok {
				if ps, err = s.policiesFor(a.Project); err != nil {
					httpErr(w, 500, err)
					return
				}
				pols[a.Project] = ps
			}
			sb, err := cache.get(img)
			if err != nil {
				httpErr(w, 502, err)
				return
			}
			v := licenseReport(a, ps, sb, false)
			if len(v.Licenses) > 20 {
				v.Licenses = v.Licenses[:20]
			}
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b licenseView) int { return strings.Compare(a.App, b.App) })
	writeJSON(w, out)
}
