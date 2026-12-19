package server

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// SBOMs: the scan job lists each image's packages next to its
// vulnerabilities (render/scan.go); they are stored per image
// (store.ScanPackages) and served as a list, as CycloneDX for download, and
// searched across the apps a caller sees ("which apps ship openssl 3.0?").

// appPackages: GET /api/apps/{name}/packages → the SBOM of the app's image.
func (s *Server) appPackages(w http.ResponseWriter, r *http.Request) {
	sb, ok := s.imageSBOM(w, r.PathValue("name"), "")
	if !ok {
		return
	}
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q"))); q != "" {
		sb.Packages = slices.DeleteFunc(sb.Packages, func(p store.Package) bool { return !matchPackage(p, q) })
	}
	writeJSON(w, sb)
}

// appSBOM: GET /api/apps/{name}/sbom and /api/apps/{name}/builds/{id}/sbom
// → CycloneDX JSON of the app's (or the build's) image.
func (s *Server) appSBOM(w http.ResponseWriter, r *http.Request) {
	name, build := r.PathValue("name"), r.PathValue("id")
	image := ""
	if build != "" {
		bs, err := s.builds(name)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		for _, b := range bs {
			if b.ID == build {
				image = b.Image
			}
		}
		if image == "" {
			httpErr(w, 404, errors.New("build not found"))
			return
		}
	}
	sb, ok := s.imageSBOM(w, name, image)
	if !ok {
		return
	}
	file := strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(sb.Image) + ".cdx.json"
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, file))
	w.Header().Set("Content-Type", "application/vnd.cyclonedx+json")
	writeJSON(w, cycloneDX(sb))
}

// imageSBOM loads the SBOM of an app's image (or of image, one of its builds').
func (s *Server) imageSBOM(w http.ResponseWriter, name, image string) (*store.SBOM, bool) {
	a, err := s.store.Get(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	if image == "" {
		image = a.Image
	}
	if image == "" {
		httpErr(w, 404, errors.New("the app has no image yet"))
		return nil, false
	}
	sb, err := s.store.ScanPackages(image)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("no SBOM for %s yet: it is made by image scanning (Security)", image))
		return nil, false
	} else if err != nil {
		httpErr(w, 502, err)
		return nil, false
	}
	return sb, true
}

func matchPackage(p store.Package, q string) bool {
	name, ver, _ := strings.Cut(q, "@")
	if !strings.Contains(strings.ToLower(p.Name), name) && !strings.Contains(strings.ToLower(p.PURL), name) {
		return false
	}
	return ver == "" || strings.HasPrefix(strings.ToLower(p.Version), ver)
}

type packageHit struct {
	App     string          `json:"app"`
	Project string          `json:"project"`
	Image   string          `json:"image"`
	Matches []store.Package `json:"packages"`
}

// searchPackages: GET /api/scans/packages?q=name[@version prefix] → the
// apps (that the caller sees) whose image has a matching package.
func (s *Server) searchPackages(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(q) < 2 {
		httpErr(w, 422, errors.New("q: at least 2 characters (name, or name@version)"))
		return
	}
	inUse, err := s.appImages()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	id := who(r)
	out := []packageHit{}
	for img, apps := range inUse {
		var matches []store.Package
		loaded := false
		for _, a := range apps {
			if !id.sees(a.Project) {
				continue
			}
			if !loaded {
				loaded = true
				if sb, err := s.store.ScanPackages(img); err == nil {
					for _, p := range sb.Packages {
						if matchPackage(p, q) && len(matches) < 50 {
							matches = append(matches, p)
						}
					}
				}
			}
			if len(matches) > 0 {
				out = append(out, packageHit{App: a.ID, Project: a.Project, Image: img, Matches: matches})
			}
		}
	}
	slices.SortFunc(out, func(a, b packageHit) int { return strings.Compare(a.App, b.App) })
	writeJSON(w, out)
}

// cycloneDX renders an SBOM as a CycloneDX 1.5 document.
func cycloneDX(sb *store.SBOM) map[string]any {
	comps := make([]map[string]any, 0, len(sb.Packages))
	seen := map[string]bool{}
	for _, p := range sb.Packages {
		ref := p.PURL
		if ref == "" {
			ref = p.Name + "@" + p.Version
		}
		if seen[ref] {
			continue // the same package found in two targets
		}
		seen[ref] = true
		c := map[string]any{"type": "library", "bom-ref": ref, "name": p.Name, "version": p.Version}
		if p.PURL != "" {
			c["purl"] = p.PURL
		}
		if len(p.Licenses) > 0 {
			var ls []map[string]any
			for _, l := range p.Licenses {
				ls = append(ls, map[string]any{"license": map[string]string{"name": l}})
			}
			c["licenses"] = ls
		}
		if p.Target != "" {
			c["properties"] = []map[string]string{{"name": "flotila:target", "value": p.Target}}
		}
		comps = append(comps, c)
	}
	var u [16]byte
	rand.Read(u[:])
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	meta := map[string]any{
		"timestamp": sb.Scanned.UTC().Format(time.RFC3339),
		"tools":     map[string]any{"components": []map[string]string{{"type": "application", "name": "flotila", "version": Version}}},
		"component": map[string]string{"type": "container", "bom-ref": sb.Image, "name": sb.Image},
	}
	if sb.Truncated {
		meta["properties"] = []map[string]string{{"name": "flotila:truncated", "value": "true"}}
	}
	return map[string]any{
		"bomFormat":    "CycloneDX",
		"specVersion":  "1.5",
		"serialNumber": fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:]),
		"version":      1,
		"metadata":     meta,
		"components":   comps,
	}
}
