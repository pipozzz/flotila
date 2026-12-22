package server

import (
	"encoding/csv"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func licSBOM() *store.SBOM {
	return &store.SBOM{Image: "ghcr.io/acme/web:1", Scanned: time.Unix(1700000000, 0), Packages: []store.Package{
		{Name: "musl", Version: "1.2", Licenses: []string{"MIT"}},
		{Name: "readline", Version: "8.2", Licenses: []string{"GPL-3.0-only"}},
		{Name: "dual", Version: "1", Licenses: []string{"MIT OR GPL-3.0-only"}},
		{Name: "mystery", Version: "0.1"},
		{Name: "=HYPERLINK(\"http://evil\")", Version: "+1", Licenses: []string{"@SUM(A1)"}, Target: "-x"},
	}}
}

func TestLicenseViolations(t *testing.T) {
	ps := []app.Policy{
		{Name: "no-gpl", Licenses: &app.LicensePolicy{Deny: []string{"GPL-3.0-only"}}},
		{Name: "prod-only", Environments: []string{"production"}, Licenses: &app.LicensePolicy{Deny: []string{"MIT"}}},
		{Name: "known", Mode: app.PolicyWarn, Licenses: &app.LicensePolicy{Deny: []string{"unknown"}}},
		{Name: "other", NoLatest: true},
	}
	v := licenseViolations(ps, "staging", "ghcr.io/acme/web:1", false, licSBOM())
	if len(v.Deny) != 1 || !strings.HasPrefix(v.Deny[0], "no-gpl: image ghcr.io/acme/web:1: 1 package with licenses") || !strings.Contains(v.Deny[0], "readline 8.2 (GPL-3.0-only)") || strings.Contains(v.Deny[0], "dual") {
		t.Errorf("deny %q", v.Deny)
	}
	// "@SUM(A1)" is not an SPDX expression: unknown, like "mystery".
	if len(v.Warn) != 1 || !strings.Contains(v.Warn[0], "2 packages") || !strings.Contains(v.Warn[0], "mystery 0.1 (unknown)") {
		t.Errorf("warn %q", v.Warn)
	}
	if v := licenseViolations(ps, "production", "ghcr.io/acme/web:1", false, licSBOM()); len(v.Deny) != 2 {
		t.Errorf("production %q", v.Deny)
	}

	// No SBOM: warn by default, deny only for images flotila does not build.
	miss := func(mode string, built bool) app.Violations {
		return licenseViolations([]app.Policy{{Name: "p", Licenses: &app.LicensePolicy{Deny: []string{"GPL-3.0-only"}, Missing: mode}}}, "e", "img:1", built, nil)
	}
	if v := miss("", false); len(v.Deny) != 0 || len(v.Warn) != 1 || !strings.Contains(v.Warn[0], "no SBOM yet") {
		t.Errorf("default %+v", v)
	}
	if v := miss("deny", false); len(v.Deny) != 1 {
		t.Errorf("deny %+v", v)
	}
	if v := miss("deny", true); len(v.Deny) != 0 || len(v.Warn) != 1 {
		t.Errorf("deny built %+v", v)
	}
	if v := miss("allow", false); !v.Empty() {
		t.Errorf("allow %+v", v)
	}
	if v := licenseViolations(ps, "e", "", false, nil); !v.Empty() {
		t.Errorf("no image %+v", v)
	}

	// Package data from the image is kept short in messages.
	long := &store.SBOM{Packages: []store.Package{{Name: strings.Repeat("n", 5000), Version: "1", Licenses: []string{"GPL-3.0-only"}}}}
	if v := licenseViolations(ps[:1], "e", "i", false, long); len(v.Deny) != 1 || len(v.Deny[0]) > 300 {
		t.Errorf("long name: %d bytes", len(v.Deny[0]))
	}

	// At most licenseListMax packages are named.
	sb := &store.SBOM{}
	for i := range 25 {
		sb.Packages = append(sb.Packages, store.Package{Name: "p", Version: string(rune('a' + i)), Licenses: []string{"GPL-3.0-only"}})
	}
	if v := licenseViolations(ps[:1], "e", "i", false, sb); len(v.Deny) != 1 || !strings.Contains(v.Deny[0], "25 packages") || !strings.HasSuffix(v.Deny[0], " and 15 more") {
		t.Errorf("long %q", v.Deny)
	}
}

func TestLicenseReportAndCSV(t *testing.T) {
	ps := []app.Policy{
		{Name: "no-gpl", Licenses: &app.LicensePolicy{Deny: []string{"GPL-3.0-only"}}},
		{Name: "known", Mode: app.PolicyWarn, Licenses: &app.LicensePolicy{Deny: []string{"unknown"}}},
	}
	a := &app.App{ID: "acme--prod--web", Project: "acme", Environment: "prod", Image: "ghcr.io/acme/web:1"}
	v := licenseReport(a, ps, licSBOM(), true)
	if !v.SBOM || v.Packages != 5 || v.Unknown != 1 || len(v.Policies) != 2 || len(v.Deny) != 1 || len(v.Warn) != 1 {
		t.Fatalf("%+v", v)
	}
	status := map[string]string{}
	for _, p := range v.List {
		status[p.Name] = p.Status
	}
	if status["musl"] != "allowed" || status["readline"] != "denied" || status["dual"] != "allowed" || status["mystery"] != "warned" {
		t.Errorf("%v", status)
	}
	if v.Licenses[0].Packages < v.Licenses[len(v.Licenses)-1].Packages {
		t.Errorf("not sorted %+v", v.Licenses)
	}
	if v := licenseReport(a, nil, licSBOM(), true); v.List[0].Status != "" || len(v.Policies) != 0 {
		t.Errorf("no policies %+v", v.List[0])
	}
	if v := licenseReport(a, ps, nil, true); v.SBOM || len(v.Warn) != 2 || v.List != nil {
		t.Errorf("no sbom %+v", v)
	}

	w := httptest.NewRecorder()
	writeLicenseCSV(w, v)
	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 6 || rows[0][0] != "package" {
		t.Fatalf("%q", rows)
	}
	for _, r := range rows[1:] {
		for _, c := range r {
			if c != "" && strings.ContainsRune("=+-@\t\r", rune(c[0])) {
				t.Errorf("formula cell %q in %q", c, r)
			}
		}
	}
	evil := rows[5]
	if evil[0] != `'=HYPERLINK("http://evil")` || evil[1] != "'+1" || evil[2] != "'@SUM(A1)" || evil[6] != "'-x" {
		t.Errorf("%q", evil)
	}
}

func TestCSVCells(t *testing.T) {
	got := csvCells("=1+2", "+x", "-y", "@z", "\tt", "\rr", "ok", "", "a=b")
	want := []string{"'=1+2", "'+x", "'-y", "'@z", "'\tt", "'\rr", "ok", "", "a=b"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %q, want %q", i, got[i], want[i])
		}
	}
}
