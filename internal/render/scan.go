package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Image scanning: a batch job in the system namespace runs Trivy over a
// list of images (one job for several images, so the vulnerability
// database is downloaded once) and prints the findings in a line format
// the control plane reads back from the task's log:
//
//	@@scan <image>
//	@@count <SEVERITY> <n>          (for each severity)
//	V<TAB>id<TAB>severity<TAB>package<TAB>installed<TAB>fixed<TAB>target<TAB>title
//	P<TAB>name<TAB>version<TAB>purl<TAB>target<TAB>licenses (comma-separated)
//	@@pkgs <n>                      (all packages: the image's SBOM)
//	@@ok <image>                    or   @@error <image> <message>
//
// Only the most severe ScanLinesMax lines of an image are printed (the
// counts cover all of them), so a big image does not flood the log.

// DefaultScanImage is the Trivy image scans run with.
const DefaultScanImage = "aquasec/trivy:0.76.2"

// ScanLinesMax vulnerability lines are printed per image.
const ScanLinesMax = 150

// ScanPackagesMax package lines are printed per image (the SBOM).
const ScanPackagesMax = 5000

// ScanJobPrefix starts the IDs of scan jobs.
const ScanJobPrefix = "flotila-scan-"

// ScanJobID names a scan job started at t.
func ScanJobID(t time.Time) string { return fmt.Sprintf("%s%d", ScanJobPrefix, t.Unix()) }

// ScanTemplate is Trivy's output template: one line per vulnerability.
const ScanTemplate = `{{- range . }}{{- $t := .Target }}{{- range .Vulnerabilities }}V	{{ .VulnerabilityID }}	{{ .Severity }}	{{ .PkgName }}	{{ .InstalledVersion }}	{{ .FixedVersion }}	{{ $t }}	{{ .Title | replace "\n" " " | replace "\t" " " }}
{{ end }}{{- range .Packages }}P	{{ .Name }}	{{ .Version }}	{{ if .Identifier.PURL }}{{ .Identifier.PURL.ToString }}{{ end }}	{{ $t }}	{{ join "," .Licenses }}
{{ end }}{{- end }}`

// ScanOpts configure the scan job.
type ScanOpts struct {
	Image         string // "" = DefaultScanImage
	Insecure      bool   // registries over plain HTTP (the build registry)
	IgnoreUnfixed bool
	// Scanner replaces the command that prints an image's vulnerability
	// lines for "$img" (tests use a fake one); "" runs Trivy.
	Scanner string
}

// ScanJob scans images. The task's docker config (registry credentials)
// comes from the job's own variable nomad/jobs/<id>, item "config".
func ScanJob(id string, images []string, o ScanOpts) *api.Job {
	job := api.NewBatchJob(id, id, "", 30)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "scan"}
	tg := api.NewTaskGroup("scan", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(4096)}
	job.TaskGroups = []*api.TaskGroup{tg}

	image := o.Image
	if image == "" {
		image = DefaultScanImage
	}
	scanner := o.Scanner
	if scanner == "" {
		flags := "--quiet --scanners vuln --image-src remote --cache-dir /alloc/data/trivy --timeout 15m --list-all-pkgs --format template"
		if o.Insecure {
			flags += " --insecure"
		}
		if o.IgnoreUnfixed {
			flags += " --ignore-unfixed"
		}
		scanner = `trivy image ` + flags + ` --template "$TPL" "$img"`
	}
	script := fmt.Sprintf(`for img in $IMAGES; do
  echo "@@scan $img"
  if ( %s ) >/tmp/out 2>/tmp/err; then
    for sev in CRITICAL HIGH MEDIUM LOW UNKNOWN; do
      echo "@@count $sev $(grep -c "^V	[^	]*	$sev	" /tmp/out)"
    done
    for sev in CRITICAL HIGH MEDIUM LOW UNKNOWN; do
      grep "^V	[^	]*	$sev	" /tmp/out
    done | head -n %d
    echo "@@pkgs $(grep -c "^P	" /tmp/out)"
    grep "^P	" /tmp/out | head -n %d
    echo "@@ok $img"
  else
    echo "@@error $img $(tail -c 400 /tmp/err | tr '\n\t' '  ')"
  fi
done
# The vulnerability DB (about 2 GB) is this run's own: drop it now, as
# root in the container, so a non-root Nomad client can GC the alloc.
rm -rf /alloc/data/trivy
exit 0`, scanner, ScanLinesMax, ScanPackagesMax)
	t := api.NewTask("scan", "docker").
		SetConfig("image", image).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(script)))
	t.Env = map[string]string{
		"IMAGES":        strings.Join(images, " "),
		"TPL":           literalEnv(ScanTemplate),
		"DOCKER_CONFIG": "${NOMAD_SECRETS_DIR}/docker",
	}
	t.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ .config }}{{ end }}`, id)),
		DestPath:     ptr("secrets/docker/config.json"),
		ChangeMode:   ptr("noop"),
	}}
	t.Resources = &api.Resources{CPU: ptr(500), MemoryMB: ptr(1024)}
	tg.Tasks = []*api.Task{t}
	return job
}
