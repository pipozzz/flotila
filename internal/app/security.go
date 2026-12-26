package app

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Security checklist (#678): how hardened an app is, as checks per
// service with pass/warn/fail, a score and, where a change is safe to
// make without knowing the app, a merge patch for PATCH /api/apps/{id}.
// The checks only read the record and facts the control plane gathered
// (the image's config user, the last scan, the signature check); they
// never return env values or file contents.

// Check statuses.
const (
	SecPass = "pass"
	SecWarn = "warn"
	SecFail = "fail"
)

// Check IDs.
const (
	SecNonRoot    = "non_root"
	SecReadOnly   = "read_only"
	SecNNP        = "no_new_privileges"
	SecCapDrop    = "cap_drop"
	SecSecrets    = "secret_files"
	SecEdge       = "edge_headers"
	SecPinned     = "image_pinned"
	SecScanned    = "image_scanned"
	SecProvenance = "image_provenance"
	SecOutput     = "secret_output"
	SecEnvCreds   = "env_credentials"
	SecRepoScan   = "secret_scan"
	secFixPrefix  = "services"
)

// SecurityCheck is one item of the checklist.
type SecurityCheck struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"` // pass | warn | fail
	// Detail says what was found (never a secret's value).
	Detail string `json:"detail,omitempty"`
	// Fix says how to fix it; Patch is a merge patch for PATCH
	// /api/apps/{id} that fixes it, only where it is safe to apply as is.
	Fix   string         `json:"fix,omitempty"`
	Patch map[string]any `json:"patch,omitempty"`
}

// ServiceSecurity: the checks of one service.
type ServiceSecurity struct {
	Service string          `json:"service"`
	Checks  []SecurityCheck `json:"checks"`
}

