package server

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// fakeScanner prints vulnerability lines like the Trivy template does;
// images with "bad" in the name have critical ones, "broken" fails.
const fakeScanner = `case "$img" in
  *broken*) echo "unable to pull $img" >&2; exit 1 ;;
  *bad*) printf 'V\tCVE-2024-0001\tCRITICAL\topenssl\t3.0.1\t3.0.9\tdebian 12\tbuffer overflow\n'
         printf 'V\tCVE-2024-0002\tHIGH\tzlib\t1.2\t\tdebian 12\tsomething\n'
         printf 'V\tCVE-2024-0003\tLOW\tbash\t5.1\t5.2\tdebian 12\tminor\n'
         printf 'P\topenssl\t3.0.1\tpkg:deb/debian/openssl@3.0.1\tdebian 12\tApache-2.0\n'
         printf 'P\tzlib\t1.2\t\tdebian 12\tZlib,MIT\n' ;;
  *) : ;;
esac`

// The job's script, run by a local shell over the fake scanner, prints
// what parseScanOutput reads.
func TestScanScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	job := render.ScanJob("flotila-scan-1", []string{"nginx:bad", "nginx:good", "x/broken:1"}, render.ScanOpts{Scanner: fakeScanner})
	task := job.TaskGroups[0].Tasks[0]
	script := strings.ReplaceAll(task.Config["args"].([]string)[0], "$${", "${")
	cmd := exec.Command(sh, "-c", script)
	cmd.Env = []string{"IMAGES=" + task.Env["IMAGES"], "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	res := parseScanOutput(string(out))
	bad := res["nginx:bad"]
	if bad == nil || bad.Counts["CRITICAL"] != 1 || bad.Counts["HIGH"] != 1 || bad.Counts["LOW"] != 1 || len(bad.Vulns) != 3 ||
		bad.Vulns[0].ID != "CVE-2024-0001" || bad.Vulns[0].Fixed != "3.0.9" || bad.Vulns[1].Fixed != "" || bad.Worst() != "CRITICAL" {
		t.Fatalf("bad: %+v\n%s", bad, out)
	}
	if bad.PackageCount != 2 || len(bad.Packages) != 2 || bad.Packages[0].PURL != "pkg:deb/debian/openssl@3.0.1" ||
		bad.Packages[1].PURL != "" || len(bad.Packages[1].Licenses) != 2 {
		t.Fatalf("packages: %+v", bad.Packages)
	}
	if g := res["nginx:good"]; g == nil || g.Worst() != "" || g.Error != "" || g.Packages == nil || len(g.Packages) != 0 {
		t.Fatalf("good: %+v", g)
	}
	if b := res["x/broken:1"]; b == nil || !strings.Contains(b.Error, "unable to pull") {
		t.Fatalf("broken: %+v", b)
	}
	if !strings.Contains(task.Env["TPL"], "{{ .VulnerabilityID }}") || task.Env["DOCKER_CONFIG"] == "" {
		t.Fatalf("env: %v", task.Env)
	}
}

func TestParseScanOutputLimits(t *testing.T) {
	var b strings.Builder
	b.WriteString("noise\n@@scan a:1\n@@count CRITICAL 400\n")
	for range store.ScanVulnsMax + 20 {
		b.WriteString("V\tCVE-1\tCRITICAL\tp\t1\t2\tt\n") // no title column
	}
	b.WriteString("@@ok a:1\n@@scan b:1\nV\tCVE-2\tHIGH\tp\t1\t2\tt\ttitle\n") // b never finished
	res := parseScanOutput(b.String())
	if a := res["a:1"]; a == nil || len(a.Vulns) != store.ScanVulnsMax || a.Counts["CRITICAL"] != 400 {
		t.Fatalf("a: %+v", a)
	}
	if _, ok := res["b:1"]; ok {
		t.Fatal("an unfinished image has a result")
	}
}

func TestNewCritical(t *testing.T) {
	prev := &store.ScanResult{Vulns: []store.Vuln{{ID: "CVE-1", Severity: "CRITICAL"}}}
	r := &store.ScanResult{Vulns: []store.Vuln{{ID: "CVE-1", Severity: "CRITICAL"}, {ID: "CVE-2", Severity: "CRITICAL"},
		{ID: "CVE-2", Severity: "CRITICAL"}, {ID: "CVE-3", Severity: "HIGH"}}}
	if got := newCritical(prev, r); len(got) != 1 || got[0] != "CVE-2" {
		t.Fatalf("got %v", got)
	}
	if got := newCritical(nil, r); len(got) != 2 {
		t.Fatalf("first scan: %v", got)
	}
}

func TestCycloneDX(t *testing.T) {
	sb := &store.SBOM{Image: "acme/web:1", Scanned: time.Unix(0, 0), Packages: []store.Package{
		{Name: "openssl", Version: "3.0.1", PURL: "pkg:deb/debian/openssl@3.0.1", Target: "debian", Licenses: []string{"Apache-2.0"}},
		{Name: "openssl", Version: "3.0.1", PURL: "pkg:deb/debian/openssl@3.0.1", Target: "other"},
		{Name: "left-pad", Version: "1.0.0"},
	}}
	doc := cycloneDX(sb)
	b, _ := json.Marshal(doc)
	var back struct {
		BomFormat, SpecVersion, SerialNumber string
		Components                           []struct {
			Name, Version, Purl string
			Ref                 string `json:"bom-ref"`
		}
	}
	json.Unmarshal(b, &back)
	if back.BomFormat != "CycloneDX" || back.SpecVersion != "1.5" || !strings.HasPrefix(back.SerialNumber, "urn:uuid:") || len(back.SerialNumber) != 45 ||
		len(back.Components) != 2 || back.Components[1].Ref != "left-pad@1.0.0" || back.Components[0].Purl == "" {
		t.Fatalf("cyclonedx: %s", b)
	}
	if !matchPackage(sb.Packages[0], "openssl@3.0") || matchPackage(sb.Packages[0], "openssl@1") || !matchPackage(sb.Packages[0], "deb/debian") {
		t.Fatal("matchPackage")
	}
}