// AppSecurity is an app's checklist and score.
type AppSecurity struct {
	App         string `json:"app"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Name        string `json:"name"`
	// Score 0-100: a pass counts 1, a warn 1/2, a fail 0.
	Score int    `json:"score"`
	Grade string `json:"grade"` // A (>= 90), B (>= 75), C (>= 60), D (>= 40), F
	// Checks of the app as a whole (its image).
	Checks   []SecurityCheck   `json:"checks"`
	Services []ServiceSecurity `json:"services"`
	Pass     int               `json:"pass"`
	Warn     int               `json:"warn"`
	Fail     int               `json:"fail"`
	// Fixes: how many checks have a one-click patch.
	Fixes int `json:"fixes"`
	// SecretLeaks: the keys whose values the app printed (masked).
	SecretLeaks []SecretLeak `json:"secret_leaks,omitempty"`
}

// SecurityFacts are what the checks know beyond the record.
type SecurityFacts struct {
	// ImageRead: the image's config was read; ImageUser is its USER.
	ImageRead bool
	ImageUser string
	// ImageError: why it could not be read ("" when read or not tried).
	ImageError string
	// ScanEnabled: image scanning is on; Scan the image's last result.
	ScanEnabled bool
	Scan        *ScanFacts
	// Output: what the masking of the app's output found (nil: the
	// check is left out, e.g. the record could not be read).
	Output *OutputFacts
	// EnvRead: the app's env was read; Credentials are the keys whose
	// values look like credentials no pattern or override names.
	EnvRead     bool
	Credentials []CredentialFinding
	// Provenance: the SLSA provenance recorded for the build the app
	// runs (nil: the check is left out, the image is not a flotila build
	// and has no verified provenance).
	Provenance *ProvenanceFacts
	// SecretScan: the secret scan of the app's builds (nil: the check is
	// left out, the app is not built by flotila).
	SecretScan *SecretScanFacts
}

// SecretScanFacts: the source's mode and the newest scan.
type SecretScanFacts struct {
	Mode string
	// Build: the newest scanned build ("" none yet), Status its scan's
	// status (store.SecretScanRun), Findings those not ignored now and
	// Where the first few as "file:line (rule)".
	Build, Status string
	Findings      int
	Where         []string
}

// ProvenanceFacts: what was attested for the running build.
type ProvenanceFacts struct {
	// Found: a provenance attestation was made for the image; Signed
	// with the project's key; Error why making it failed.
	Found, Signed bool
	Error         string
}

// OutputFacts: secrets the app printed (server/masksecrets.go).
type OutputFacts struct {
	// Masking: the project masks its apps' output (logs.mask_secrets).
	Masking bool
	// Leaks: the keys whose values the app printed lately.
	Leaks []SecretLeak
}

// SecretLeak is a key whose value the app printed: its name, where it
// was seen last (logs, build output, run output, cron run, central logs,
// terminal recording), when and on how many days; never the value.
type SecretLeak struct {
	Key    string    `json:"key"`
	Source string    `json:"source"`
	First  time.Time `json:"first_seen"`
	Last   time.Time `json:"last_seen"`
	Days   int       `json:"days"`
}

// SecretLeakWindow is how long a printed secret fails the check.
const SecretLeakWindow = 30 * 24 * time.Hour

// ScanFacts: what a scan found (counts by severity) or why it failed.
type ScanFacts struct {
	Critical, High int
	Error          string
}

// UserIsRoot reports whether a container or image user ("uid[:gid]" or a
// name) runs as root: empty (Docker's default), "root" or uid 0.
func UserIsRoot(user string) bool {
	u, _, _ := strings.Cut(strings.TrimSpace(user), ":")
	if u == "" || u == "root" {
		return true
	}
	n, err := strconv.Atoi(u)
	return err == nil && n == 0
}

// Security runs the checklist over a.
func Security(a *App, f SecurityFacts) AppSecurity {
	out := AppSecurity{App: a.ID, Project: a.Project, Environment: a.Environment, Name: a.Name,
		Checks: []SecurityCheck{secPinned(a), secScanned(a, f)}, Services: []ServiceSecurity{}}
	if c, ok := secProvenance(a, f); ok {
		out.Checks = append(out.Checks, c)
	}
	if f.Output != nil {
		out.Checks = append(out.Checks, secOutput(f.Output, time.Now()))
		out.SecretLeaks = f.Output.Leaks
	}
	if f.EnvRead {
		out.Checks = append(out.Checks, secEnvCredentials(f.Credentials))
	}
	if f.SecretScan != nil {
		out.Checks = append(out.Checks, secRepoScan(f.SecretScan))
	}
	for i := range a.Services {
		sv := &a.Services[i]
		ss := ServiceSecurity{Service: sv.Name, Checks: []SecurityCheck{
			secNonRoot(sv, f), secReadOnly(sv), secNNP(sv), secCapDrop(sv), secSecretFiles(sv),
		}}
		if len(sv.Domains) > 0 {
			ss.Checks = append(ss.Checks, secEdge(sv))
		}
		out.Services = append(out.Services, ss)
	}
	sum, n := 0.0, 0
	count := func(c SecurityCheck) {
		n++
		switch c.Status {
		case SecPass:
			out.Pass++
			sum++
		case SecWarn:
			out.Warn++
			sum += 0.5
		default:
			out.Fail++
		}
		if c.Patch != nil {
			out.Fixes++
		}
	}
	for _, c := range out.Checks {
		count(c)
	}
	for _, ss := range out.Services {
		for _, c := range ss.Checks {
			count(c)
		}
	}
	out.Score = 100
	if n > 0 {
		out.Score = int(math.Round(100 * sum / float64(n)))
	}
	out.Grade = SecurityGrade(out.Score)
	return out
}

// SecurityGrade turns a score into a letter.
func SecurityGrade(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 75:
		return "B"
	case score >= 60:
		return "C"
	case score >= 40:
		return "D"
	}
	return "F"
}

func svcPatch(svc string, v map[string]any) map[string]any {
	return map[string]any{secFixPrefix: map[string]any{svc: v}}
}

func secNonRoot(sv *Service, f SecurityFacts) SecurityCheck {
	c := SecurityCheck{ID: SecNonRoot, Title: "Runs as a non-root user"}
	fix := "Set the service's container user (container.user) to a non-root uid the image supports, e.g. 1000:1000, or build the image with a USER line."
	if sv.Container != nil && sv.Container.User != "" {
		if UserIsRoot(sv.Container.User) {
			c.Status, c.Detail, c.Fix = SecFail, "container.user is root", fix
		} else {
			c.Status, c.Detail = SecPass, "container.user "+sv.Container.User
		}
		return c
	}
	switch {
	case !f.ImageRead:
		c.Status, c.Fix = SecWarn, fix
		c.Detail = "unknown: the image's config could not be read"
		if f.ImageError != "" {
			c.Detail += " (" + f.ImageError + ")"
		}
	case UserIsRoot(f.ImageUser):
		c.Status, c.Fix = SecFail, fix
		c.Detail = "the image runs as root and the service sets no user"
	default:
		c.Status, c.Detail = SecPass, "the image's user "+f.ImageUser
	}
	return c
}

func secReadOnly(sv *Service) SecurityCheck {
	c := SecurityCheck{ID: SecReadOnly, Title: "Read-only root filesystem"}
	if sv.Container != nil && sv.Container.ReadOnly {
		c.Status = SecPass
		return c
	}
	c.Status, c.Detail = SecWarn, "the root filesystem is writable"
	c.Fix = "Turn on container.read_only after checking where the app writes: volumes, config files and tmpfs mounts stay writable, /tmp gets a tmpfs."
	return c
}

func secNNP(sv *Service) SecurityCheck {
	c := SecurityCheck{ID: SecNNP, Title: "No new privileges"}
	if sv.Container.NNP() {
		c.Status = SecPass
		return c
	}
	c.Status, c.Detail = SecWarn, "the process may gain privileges through setuid binaries"
	c.Fix = "Turn on container.no_new_privileges (safe for nearly every app)."
	c.Patch = svcPatch(sv.Name, map[string]any{"container": map[string]any{"no_new_privileges": true}})
	return c
}

func secCapDrop(sv *Service) SecurityCheck {
	c := SecurityCheck{ID: SecCapDrop, Title: "Capabilities dropped"}
	var caps []string
	if sv.Container != nil {
		caps = sv.Container.CapDrop
	}
	switch {
	case slices.Contains(caps, "ALL"):
		c.Status = SecPass
	case len(caps) > 0:
		c.Status, c.Detail = SecWarn, "drops "+strings.Join(caps, ", ")+", keeps Docker's other defaults"
	default:
		c.Status, c.Detail = SecWarn, "keeps Docker's default capabilities"
	}
	if c.Status != SecPass {
		c.Fix = "Set container.cap_drop to [ALL] when the app needs no capability (binding a port below 1024 needs NET_BIND_SERVICE; a non-root app rarely needs any)."
	}
	return c
}

// secretContentRes: what makes a plain config file look like it holds a
// secret. Matched line by line; the value is never reported.
var secretContentRes = []struct {
	re   *regexp.Regexp
	kind string
}{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), "a private key"},
	{regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`), "an AWS access key"},
	{regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`), "a GitHub token"},
	{regexp.MustCompile(`\bgl(pat|dt|rt|ptt|cbt|oas|ft)-[A-Za-z0-9_-]{20,}`), "a GitLab token"},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), "a Slack token"},
	{regexp.MustCompile(`https://hooks\.slack\.com/services/T[A-Za-z0-9_/]{20,}`), "a Slack webhook URL"},
	{regexp.MustCompile(`\b[sr]k_(live|test)_[A-Za-z0-9]{16,}`), "a Stripe key"},
	{regexp.MustCompile(`\bwhsec_[A-Za-z0-9+/=]{24,}`), "a webhook signing secret"},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`), "a Google API key"},
	{regexp.MustCompile(`\bsk-(ant|proj)-[A-Za-z0-9_-]{20,}`), "an AI API key"},
	{regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`), "an npm token"},
	{regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}`), "a SendGrid key"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`), "a JWT"},
	{regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s:/@]+:([^\s@/]{3,})@`), "a password in a URL"},
	{regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key)[\w-]*["']?\s*[:=]\s*["']?([^\s"',;#]{8,})`), "a password or key"},
}

// secretPlaceholderRe: values that only name a secret (references,
// templates, environment variables, obvious placeholders).
var secretPlaceholderRe = regexp.MustCompile(`(?i)^(\$|\{\{|<|%|/|\./|changeme|change_me|example|placeholder|xxx|\*\*\*|true|false|null|none|required|optional|[0-9.]+$)`)

// LooksSecret reports whether content seems to hold a secret value and
// what kind ("" when not).
func LooksSecret(content string) string {
	for line := range strings.SplitSeq(content, "\n") {
		if len(line) > 4096 {
			line = line[:4096]
		}
		for _, p := range secretContentRes {
			m := p.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if v := m[len(m)-1]; len(m) > 1 && secretPlaceholderRe.MatchString(v) {
				continue
			}
			return p.kind
		}
	}
	return ""
}

func secSecretFiles(sv *Service) SecurityCheck {
	c := SecurityCheck{ID: SecSecrets, Title: "No secrets in plain config files", Status: SecPass}
	var found []string
	for _, f := range sv.Files {
		if f.Secret {
			continue
		}
		if kind := LooksSecret(f.Content); kind != "" {
			found = append(found, fmt.Sprintf("%s (%s)", f.Path, kind))
		}
	}
	if len(found) > 0 {
		c.Status = SecFail
		c.Detail = "looks like a secret: " + strings.Join(found, ", ")
		c.Fix = "Mark the file secret (its content is then never shown again), or move the value into the app's env and reference it."
	}
	return c
}

func secEdge(sv *Service) SecurityCheck {
	c := SecurityCheck{ID: SecEdge, Title: "HTTPS with security headers"}
	if sv.Headers != nil && sv.Headers.Security != nil {
		c.Status, c.Detail = SecPass, "HTTPS only (the edge redirects http) with HSTS, nosniff, Referrer-Policy, X-Frame-Options"
		return c
	}
	c.Status, c.Detail = SecWarn, "HTTPS only, but no security headers preset (HSTS, nosniff, Referrer-Policy, X-Frame-Options)"
	c.Fix = "Turn on the security headers preset (headers.security): each header is set only when the app sends none."
	c.Patch = svcPatch(sv.Name, map[string]any{"headers": map[string]any{"security": map[string]any{}}})
	return c
}

func secOutput(f *OutputFacts, now time.Time) SecurityCheck {
	c := SecurityCheck{ID: SecOutput, Title: "Output prints no secrets"}
	var recent []string
	var last time.Time
	for _, l := range f.Leaks {
		if now.Sub(l.Last) <= SecretLeakWindow {
			recent = append(recent, l.Key)
			if l.Last.After(last) {
				last = l.Last
			}
		}
	}
	switch {
	case len(recent) > 0:
		slices.Sort(recent)
		c.Status = SecFail
		c.Detail = fmt.Sprintf("printed the value of %s (last %s); flotila masks it, log drains and the app's own files do not",
			strings.Join(recent, ", "), last.UTC().Format("2006-01-02 15:04 MST"))
		c.Fix = "Stop printing these values (a startup banner, debug logging of the env or of URLs with passwords), then rotate them if the output reached anyone; dismiss the finding afterwards."
	case !f.Masking:
		c.Status, c.Detail = SecWarn, "masking of secret values in the output is off for this project (logs.mask_secrets: false)"
		c.Fix = "Turn masking back on in the project's log settings (Logs page, Exclusion filters card)."
	default:
		c.Status, c.Detail = SecPass, "no secret value seen in the output in the last 30 days"
	}
	return c
}

func secPinned(a *App) SecurityCheck {
	c := SecurityCheck{ID: SecPinned, Title: "Image pinned by digest or signed"}
	switch {
	case a.Signature != nil && a.Signature.Error == "" && a.Signature.Digest != "":
		c.Status, c.Detail = SecPass, "signature verified, runs "+a.Signature.Digest
	case strings.Contains(a.Image, "@sha256:"):
		c.Status, c.Detail = SecPass, "pinned by digest"
	case a.Image == "":
		c.Status, c.Detail = SecWarn, "no image yet"
	default:
		c.Status, c.Detail = SecWarn, "a tag can move to other content"
		c.Fix = "Deploy the image by digest (image@sha256:…), or require signed images in the project's settings (Signatures)."
	}
	return c
}

// secProvenance: the running image has SLSA provenance (verified at
// deploy, or recorded by flotila's build); left out for images flotila
// did not build unless a deploy verified theirs.
func secProvenance(a *App, f SecurityFacts) (SecurityCheck, bool) {
	c := SecurityCheck{ID: SecProvenance, Title: "Build provenance (SLSA) signed"}
	pf := f.Provenance
	switch {
	case a.Signature != nil && a.Signature.Error == "" && a.Signature.Provenance != nil:
		c.Status, c.Detail = SecPass, "SLSA provenance verified, signed by "+a.Signature.Provenance.Key
	case pf == nil:
		return c, false
	case pf.Found && pf.Signed:
		c.Status, c.Detail = SecPass, "SLSA provenance attached to the image, signed with the project's key"
	case pf.Found:
		c.Status, c.Detail = SecWarn, "SLSA provenance attached to the image but not signed"
		c.Fix = "Turn on signing of builds in the project's settings (Signatures) and build again."
	case pf.Error != "":
		c.Status, c.Detail = SecWarn, "making the build's provenance failed: "+pf.Error
		c.Fix = "Build again; the Builds tab shows the provenance of each build."
	default:
		c.Status, c.Detail = SecWarn, "no provenance recorded for the running build (built before provenance)"
		c.Fix = "Build again: every new build gets SLSA provenance."
	}
	return c, true
}

func secScanned(a *App, f SecurityFacts) SecurityCheck {
	c := SecurityCheck{ID: SecScanned, Title: "Image scanned, no critical or high vulnerabilities"}
	switch {
	case a.Image == "":
		c.Status, c.Detail = SecWarn, "no image yet"
	case f.Scan == nil && !f.ScanEnabled:
		c.Status, c.Detail = SecWarn, "image scanning is off"
		c.Fix = "Turn on image scanning (Security page)."
	case f.Scan == nil:
		c.Status, c.Detail = SecWarn, "not scanned yet"
		c.Fix = "Scan the image now (Security tab)."
	case f.Scan.Error != "":
		c.Status, c.Detail = SecWarn, "the last scan failed"
		c.Fix = "Scan the image again (Security tab)."
	case f.Scan.Critical > 0 || f.Scan.High > 0:
		c.Status = SecFail
		c.Detail = fmt.Sprintf("%d critical, %d high", f.Scan.Critical, f.Scan.High)
		c.Fix = "Update the base image or the vulnerable packages and deploy the new image."
	default:
		c.Status, c.Detail = SecPass, "no critical or high vulnerabilities"
	}
	return c
}

func secEnvCredentials(fs []CredentialFinding) SecurityCheck {
	c := SecurityCheck{ID: SecEnvCreds, Title: "Credentials in env are named as secrets"}
	if len(fs) == 0 {
		c.Status, c.Detail = SecPass, "no env value looks like a credential the secret patterns or secret_keys do not name"
		return c
	}
	var found []string
	for _, f := range fs {
		found = append(found, fmt.Sprintf("%s (%s)", f.Key, f.Kind))
	}
	c.Status = SecWarn
	c.Detail = "looks like a credential: " + strings.Join(found, ", ") + "; masked and reminded as a secret already"
	c.Fix = "Confirm each in the app's secret_keys (or not_secret_keys when it is not a credential), or add a matching pattern to the project's secret patterns; in flotila.yaml keep the value sealed (flotila seal)."
	return c
}

func secRepoScan(f *SecretScanFacts) SecurityCheck {
	c := SecurityCheck{ID: SecRepoScan, Title: "Repository scanned, no committed secrets"}
	switch {
	case f.Mode == SecretScanOff:
		c.Status, c.Detail = SecWarn, "secret scanning of builds is off"
		c.Fix = "Set source.secret_scan to warn or block (app settings, Source) and build again."
	case f.Findings > 0:
		c.Status = SecFail
		c.Detail = fmt.Sprintf("build %s: %d secrets found: %s", f.Build, f.Findings, strings.Join(f.Where, ", "))
		if f.Findings > len(f.Where) {
			c.Detail += ", ..."
		}
		c.Fix = "Remove the secrets from the repository and rotate them; a false positive goes to source.secret_scan.ignore (its hash or path). The Builds tab lists the findings."
	case f.Build == "":
		c.Status, c.Detail = SecWarn, "no build scanned yet"
		c.Fix = "Build the app: each build scans the repository."
	case f.Status == "failed" || f.Status == "none":
		c.Status, c.Detail = SecWarn, "the newest build ("+f.Build+") was not scanned"
		c.Fix = "Build again; the build's log says why the scan did not run."
	default:
		c.Status, c.Detail = SecPass, "build "+f.Build+": no secrets found"
		if f.Mode == SecretScanBlock {
			c.Detail += "; builds with findings are blocked"
		}
	}
	return c
}
