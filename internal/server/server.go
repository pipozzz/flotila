// Package server is flotila's stateless HTTP API and UI.
package server

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/ciauth"
	"github.com/pipozzz/flotila/internal/rdap"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/s3check"
	"github.com/pipozzz/flotila/internal/store"
)

//go:embed ui
var uiFS embed.FS

type Server struct {
	buildQueueMu sync.Mutex     // one pass over the build queue at a time (buildqueue.go)
	aliasNodes   nodeAliasCache // nodes with the flotila-alias plugin (volumealias.go)
	nomad        *api.Client
	store        *store.Store
	token        string // FLOTILA_TOKEN: break-glass admin, also bootstraps the first user
	// dev: FLOTILA_DEV=true; without a token and users, requests are an
	// admin (never in production: main.go refuses to start without a token).
	dev   bool
	hard  hardeningCache // the root token's mode, root token uses (hardening.go)
	lock  lockdownCache  // lockdown mode (lockdown.go)
	arch  archiveCache   // archived projects (archive.go)
	build render.BuildOpts
	// sourceURL is where builds reach this replica for uploaded sources.
	sourceURL string
	// updateURL: the releases the update check reads ("" = no check;
	// whatsnew.go); runningVersion: tests pretend to run that release.
	updateURL      atomic.Pointer[string]
	runningVersion string

	keyMu sync.Mutex
	// tokenUse: when this replica last recorded each token's use (tokens.go).
	tokenUse sync.Map
	// usage: what tokens used on this replica since the last flush
	// (tokenusage.go).
	usageMu sync.Mutex
	usage   map[string]*store.TokenUsage

	ciVerifier ciauth.Verifier // CI ID tokens (citrust.go)
	// lookupTXT resolves TXT records for domain claims (domains.go; nil: DNS).
	lookupTXT func(ctx context.Context, name string) ([]string, error)
	// lookupHost resolves the apps domain's DNS check (appsdomain.go; nil: DNS).
	lookupHost func(ctx context.Context, name string) ([]string, error)
	// breachURL: the Have I Been Pwned range API (passwordpolicy.go; "": the real one).
	breachURL string
	// dbTags lists a database image's tags for minor updates (dbupdates.go;
	// nil: the registry). dbUpdateSameTag lets an update target the tag
	// the database runs (tests only).
	dbTags          func(ctx context.Context, image string) ([]string, error)
	dbUpdateSameTag bool
	// baseDigest looks up a base image's digest (baseupdates.go; nil: the registry).
	baseDigest func(ctx context.Context, image string) (string, error)
	baseState  baseState
	// rdap looks domain registrations up (domainexpiry.go; nil: IANA's
	// bootstrap and the registries' RDAP servers).
	rdap            *rdap.Client
	rdapOnce        sync.Once
	domainRefreshMu sync.Mutex
	domainUsesMu    sync.Mutex
	domainUsesV     map[string]*domainUse
	domainUsesAt    time.Time

	upgradeMu  sync.Mutex  // one upgrade step at a time per replica
	latest     latestCache // newest Nomad, Consul and flotila releases
	key        []byte      // session signing key, cached
	logins     limiter
	rates      rateLimiter // API rate limits (ratelimits.go)
	blocks     blockCache  // temporary address blocks (addressblocks.go)
	dnsBackoff dnsBackoff  // managed DNS after a provider's 429 (manageddns.go)
	dnsPassMu  sync.Mutex  // one managed DNS pass at a time per replica (the lease is per replica)
	sessCache  sessionCache

	uptimeState
	sharedStorageState
	secretsState
	canaryLoopState
	failoverLoopState
	sleepLoopState
	statusPages statusCache
	badges      badgeCache
	pubShares   publicSharesCache // the hardening setting public_shares (shares.go)
	shareViews  shareViews        // views counted, not yet written (shares.go)
	eventQueue
	mux *http.ServeMux // the routes, for MCP tools (Handler sets it)
	certCache
	healthCache
	todoCache
	sigstoreCache
	budgetCache
	staleSecretCache
	edgeAuth edgeAuthState // sign-in at the edge (edgeauth.go)
	doraCache
	markerCache
	scanner // test overrides of the scan job
	// volumeUsageImage replaces the measuring job's image (tests).
	volumeUsageImage string

	// The scrape token of /metrics (cpmetrics.go): FLOTILA_METRICS_TOKEN,
	// or the stored one, cached.
	metricsEnvToken string
	metricsMu       sync.Mutex
	metricsTok      string
	metricsTokAt    time.Time

	sched      schedulerCache       // Nomad's scheduler configuration (memorymax.go)
	devices    deviceCache          // the nodes' devices (gpu.go)
	capacity   capacityCache        // nodes and allocations for capacity checks (capacity.go)
	archs      archCache            // the nodes' architectures per pool (platforms.go)
	imgInspect imageInspectCache    // image configs read from registries (imageinspect.go)
	masks      secretMaskCache      // matchers of the apps' secret values (masksecrets.go)
	proxies    proxyCache           // trusted proxies and IP refusals (clientaddr.go)
	sessPol    sessionPolicyCache   // the session policy (sessionpolicy.go)
	tfPol      twoFactorPolicyCache // the two-factor policy (twofapolicy.go)
	pwPol      passwordPolicyCache  // the password policy (passwordpolicy.go)
	feats      featureCache         // what is set up, for /api/system (features.go)

	// The registry's project users reconcile (registry_projects.go).
	regUsers    registryUsersClock
	regHosts    registryHosts              // where the build registry's images are (registry_float.go)
	regProbe    func(host string) error    // tests: instead of asking the registry
	bucketProbe func(s3check.Config) error // tests: instead of writing to the bucket
}

func New(c *api.Client, token string, build render.BuildOpts) *Server {
	st := store.New(c)
	st.OnLease(cp.noteLease)
	s := &Server{nomad: c, store: st, token: token, build: build}
	st.OnImage(s.currentImage)
	st.OnUnproven(s.unproven)
	s.initOutbound()
	return s
}

// Bootstrap ensures the system namespace exists. Creating it needs a
// management token, so in production deploy/install.sh does it once and the
// control plane (with a narrower workload identity) only checks.
func (s *Server) Bootstrap() error {
	if ns, _, err := s.nomad.Namespaces().Info(render.SystemNamespace, nil); err != nil || ns == nil {
		if _, err := s.nomad.Namespaces().Register(&api.Namespace{
			Name:        render.SystemNamespace,
			Description: "flotila platform jobs: backups, builds, logs, metrics",
		}, nil); err != nil {
			return err
		}
	}
	return s.Migrate(context.Background(), startupWait)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	// Prometheus scrapes with the scrape token (cpmetrics.go).
	mux.HandleFunc("GET /metrics", s.metricsHandler)
	mux.Handle("GET /", uiHandler())
	V, D, A := auth.Viewer, auth.Deployer, auth.Admin
	mux.HandleFunc("POST /api/login", s.open(s.login))
	mux.HandleFunc("POST /api/auth/ci-token", s.open(s.ciToken))
	mux.HandleFunc("POST /api/login/passkey/options", s.open(s.passkeyLoginOptions))
	mux.HandleFunc("POST /api/login/passkey", s.open(s.passkeyLogin))
	mux.HandleFunc("GET /api/login/hint", s.open(s.loginHint))                       // {"no_users"}: the login screen opens on the install token
	mux.HandleFunc("POST /api/cli-auth", s.open(s.createCLIAuth))                    // browser login of the CLI: a request with a user code and a device secret
	mux.HandleFunc("POST /api/cli-auth/poll", s.open(s.pollCLIAuth))                 // the CLI collects its token once (sealed to its key)
	mux.HandleFunc("GET /api/cli-auth/{code}", s.need(V, s.getCLIAuth))              // a CLI login request to approve (browser session)
	mux.HandleFunc("POST /api/cli-auth/{code}/approve", s.need(V, s.approveCLIAuth)) // mint the CLI's API token (event cli_login)
	mux.HandleFunc("POST /api/cli-auth/{code}/deny", s.need(V, s.denyCLIAuth))
	mux.HandleFunc("GET /api/setup", s.need(A, s.getSetup))                // first-run setup steps: done, skipped or todo
	mux.HandleFunc("PATCH /api/setup", s.need(A, s.patchSetup))            // skip a step (or take it back), dismiss the checklist
	mux.HandleFunc("POST /api/setup/admin", s.need(A, s.createSetupAdmin)) // the first admin account (never replaces one)
	mux.HandleFunc("GET /api/system", s.need(V, s.system))
	mux.HandleFunc("GET /api/openapi.json", s.need(V, s.getOpenAPI)) // this description (routes, roles, scopes, schemas)
	mux.HandleFunc("POST /api/system/restore", s.need(A, s.restoreSystem))
	mux.HandleFunc("GET /api/system/whats-new", s.need(V, s.getWhatsNew))        // embedded changelog: releases since ?since= or the user's seen_version (whatsnew.go)
	mux.HandleFunc("GET /api/system/update", s.need(V, s.getUpdate))             // a newer release (daily check of the GitHub releases) and its Breaking / action needed
	mux.HandleFunc("PUT /api/system/update", s.need(A, s.putUpdate))             // {"enabled"}: turn the update check off or on
	mux.HandleFunc("POST /api/system/update/check", s.need(A, s.checkUpdateNow)) // check now
	mux.HandleFunc("GET /api/projects", s.need(V, s.listProjects))
	mux.HandleFunc("GET /api/projects/{project}", s.need(V, s.getProject)) // one project, with its ETag
	mux.HandleFunc("PUT /api/projects/{project}", s.need(A, s.putProject))
	mux.HandleFunc("GET /api/projects/{project}/usage", s.need(V, s.getProjectUsage))
	mux.HandleFunc("GET /api/usage", s.need(V, s.getUsage)) // live usage per service (flotila top)
	mux.HandleFunc("GET /api/projects/{project}/costs", s.need(V, s.getProjectCosts))
	mux.HandleFunc("GET /api/projects/{project}/cost-anomalies", s.need(V, s.getCostAnomalies)) // last 24 h against the 14 days before (costanomalies.go)
	mux.HandleFunc("GET /api/costs/reports", s.needAny(V, s.listCostReports))
	mux.HandleFunc("GET /api/projects/{project}/cost-reports/{month}", s.need(A, s.getCostReport))
	mux.HandleFunc("POST /api/projects/{project}/cost-reports", s.need(A, s.generateCostReport))
	mux.HandleFunc("GET /api/projects/{project}/traffic", s.need(V, s.getProjectTraffic))
	mux.HandleFunc("GET /api/projects/{project}/dora", s.need(V, s.getDORA))
	mux.HandleFunc("GET /api/projects/{project}/digest", s.need(V, s.getDigest))
	mux.HandleFunc("POST /api/projects/{project}/digest/send", s.need(A, s.sendDigestNow))
	mux.HandleFunc("GET /api/projects/{project}/map", s.need(V, s.getServiceMap))
	mux.HandleFunc("GET /api/projects/{project}/compare", s.need(V, s.compareEnvironments))
	mux.HandleFunc("GET /api/projects/{project}/env-matrix", s.need(V, s.getEnvMatrix))        // one app's env keys across environments (envmatrix.go)
	mux.HandleFunc("POST /api/projects/{project}/env-matrix/copy", s.need(D, s.copyEnvMatrix)) // a key's value to other environments, server-side
	mux.HandleFunc("GET /api/projects/{project}/stale-secrets", s.need(V, s.getStaleSecrets))
	mux.HandleFunc("GET /api/projects/{project}/secret-rotations", s.need(V, s.getSecretRotations))           // what the rotation schedule rotates and when (secretrotations.go)
	mux.HandleFunc("GET /api/projects/{project}/dashboards", s.need(V, s.listDashboards))                     // the project's dashboards
	mux.HandleFunc("GET /api/projects/{project}/dashboards/{id}", s.need(V, s.getDashboard))                  // one dashboard with its panels' problems
	mux.HandleFunc("PUT /api/projects/{project}/dashboards/{id}", s.need(D, s.putDashboard))                  // create or replace a dashboard
	mux.HandleFunc("DELETE /api/projects/{project}/dashboards/{id}", s.need(D, s.deleteDashboard))            // remove a dashboard
	mux.HandleFunc("GET /api/projects/{project}/dashboards/{id}/panels/{panel}", s.need(V, s.dashboardPanel)) // one panel's data over ?range=
	mux.HandleFunc("GET /api/projects/{project}/idle", s.need(V, s.getIdleApps))                              // idle apps: no requests, deploys, CPU (idle.go)
	mux.HandleFunc("POST /api/projects/{project}/promote", s.need(D, s.promoteApps))
	mux.HandleFunc("GET /api/projects/{project}/pipeline", s.need(V, s.getPipeline)) // release pipeline: each app per stage and its move to the next
	mux.HandleFunc("GET /api/projects/{project}/domains", s.need(V, s.listDomainClaims))
	mux.HandleFunc("POST /api/projects/{project}/domains", s.need(A, s.addDomainClaim))
	mux.HandleFunc("POST /api/projects/{project}/domains/{domain}/verify", s.need(A, s.verifyDomainClaim))
	mux.HandleFunc("DELETE /api/projects/{project}/domains/{domain}", s.need(A, s.deleteDomainClaim))
	// Managed DNS records of the project's app domains (manageddns.go).
	mux.HandleFunc("GET /api/projects/{project}/dns", s.need(V, s.getManagedDNS))
	mux.HandleFunc("PUT /api/projects/{project}/dns", s.need(A, s.putManagedDNS))
	mux.HandleFunc("POST /api/projects/{project}/dns/sync", s.need(A, s.syncManagedDNS))
	mux.HandleFunc("GET /api/domain-settings", s.need(V, s.getDomainSettings))
	mux.HandleFunc("PUT /api/domain-settings", s.need(A, s.putDomainSettings))
	mux.HandleFunc("GET /api/cluster/apps-domain", s.need(A, s.getAppsDomain))                // the setting + its DNS check
	mux.HandleFunc("PUT /api/cluster/apps-domain", s.need(A, s.putAppsDomain))                // {domain, edge_dns}
	mux.HandleFunc("GET /api/projects/{project}/apps-domain", s.need(V, s.suggestAppsDomain)) // the name an app would get
	mux.HandleFunc("GET /api/pricing", s.need(V, s.getPricing))
	mux.HandleFunc("PUT /api/pricing", s.need(A, s.putPricing))
	mux.HandleFunc("DELETE /api/pricing", s.need(A, s.deletePricing))
	mux.HandleFunc("GET /api/size-presets", s.need(V, s.getSizePresets))       // named CPU/memory sizes (a project's with ?project=)
	mux.HandleFunc("PUT /api/size-presets", s.need(A, s.putSizePresets))       // the cluster's presets and projects' overrides
	mux.HandleFunc("DELETE /api/size-presets", s.need(A, s.deleteSizePresets)) // back to the default presets
	mux.HandleFunc("DELETE /api/projects/{project}", s.need(A, s.deleteProject))
	mux.HandleFunc("GET /api/projects/{project}/archive", s.need(V, s.getArchive))          // the archive in force, or what an archive would stop (archive.go)
	mux.HandleFunc("POST /api/projects/{project}/archive", s.need(A, s.archiveProject))     // pause apps, stop databases after a final backup, read-only
	mux.HandleFunc("POST /api/projects/{project}/unarchive", s.need(A, s.unarchiveProject)) // databases first, then the apps the archive paused
	mux.HandleFunc("GET /api/projects/{project}/export", s.need(V, s.exportProject))
	mux.HandleFunc("POST /api/plan", s.need(V, s.planProject))
	mux.HandleFunc("POST /api/apply", s.needAny(D, s.applyProject))
	mux.HandleFunc("GET /api/seal/key", s.need(V, s.getSealKey))             // the cluster's public key for sealed env values
	mux.HandleFunc("POST /api/seal", s.need(V, s.sealValue))                 // {"key","value","project"} → {"sealed","key_id"}
	mux.HandleFunc("POST /api/seal/key/rotate", s.need(A, s.rotateSealKey))  // a new current key; older ones still open
	mux.HandleFunc("DELETE /api/seal/keys/{id}", s.need(A, s.deleteSealKey)) // an older key: its values stop opening
	mux.HandleFunc("GET /api/projects/{project}/gitops", s.need(V, s.getGitOps))
	mux.HandleFunc("PUT /api/projects/{project}/gitops", s.need(A, s.putGitOps))
	mux.HandleFunc("DELETE /api/projects/{project}/gitops", s.need(A, s.deleteGitOps))
	mux.HandleFunc("POST /api/projects/{project}/gitops/sync", s.need(D, s.syncGitOps))
	mux.HandleFunc("GET /api/detect", s.need(D, s.detectRepoHandler)) // the deploy button: a repository's stack, port, database and flotila.yaml (reads files, runs nothing)
	mux.HandleFunc("POST /api/import/compose", s.need(V, s.idempotent(s.importCompose)))
	mux.HandleFunc("POST /api/import/docker-run", s.need(V, s.importDockerRun)) // a docker run command line -> flotila.yaml (changes nothing)
	mux.HandleFunc("POST /api/import/heroku", s.need(V, s.idempotent(s.importHeroku)))
	mux.HandleFunc("POST /api/import/render", s.need(V, s.idempotent(s.importRender)))
	mux.HandleFunc("POST /api/import/kubernetes", s.need(V, s.idempotent(s.importKubernetes))) // Kubernetes manifests → flotila.yaml
	mux.HandleFunc("POST /api/import/dotenv", s.needAny(V, s.importDotenv))
	mux.HandleFunc("POST /api/as-code", s.needAny(D, s.showAsCode)) // a form's record (or a saved app, database, project) as flotila.yaml, CLI, curl and Terraform (changes nothing)
	mux.HandleFunc("GET /api/apps/{name}/cron", s.need(V, s.listCron))
	mux.HandleFunc("GET /api/apps/{name}/cron/{cron}/runs", s.need(V, s.getCronRuns))
	mux.HandleFunc("GET /api/apps/{name}/scan", s.need(V, s.getAppScan))
	mux.HandleFunc("GET /api/apps/{name}/security", s.need(V, s.getAppSecurity))                     // the app's security checklist: checks per service, score, one-click patches
	mux.HandleFunc("GET /api/projects/{project}/security", s.need(V, s.getProjectSecurity))          // the project's apps by security score, lowest first
	mux.HandleFunc("DELETE /api/apps/{name}/security/secret-leaks", s.need(D, s.dismissSecretLeaks)) // dismiss the secret_output finding (keys the app printed)
	mux.HandleFunc("GET /api/apps/{name}/volumes", s.need(V, s.getAppVolumes))
	mux.HandleFunc("POST /api/apps/{name}/volumes/move", s.need(D, s.moveAppVolumes)) // between a node and shared storage
	mux.HandleFunc("GET /api/addons/{name}/volumes", s.need(V, s.getDBVolumes))
	mux.HandleFunc("GET /api/volumes", s.need(A, s.listVolumes))
	mux.HandleFunc("POST /api/volumes/measure", s.need(A, s.measureVolumes))
	mux.HandleFunc("POST /api/apps/{name}/scan", s.need(D, s.scanApp))
	mux.HandleFunc("GET /api/scans", s.need(V, s.listScans))
	mux.HandleFunc("GET /api/scans/packages", s.need(V, s.searchPackages))
	mux.HandleFunc("GET /api/apps/{name}/packages", s.need(V, s.appPackages))
	mux.HandleFunc("GET /api/apps/{name}/sbom", s.need(V, s.appSBOM))
	mux.HandleFunc("GET /api/apps/{name}/licenses", s.need(V, s.appLicenses)) // licenses of the app's image and the license policies' verdicts; ?format=csv
	mux.HandleFunc("GET /api/scans/licenses", s.need(V, s.scanLicenses))      // license summary and violations of every app the caller sees
	mux.HandleFunc("GET /api/apps/{name}/builds/{id}/sbom", s.need(V, s.appSBOM))
	mux.HandleFunc("POST /api/projects/{project}/signatures/verify", s.need(V, s.verifySignature))
	mux.HandleFunc("GET /api/signatures/trust-root", s.need(V, s.getTrustRoot))
	mux.HandleFunc("GET /api/scanning", s.need(V, s.getScanning))
	mux.HandleFunc("GET /api/components", s.need(A, s.listComponents))
	mux.HandleFunc("GET /api/components/{key}", s.need(A, s.getComponent))
	mux.HandleFunc("DELETE /api/components/{key}", s.need(A, s.deleteComponent))
	mux.HandleFunc("PUT /api/components/{key}", s.need(A, s.putComponent))
	mux.HandleFunc("GET /api/components/{key}/install", s.need(A, s.getComponentInstall))
	mux.HandleFunc("POST /api/components/{key}/plan", s.need(A, s.planComponent))
	mux.HandleFunc("GET /api/registry", s.need(A, s.getManagedRegistry))
	mux.HandleFunc("PUT /api/registry", s.need(A, s.putManagedRegistry))
	mux.HandleFunc("POST /api/registry/test", s.need(A, s.testRegistryStorage))
	mux.HandleFunc("GET /api/registry/retention", s.need(A, s.getImageRetention))
	mux.HandleFunc("PUT /api/registry/retention", s.need(A, s.putImageRetention))
	mux.HandleFunc("POST /api/registry/retention/run", s.need(A, s.runImageRetention))
	mux.HandleFunc("GET /api/system/rerender", s.need(A, s.getRerender))
	mux.HandleFunc("POST /api/system/rerender", s.need(A, s.runRerender))
	mux.HandleFunc("GET /api/job-drift", s.need(A, s.getJobDrift))                   // jobs changed outside flotila
	mux.HandleFunc("POST /api/job-drift/{id}/restore", s.need(A, s.restoreJobDrift)) // register flotila's version again
	mux.HandleFunc("POST /api/job-drift/{id}/accept", s.need(A, s.acceptJobDrift))   // keep the change as known
	mux.HandleFunc("PUT /api/scanning", s.need(A, s.putScanning))
	mux.HandleFunc("POST /api/apps/{name}/cron/{cron}/run", s.need(D, s.runCron))
	mux.HandleFunc("GET /api/templates", s.need(V, s.listTemplates))
	mux.HandleFunc("GET /api/templates/{name}", s.need(V, s.getTemplate))
	mux.HandleFunc("PUT /api/templates/{name}", s.need(A, s.putTemplate))
	mux.HandleFunc("DELETE /api/templates/{name}", s.need(A, s.deleteTemplate))
	mux.HandleFunc("POST /api/templates/{name}/deploy", s.needAny(D, s.deployTemplate))
	mux.HandleFunc("POST /api/apps/{name}/template", s.need(V, s.appTemplate))
	mux.HandleFunc("POST /api/apps/{name}/fit", s.need(D, s.fitAppRoute))                    // capacity check of a spec (capacity.go)
	mux.HandleFunc("GET /api/apps/{name}/template-update", s.need(V, s.getTemplateUpdate))   // what a newer version of its template would change
	mux.HandleFunc("POST /api/apps/{name}/template-update", s.need(D, s.postTemplateUpdate)) // apply the chosen changes as one PATCH (or a rollout with backup)
	mux.HandleFunc("GET /api/template-updates", s.need(V, s.listTemplateUpdates))            // apps from templates and the newer versions found
	mux.HandleFunc("POST /api/apps/{name}/clone", s.need(D, s.cloneApp))
	mux.HandleFunc("GET /api/template-registries", s.need(V, s.listTemplateRegistries))
	mux.HandleFunc("GET /api/template-registries/{name}", s.need(V, s.getTemplateRegistry))
	mux.HandleFunc("GET /api/template-logos/{name}/{template}", s.need(V, s.getTemplateLogo))
	mux.HandleFunc("PUT /api/template-registries/{name}", s.need(A, s.putTemplateRegistry))
	mux.HandleFunc("DELETE /api/template-registries/{name}", s.need(A, s.deleteTemplateRegistry))
	mux.HandleFunc("POST /api/template-registries/{name}/refresh", s.need(A, s.postTemplateRegistryRefresh))
	mux.HandleFunc("POST /api/projects/{project}/environments", s.need(A, s.cloneEnvironment))
	mux.HandleFunc("GET /api/projects/{project}/references", s.need(V, s.getReferences)) // what env values and files in an environment may reference
	mux.HandleFunc("GET /api/projects/{project}/env-groups", s.need(V, s.listEnvGroups))
	mux.HandleFunc("GET /api/projects/{project}/env-groups/{group}", s.need(V, s.getEnvGroup))
	mux.HandleFunc("PUT /api/projects/{project}/env-groups/{group}", s.need(D, s.gate("group.put", s.putEnvGroup)))
	mux.HandleFunc("PATCH /api/projects/{project}/env-groups/{group}", s.need(D, s.gate("group.patch", s.patchEnvGroup)))
	mux.HandleFunc("DELETE /api/projects/{project}/env-groups/{group}", s.need(D, s.gate("group.delete", s.deleteEnvGroup)))
	mux.HandleFunc("POST /api/projects/{project}/env-groups/{group}/rotate", s.need(D, s.rotateGroupEnv)) // new generated values for keys of the group (envrotate.go)
	mux.HandleFunc("GET /api/projects/{project}/ci-trust", s.need(V, s.listCITrust))
	mux.HandleFunc("GET /api/projects/{project}/badges", s.need(A, s.listBadges))
	mux.HandleFunc("POST /api/projects/{project}/badges", s.need(A, s.createBadge))
	mux.HandleFunc("DELETE /api/projects/{project}/badges/{id}", s.need(A, s.deleteBadge))
	mux.HandleFunc("GET /api/projects/{project}/shares", s.need(A, s.listProjectShares)) // share links of the project (shares.go)
	mux.HandleFunc("POST /api/shares", s.needAny(D, s.createShare))                      // a share link: a masked snapshot of logs, a trace, a deploy diff or an error group
	mux.HandleFunc("GET /api/shares", s.need(V, s.listShares))                           // the caller's own share links
	mux.HandleFunc("DELETE /api/shares/{id}", s.needAny(D, s.deleteShare))               // revoke a share link (its maker or the project's admin)
	mux.HandleFunc("GET /api/projects/{project}/trash", s.need(D, s.listTrash))
	mux.HandleFunc("POST /api/projects/{project}/trash/{id}/restore", s.need(A, s.restoreTrash))
	mux.HandleFunc("DELETE /api/projects/{project}/trash/{id}", s.need(A, s.deleteTrash))
	mux.HandleFunc("GET /api/certificates", s.need(A, s.listAllCertificates))
	mux.HandleFunc("GET /api/domains/expiry", s.need(A, s.getDomainExpiry))                                 // registrations of every served domain (domainexpiry.go)
	mux.HandleFunc("POST /api/domains/expiry/refresh", s.need(A, s.refreshDomainExpiry))                    // {domain?}: look up now
	mux.HandleFunc("PUT /api/domains/expiry/settings", s.need(A, s.putDomainExpirySettings))                // {warn_days}
	mux.HandleFunc("GET /api/projects/{project}/domains/expiry", s.need(A, s.getProjectDomainExpiry))       // the project's domains
	mux.HandleFunc("POST /api/projects/{project}/domains/expiry/refresh", s.need(A, s.refreshDomainExpiry)) // {domain?}
	mux.HandleFunc("GET /api/projects/{project}/certificates", s.need(A, s.listCertificates))
	mux.HandleFunc("POST /api/projects/{project}/certificates", s.need(A, s.createCertificate))
	mux.HandleFunc("DELETE /api/projects/{project}/certificates/{id}", s.need(A, s.deleteCertificate))
	mux.HandleFunc("GET /api/projects/{project}/registry", s.need(V, s.getRegistryProject))            // the project's logins in the managed build registry (no passwords)
	mux.HandleFunc("POST /api/projects/{project}/registry/rotate", s.need(A, s.rotateRegistryProject)) // new passwords for the project's registry logins
	mux.HandleFunc("PUT /api/projects/{project}/ci-trust/{name}", s.need(A, s.putCITrust))
	mux.HandleFunc("GET /api/projects/{project}/access-review", s.need(A, s.getAccessReview))                  // who has access to the project, how, flagged; ?format=csv
	mux.HandleFunc("POST /api/projects/{project}/access-review/attest", s.need(A, s.attestAccessReview))       // mark the project's access as reviewed (who, when, note)
	mux.HandleFunc("PUT /api/projects/{project}/access-review/settings", s.need(A, s.putAccessReviewSettings)) // review reminder interval in days (0 = off)
	mux.HandleFunc("DELETE /api/projects/{project}/ci-trust/{name}", s.need(A, s.deleteCITrust))
	mux.HandleFunc("GET /api/projects/{project}/secret-stores", s.need(V, s.listSecretStores))
	mux.HandleFunc("GET /api/projects/{project}/secret-stores/{store}", s.need(V, s.getSecretStore))
	mux.HandleFunc("PUT /api/projects/{project}/secret-stores/{store}", s.need(A, s.putSecretStore))
	mux.HandleFunc("DELETE /api/projects/{project}/secret-stores/{store}", s.need(A, s.deleteSecretStore))
	mux.HandleFunc("POST /api/projects/{project}/secret-stores/{store}/test", s.need(D, s.testSecretStore))
	mux.HandleFunc("GET /api/projects/{project}/log-drains", s.need(V, s.listLogDrains))
	mux.HandleFunc("GET /api/projects/{project}/log-drains/{drain}", s.need(V, s.getLogDrain))
	mux.HandleFunc("PUT /api/projects/{project}/log-drains/{drain}", s.need(A, s.putLogDrain))
	mux.HandleFunc("DELETE /api/projects/{project}/log-drains/{drain}", s.need(A, s.deleteLogDrain))
	mux.HandleFunc("POST /api/projects/{project}/log-drains/{drain}/test", s.need(D, s.testLogDrain))
	mux.HandleFunc("GET /api/projects/{project}/log-exclusions", s.need(V, s.listLogExclusions))            // a project's log exclusion filters with their dropped-line counters
	mux.HandleFunc("PUT /api/projects/{project}/log-exclusions", s.need(A, s.putLogExclusions))             // replace the project's log exclusion filters
	mux.HandleFunc("POST /api/projects/{project}/log-exclusions/preview", s.need(V, s.previewLogExclusion)) // try one rule on the newest lines of its scope
	mux.HandleFunc("DELETE /api/projects/{project}/environments/{env}", s.need(A, s.deleteEnvironment))
	mux.HandleFunc("PATCH /api/projects/{project}/environments/{env}", s.need(A, s.patchEnvironment))
	mux.HandleFunc("GET /api/projects/{project}/env-schedules", s.need(V, s.listEnvSchedules))
	mux.HandleFunc("GET /api/projects/{project}/environments/{env}/schedule", s.need(V, s.getEnvSchedule))
	mux.HandleFunc("PUT /api/projects/{project}/environments/{env}/schedule", s.need(A, s.putEnvSchedule))
	mux.HandleFunc("DELETE /api/projects/{project}/environments/{env}/schedule", s.need(A, s.deleteEnvSchedule))
	mux.HandleFunc("POST /api/projects/{project}/environments/{env}/schedule/override", s.need(D, s.overrideEnvSchedule))
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/me", s.need(V, s.me))
	mux.HandleFunc("PUT /api/me/password", s.need(V, s.changePassword))
	mux.HandleFunc("GET /api/me/tokens", s.need(V, s.listTokens))
	mux.HandleFunc("GET /api/me/contacts", s.need(V, s.getContacts))
	mux.HandleFunc("PUT /api/me/contacts", s.need(V, s.putContacts))
	mux.HandleFunc("POST /api/me/contacts/test", s.need(V, s.testContacts))
	mux.HandleFunc("GET /api/me/notifications", s.need(V, s.getNotifyPrefs))
	mux.HandleFunc("PUT /api/me/notifications", s.need(V, s.putNotifyPrefs))
	mux.HandleFunc("GET /api/todo", s.need(V, s.getTodo))                             // what the caller should do next, worst first (todo.go)
	mux.HandleFunc("GET /api/me/inbox", s.need(V, s.getInbox))                        // the in-app inbox (inbox.go)
	mux.HandleFunc("POST /api/me/inbox/read", s.need(V, s.markInboxRead))             // {"ids"} or {"all":true}
	mux.HandleFunc("GET /api/me/prefs", s.need(V, s.getUserPrefs))                    // own UI preferences: pins (userprefs.go)
	mux.HandleFunc("PUT /api/me/prefs", s.need(V, s.putUserPrefs))                    // {"pins","version"}
	mux.HandleFunc("GET /api/me/slack", s.need(V, s.getMySlack))                      // the caller's Slack links, channels with buttons
	mux.HandleFunc("POST /api/me/slack/code", s.need(V, s.createSlackCode))           // a one-time code for /flotila link CODE (10 minutes)
	mux.HandleFunc("DELETE /api/me/slack/links/{id}", s.need(V, s.deleteMySlackLink)) // unlink a Slack account
	mux.HandleFunc("GET /api/me/oncall/calendar", s.need(V, s.getMyCalendarFeed))
	mux.HandleFunc("POST /api/me/oncall/calendar", s.need(V, s.createMyCalendarFeed))
	mux.HandleFunc("DELETE /api/me/oncall/calendar", s.need(V, s.deleteMyCalendarFeed))
	mux.HandleFunc("GET /api/users/{name}/contacts", s.need(A, s.getContacts))
	mux.HandleFunc("PUT /api/users/{name}/contacts", s.need(A, s.putContacts))
	mux.HandleFunc("GET /api/oncall/schedules", s.need(V, s.listSchedules))
	mux.HandleFunc("GET /api/oncall/schedules/{id}", s.need(V, s.getSchedule))
	mux.HandleFunc("PUT /api/oncall/schedules/{id}", s.needAny(D, s.putSchedule))
	mux.HandleFunc("DELETE /api/oncall/schedules/{id}", s.needAny(D, s.deleteSchedule))
	mux.HandleFunc("PUT /api/oncall/schedules/{id}/overrides", s.needAny(D, s.putOverrides))
	mux.HandleFunc("GET /api/oncall/schedules/{id}/calendar.ics", s.need(V, s.scheduleCalendar)) // the schedule's shifts as iCalendar
	mux.HandleFunc("GET /api/oncall/policies", s.need(V, s.listPolicies))
	mux.HandleFunc("PUT /api/oncall/policies/{id}", s.needAny(D, s.putPolicy))
	mux.HandleFunc("DELETE /api/oncall/policies/{id}", s.needAny(D, s.deletePolicy))
	mux.HandleFunc("GET /api/oncall/incidents", s.need(V, s.listIncidents))
	mux.HandleFunc("GET /api/oncall/incidents/{id}", s.need(V, s.getIncident))
	mux.HandleFunc("POST /api/oncall/incidents/{id}/ack", s.needAny(D, s.incidentAction))
	mux.HandleFunc("POST /api/oncall/incidents/{id}/resolve", s.needAny(D, s.incidentAction))
	mux.HandleFunc("GET /api/oncall/incidents/stats", s.need(V, s.incidentStatsAPI))
	mux.HandleFunc("POST /api/oncall/incidents/{id}/notes", s.needAny(D, s.addIncidentNote))
	mux.HandleFunc("GET /api/comments/{kind}/{id}", s.need(V, s.listComments))               // a comment thread on a deploy (<app>:<seq>), approval, build (<app>:<build>) or incident (comments.go)
	mux.HandleFunc("POST /api/comments/{kind}/{id}", s.need(V, s.addComment))                // {"text"}: Markdown, @user/@team mentions notified
	mux.HandleFunc("PATCH /api/comments/{kind}/{id}/{comment}", s.need(V, s.editComment))    // the author edits their comment
	mux.HandleFunc("DELETE /api/comments/{kind}/{id}/{comment}", s.need(V, s.deleteComment)) // the author or an admin of the project
	mux.HandleFunc("GET /api/oncall/incidents/{id}/postmortem", s.need(V, s.getPostmortem))
	mux.HandleFunc("PUT /api/oncall/incidents/{id}/postmortem", s.needAny(D, s.putPostmortem))
	mux.HandleFunc("DELETE /api/oncall/incidents/{id}/postmortem", s.needAny(D, s.deletePostmortem))
	mux.HandleFunc("POST /api/oncall/incidents/{id}/postmortem/publish", s.needAny(D, s.publishPostmortem))
	mux.HandleFunc("GET /api/oncall/inbound", s.need(V, s.listAlertEndpoints))
	mux.HandleFunc("PUT /api/oncall/inbound/{id}", s.needAny(D, s.putAlertEndpoint))
	mux.HandleFunc("DELETE /api/oncall/inbound/{id}", s.needAny(D, s.deleteAlertEndpoint))
	mux.HandleFunc("GET /api/oncall/settings", s.need(V, s.getOncallSettings))
	mux.HandleFunc("PUT /api/oncall/settings", s.need(A, s.putOncallSettings))
	mux.HandleFunc("POST /api/me/tokens", s.need(V, s.idempotent(s.createToken)))
	mux.HandleFunc("DELETE /api/me/tokens/{id}", s.need(V, s.deleteToken))
	mux.HandleFunc("PATCH /api/me/tokens/{id}", s.need(V, s.patchToken))
	mux.HandleFunc("GET /api/me/totp", s.need(V, s.totpStatus))
	mux.HandleFunc("POST /api/me/totp", s.need(V, s.totpSetup))
	mux.HandleFunc("POST /api/me/totp/confirm", s.need(V, s.totpConfirm))
	mux.HandleFunc("POST /api/me/totp/recovery", s.need(V, s.totpRecovery))
	mux.HandleFunc("DELETE /api/me/totp", s.need(V, s.totpDisable))
	mux.HandleFunc("DELETE /api/users/{name}/totp", s.need(A, s.resetTOTP))
	mux.HandleFunc("GET /api/me/passkeys", s.need(V, s.listPasskeys))
	mux.HandleFunc("POST /api/me/passkeys/options", s.need(V, s.passkeyOptions))
	mux.HandleFunc("POST /api/me/passkeys", s.need(V, s.addPasskey))
	mux.HandleFunc("PATCH /api/me/passkeys/{id}", s.need(V, s.renamePasskey))
	mux.HandleFunc("DELETE /api/me/passkeys/{id}", s.need(V, s.deletePasskey))
	mux.HandleFunc("DELETE /api/users/{name}/passkeys", s.need(A, s.resetPasskeys))
	mux.HandleFunc("GET /api/me/sessions", s.need(V, s.listSessions))
	mux.HandleFunc("DELETE /api/me/sessions", s.need(V, s.deleteSessions))
	mux.HandleFunc("DELETE /api/me/sessions/{id}", s.need(V, s.deleteSession))
	mux.HandleFunc("GET /api/users/{name}/sessions", s.need(A, s.listSessions))
	mux.HandleFunc("DELETE /api/users/{name}/sessions", s.need(A, s.deleteSessions))
	mux.HandleFunc("DELETE /api/users/{name}/sessions/{id}", s.need(A, s.deleteSession))
	mux.HandleFunc("GET /api/me/signins", s.need(V, s.listSignIns))
	mux.HandleFunc("GET /api/me/reauth", s.need(V, s.getReauth))                             // step-up: the window, the last confirmation, how to confirm
	mux.HandleFunc("POST /api/me/reauth", s.need(V, s.postReauth))                           // confirm with {password, code} or {passkey}; the window starts again
	mux.HandleFunc("POST /api/me/reauth/passkey/options", s.need(V, s.reauthPasskeyOptions)) // a passkey request to confirm with
	mux.HandleFunc("GET /api/users/{name}/signins", s.need(A, s.listSignIns))
	mux.HandleFunc("GET /api/sso", s.open(s.publicSSO))
	mux.HandleFunc("GET /api/invites/{token}", s.open(s.getInvite))
	mux.HandleFunc("POST /api/invites/{token}/accept", s.open(s.acceptInvite))
	mux.HandleFunc("GET /invite/{token}", s.open(s.inviteRedirect))
	mux.HandleFunc("GET /api/sso/{name}/login", s.open(s.ssoLogin))
	mux.HandleFunc("GET /api/sso/{name}/callback", s.open(s.ssoCallback))
	mux.HandleFunc("POST /api/sso/{name}/callback", s.open(s.samlACS))
	mux.HandleFunc("GET /api/sso/{name}/metadata", s.open(s.samlMetadata))
	mux.HandleFunc("GET /api/edge", s.need(A, s.getEdge))
	mux.HandleFunc("GET /api/edge/routes", s.need(A, s.getEdgeRoutes))
	mux.HandleFunc("GET /api/edge/certificates", s.need(A, s.getEdgeCertificates))
	mux.HandleFunc("GET /api/edge/waf", s.need(A, s.getEdgeWAF))
	mux.HandleFunc("PUT /api/edge/settings", s.need(A, s.putEdgeSettings))
	mux.HandleFunc("GET /api/edge/dns", s.need(A, s.getEdgeDNS))
	mux.HandleFunc("PUT /api/edge/dns", s.need(A, s.putEdgeDNS))
	mux.HandleFunc("DELETE /api/edge/dns", s.need(A, s.deleteEdgeDNS))
	mux.HandleFunc("POST /api/edge/dns/sync", s.need(A, s.syncEdgeDNSNow))
	mux.HandleFunc("GET /api/edge/pages", s.need(A, s.getEdgePages))
	mux.HandleFunc("PUT /api/edge/pages", s.need(A, s.putEdgePages))
	mux.HandleFunc("GET /api/crowdsec", s.need(A, s.getCrowdSec))
	mux.HandleFunc("PUT /api/crowdsec", s.need(A, s.putCrowdSec))
	mux.HandleFunc("GET /api/crowdsec/decisions", s.need(A, s.crowdsecDecisions))
	mux.HandleFunc("POST /api/crowdsec/decisions", s.need(A, s.crowdsecBan))
	mux.HandleFunc("DELETE /api/crowdsec/decisions/{id}", s.need(A, s.crowdsecUnblock))
	mux.HandleFunc("GET /api/crowdsec/alerts", s.need(A, s.crowdsecAlerts))
	mux.HandleFunc("GET /api/cluster", s.need(A, s.cluster))
	mux.HandleFunc("GET /api/health/checks", s.need(A, s.getHealthChecks))
	mux.HandleFunc("GET /api/pools", s.need(V, s.listPools))
	mux.HandleFunc("PUT /api/cluster/scheduler", s.need(A, s.putScheduler))        // {algorithm}: fill nodes or spread (schedulermode.go)
	mux.HandleFunc("GET /api/cluster/rebalance", s.need(A, s.getRebalance))        // the moves that would even out the nodes, the last run (rebalance.go)
	mux.HandleFunc("POST /api/cluster/rebalance", s.need(A, s.startRebalance))     // {moves}: start them
	mux.HandleFunc("DELETE /api/cluster/rebalance", s.need(A, s.stopRebalance))    // stop after the move under way
	mux.HandleFunc("GET /api/cluster/builds", s.need(A, s.getBuildSettings))       // where builds run, how many at once, running and waiting (buildqueue.go)
	mux.HandleFunc("PUT /api/cluster/builds", s.need(A, s.putBuildSettings))       // {pool, max_running}
	mux.HandleFunc("PUT /api/cluster/database-pool", s.need(A, s.putDatabasePool)) // {pool}: where new databases go
	mux.HandleFunc("GET /api/images/inspect", s.needAny(D, s.getImageInspect))     // an image's config: ports, volumes, user, health (?image=&project=)
	mux.HandleFunc("GET /api/cluster/metrics", s.need(A, s.clusterHistory))
	mux.HandleFunc("GET /api/cluster/capacity", s.need(A, s.getCapacity))       // per pool, trend, forecast (capacity.go)
	mux.HandleFunc("GET /api/cluster/control-plane", s.need(A, s.controlPlane)) // this replica's metrics
	mux.HandleFunc("POST /api/cluster/join", s.need(A, s.joinCommand))
	mux.HandleFunc("GET /api/cluster/clouds/{name}", s.need(A, s.nodeCloudOffer))     // what a cloud account has for a new node
	mux.HandleFunc("POST /api/cluster/nodes", s.need(A, s.idempotent(s.createNode)))  // a client node in a cloud account
	mux.HandleFunc("DELETE /api/cluster/machines/{name}", s.need(A, s.removeMachine)) // one that never joined
	mux.HandleFunc("POST /api/cluster/nodes/{id}/drain", s.need(A, s.drainNode))
	mux.HandleFunc("DELETE /api/cluster/nodes/{id}/drain", s.need(A, s.undrainNode))
	mux.HandleFunc("PUT /api/cluster/nodes/{id}/eligibility", s.need(A, s.nodeEligibility))
	mux.HandleFunc("DELETE /api/cluster/nodes/{id}", s.need(A, s.removeNode))        // ?force=true: its machine with volumes
	mux.HandleFunc("GET /api/cluster/nodes/{id}/meta", s.need(A, s.getNodeMeta))     // static + dynamic meta
	mux.HandleFunc("PATCH /api/cluster/nodes/{id}/meta", s.need(A, s.patchNodeMeta)) // set / unset dynamic meta
	mux.HandleFunc("POST /api/cluster/nodes/{id}/maintenance", s.need(A, s.addNodeMaint))
	mux.HandleFunc("GET /api/cluster/maintenance", s.need(A, s.listNodeMaint))
	mux.HandleFunc("POST /api/cluster/maintenance/{id}/end", s.need(A, s.endNodeMaint))
	mux.HandleFunc("DELETE /api/cluster/maintenance/{id}", s.need(A, s.deleteNodeMaint))
	mux.HandleFunc("GET /api/cluster/upgrade", s.need(A, s.getUpgrade))
	mux.HandleFunc("GET /api/cluster/network-isolation", s.need(A, s.getNetiso))   // settings, dry run per project, nodes
	mux.HandleFunc("PUT /api/cluster/network-isolation", s.need(A, s.putNetiso))   // mode off/audit/enforce, trusted jobs
	mux.HandleFunc("GET /api/shared-storage", s.need(A, s.getSharedStorage))       // database servers, nodes, volumes
	mux.HandleFunc("GET /api/shared-storage/metrics", s.need(A, s.storageHistory)) // ?range=
	mux.HandleFunc("PUT /api/shared-storage", s.need(A, s.putSharedStorage))
	mux.HandleFunc("DELETE /api/shared-storage", s.need(A, s.deleteSharedStorage))
	mux.HandleFunc("POST /api/shared-storage/servers", s.need(A, s.addStorageServer))                  // the command that installs a database server
	mux.HandleFunc("GET /api/shared-storage/clouds/{name}", s.need(A, s.storageCloudOffer))            // what a cloud account has for a new one
	mux.HandleFunc("DELETE /api/shared-storage/servers/{name}", s.need(A, s.removeStorageServer))      // ?force=true
	mux.HandleFunc("POST /api/shared-storage/update", s.need(A, s.startStorageUpdate))                 // the servers' packages, one server at a time
	mux.HandleFunc("POST /api/shared-storage/servers/{name}/primary", s.need(A, s.makeStoragePrimary)) // the standby takes over
	mux.HandleFunc("POST /api/shared-storage/backup", s.need(A, s.backupSharedStorage))                // of the metadata, now
	mux.HandleFunc("POST /api/shared-storage/restore", s.need(A, s.restoreStorageMetadata))            // the metadata from its backup
	mux.HandleFunc("POST /api/shared-storage/copy", s.need(A, s.copySharedStorage))                    // the files to the second bucket, now
	mux.HandleFunc("POST /api/shared-storage/copy/restore", s.need(A, s.restoreSharedStorage))         // missing files back from there
	mux.HandleFunc("DELETE /api/shared-storage/volumes/{name}", s.need(A, s.deleteSharedVolume))       // one no app uses
	mux.HandleFunc("POST /api/shared-storage/volumes/{name}/detach", s.need(A, s.detachSharedVolume))  // take it from its node
	mux.HandleFunc("POST /api/cluster/upgrade", s.need(A, s.startUpgrade))
	mux.HandleFunc("POST /api/cluster/upgrade/cancel", s.need(A, s.cancelUpgrade))
	mux.HandleFunc("POST /api/cluster/upgrade/resume", s.need(A, s.resumeUpgrade))
	mux.HandleFunc("GET /api/github/apps", s.need(D, s.listGitHubApps))
	mux.HandleFunc("POST /api/github/apps", s.need(A, s.createGitHubApp))
	mux.HandleFunc("GET /api/github/apps/{name}", s.need(D, s.getGitHubApp))
	mux.HandleFunc("DELETE /api/github/apps/{name}", s.need(A, s.deleteGitHubApp))
	// GitHub redirects here cross-site (no SameSite=Strict session): the
	// one-time state an admin started the flow with authenticates it.
	mux.HandleFunc("GET /api/github/apps/{name}/created", s.githubAppCreated)
	mux.HandleFunc("GET /api/github/apps/{name}/repos", s.need(D, s.githubRepos))
	mux.HandleFunc("GET /api/github/apps/{name}/branches", s.need(D, s.githubBranches))
	mux.HandleFunc("GET /api/git/connections", s.need(D, s.listGitConns))
	mux.HandleFunc("GET /api/git/connections/{name}", s.need(D, s.getGitConn))
	mux.HandleFunc("PUT /api/git/connections/{name}", s.need(A, s.putGitConn))
	mux.HandleFunc("DELETE /api/git/connections/{name}", s.need(A, s.deleteGitConn))
	mux.HandleFunc("GET /api/git/connections/{name}/repos", s.need(D, s.gitConnRepos))
	mux.HandleFunc("GET /api/git/connections/{name}/branches", s.need(D, s.gitConnBranches))
	mux.HandleFunc("GET /api/backups/repository", s.need(A, s.getBackupRepo))        // the primary backup repository (admin); secrets never returned
	mux.HandleFunc("PUT /api/backups/repository", s.need(A, s.putBackupRepo))        // set, change or remove it; omitted secrets kept; starts a test
	mux.HandleFunc("POST /api/backups/repository/test", s.need(A, s.testBackupRepo)) // test it again (init: create one when none is there)
	mux.HandleFunc("GET /api/backups/copy", s.need(A, s.getBackupCopy))
	mux.HandleFunc("PUT /api/backups/copy", s.need(A, s.putBackupCopy))
	mux.HandleFunc("GET /api/backups/repositories", s.need(A, s.getBackupRepos))                   // backup repositories: checks and keys (admin)
	mux.HandleFunc("PUT /api/backups/repositories/{repo}/check", s.need(A, s.putRepoCheck))        // check settings: enabled, schedule, read_data_percent
	mux.HandleFunc("POST /api/backups/repositories/{repo}/check", s.need(A, s.runRepoCheck))       // run a check now
	mux.HandleFunc("POST /api/backups/repositories/{repo}/rotate-key", s.need(A, s.rotateRepoKey)) // start a key rotation; the new password once
	mux.HandleFunc("GET /api/registries", s.need(A, s.listRegistries))
	mux.HandleFunc("PUT /api/registries/{host}", s.need(A, s.putRegistry))
	mux.HandleFunc("DELETE /api/registries/{host}", s.need(A, s.deleteRegistry))
	mux.HandleFunc("GET /api/sso/providers", s.need(A, s.listSSOProviders))
	mux.HandleFunc("PUT /api/sso/providers/{name}", s.need(A, s.putSSOProvider))
	mux.HandleFunc("DELETE /api/sso/providers/{name}", s.need(A, s.deleteSSOProvider))
	mux.HandleFunc("GET /api/sso/providers/{name}/groups", s.need(A, s.ssoProviderGroups)) // last sign-in's groups per user and what the mappings gave
	mux.HandleFunc("POST /api/sso/providers/{name}/scim", s.need(A, s.putSCIMToken))
	mux.HandleFunc("DELETE /api/sso/providers/{name}/scim", s.need(A, s.deleteSCIMToken))
	s.scimRoutes(mux)
	mux.HandleFunc("GET /api/teams", s.need(A, s.listTeams))
	mux.HandleFunc("PUT /api/teams/{team}", s.need(A, s.putTeam))
	mux.HandleFunc("DELETE /api/teams/{team}", s.need(A, s.deleteTeam))
	mux.HandleFunc("GET /api/users", s.need(A, s.listUsers))
	mux.HandleFunc("GET /api/invites", s.need(A, s.listInvites))
	mux.HandleFunc("POST /api/invites", s.need(A, s.createInvite))
	mux.HandleFunc("DELETE /api/invites/{id}", s.need(A, s.revokeInvite))
	mux.HandleFunc("PUT /api/users/{name}", s.need(A, s.putUser))
	mux.HandleFunc("DELETE /api/users/{name}", s.need(A, s.deleteUser))
	mux.HandleFunc("GET /api/users/{name}/tokens", s.need(A, s.listTokens))
	mux.HandleFunc("POST /api/users/{name}/tokens", s.need(A, s.idempotent(s.createToken)))
	mux.HandleFunc("DELETE /api/users/{name}/tokens/{id}", s.need(A, s.deleteToken))
	mux.HandleFunc("PATCH /api/users/{name}/tokens/{id}", s.need(A, s.patchToken))
	mux.HandleFunc("GET /api/sessions/policy", s.need(V, s.getSessionPolicy))
	mux.HandleFunc("PUT /api/sessions/policy", s.need(A, s.putSessionPolicy))
	mux.HandleFunc("GET /api/rate-limits", s.need(A, s.getRateLimits))
	mux.HandleFunc("PUT /api/rate-limits", s.need(A, s.putRateLimits))
	mux.HandleFunc("GET /api/hardening", s.need(A, s.getHardening)) // root token mode, admin allowlist (hardening.go)
	mux.HandleFunc("PUT /api/hardening", s.need(A, s.putHardening))
	mux.HandleFunc("GET /api/announcements", s.need(V, s.listAnnouncements))                     // banners shown to the caller now (announcements.go); ?all=true
	mux.HandleFunc("GET /api/announcements/public", s.open(s.publicAnnouncements))               // public ones for the sign-in page, no sign-in
	mux.HandleFunc("POST /api/announcements", s.need(A, s.createAnnouncement))                   // {"title","body","level","starts","ends","projects","dismissible","public","notify","channels"}
	mux.HandleFunc("DELETE /api/announcements/{id}", s.need(A, s.deleteAnnouncement))            // remove one
	mux.HandleFunc("POST /api/announcements/{id}/dismiss", s.need(V, s.dismissAnnouncement))     // hide a dismissible one for the caller (own preferences)
	mux.HandleFunc("GET /api/hardening/lockdown", s.need(V, s.getLockdown))                      // whether a lockdown is on (lockdown.go); reason for admins
	mux.HandleFunc("POST /api/hardening/lockdown", s.need(A, s.postLockdown))                    // {"reason","scope","allow_tokens","revoke_sessions","revoke_tokens"}
	mux.HandleFunc("DELETE /api/hardening/lockdown", s.need(A, s.deleteLockdown))                // lift it
	mux.HandleFunc("GET /api/admin-approval", s.need(A, s.getAdminApprovalSettings))             // the two-person rule: setting, actions, admins (adminapproval.go)
	mux.HandleFunc("PUT /api/admin-approval", s.need(A, s.putAdminApprovalSettings))             // {enabled, actions}; while on, waits for another admin itself
	mux.HandleFunc("GET /api/admin-approvals", s.needAny(V, s.listAdminApprovals))               // requests waiting for a second admin (others' only for cluster admins)
	mux.HandleFunc("GET /api/admin-approvals/{id}", s.needAny(V, s.getAdminApproval))            // one request
	mux.HandleFunc("POST /api/admin-approvals/{id}/approve", s.need(A, s.approveAdminApproval))  // another admin: the request runs now as them
	mux.HandleFunc("POST /api/admin-approvals/{id}/reject", s.needAny(V, s.rejectAdminApproval)) // another admin rejects, who asked withdraws
	mux.HandleFunc("GET /api/two-factor/policy", s.need(V, s.getTwoFactorPolicy))
	mux.HandleFunc("PUT /api/two-factor/policy", s.need(A, s.putTwoFactorPolicy))
	mux.HandleFunc("GET /api/password-policy", s.need(V, s.getPasswordPolicy)) // minimum length and the breach check
	mux.HandleFunc("PUT /api/password-policy", s.need(A, s.putPasswordPolicy)) // {min_length, check_breached}
	mux.HandleFunc("GET /api/tokens/settings", s.need(V, s.getTokenSettings))
	mux.HandleFunc("PUT /api/tokens/settings", s.need(A, s.putTokenSettings))
	mux.HandleFunc("GET /api/tokens/unused", s.need(A, s.unusedTokens))
	mux.HandleFunc("GET /api/tokens/{id}/usage", s.need(V, s.getTokenUsage))   // a token's used scopes and projects against its grant, with narrowing suggestions
	mux.HandleFunc("GET /api/dormancy/policy", s.need(A, s.getDormancyPolicy)) // the dormant accounts and unused tokens policy
	mux.HandleFunc("PUT /api/dormancy/policy", s.need(A, s.putDormancyPolicy)) // set it
	mux.HandleFunc("GET /api/dormancy/preview", s.need(A, s.dormancyPreview))  // what it would act on now

	mux.HandleFunc("GET /api/notifications", s.need(A, s.listChannels))
	mux.HandleFunc("GET /api/alerts", s.need(A, s.listAlerts))
	mux.HandleFunc("GET /api/logs", s.need(V, s.searchLogs))
	mux.HandleFunc("GET /api/logs/tail", s.need(V, s.tailLogs))
	mux.HandleFunc("GET /api/logs/status", s.need(V, s.logsStatus))
	mux.HandleFunc("GET /api/logs/searches", s.need(V, s.listLogSearches))
	mux.HandleFunc("POST /api/logs/searches", s.need(V, s.saveLogSearch))
	mux.HandleFunc("DELETE /api/logs/searches/{id}", s.need(V, s.deleteLogSearch))
	mux.HandleFunc("POST /api/logs/searches/{id}/alert", s.need(A, s.logSearchAlert))
	mux.HandleFunc("GET /api/traces", s.need(V, s.searchTraces))
	mux.HandleFunc("GET /api/traces/status", s.need(V, s.tracesStatus))
	mux.HandleFunc("GET /api/traces/{id}", s.need(V, s.getTrace))
	mux.HandleFunc("GET /api/profiles/status", s.need(V, s.profilesStatus))
	mux.HandleFunc("GET /api/apps/{name}/profiles", s.need(V, s.getProfile))         // a service's flame graph in a window
	mux.HandleFunc("GET /api/apps/{name}/profiles/types", s.need(V, s.profileTypes)) // the profile types a service sent
	mux.HandleFunc("GET /api/apps/{name}/profiles/diff", s.need(V, s.diffProfile))   // two windows in one flame graph
	mux.HandleFunc("GET /api/alerts/history", s.need(A, s.alertHistory))
	mux.HandleFunc("PUT /api/alerts/rules/{name}", s.need(A, s.putAlertRule))
	mux.HandleFunc("DELETE /api/alerts/rules/{name}", s.need(A, s.deleteAlertRule))
	mux.HandleFunc("POST /api/alerts/silences", s.need(A, s.addSilence))
	mux.HandleFunc("DELETE /api/alerts/silences/{id}", s.need(A, s.deleteSilence))
	mux.HandleFunc("PUT /api/notifications/{name}", s.need(A, s.putChannel))
	mux.HandleFunc("DELETE /api/notifications/{name}", s.need(A, s.deleteChannel))
	mux.HandleFunc("POST /api/notifications/{name}/test", s.need(A, s.testChannel))
	mux.HandleFunc("POST /api/notifications/{name}/preview", s.need(A, s.previewTemplate)) // render a message template with sample data; "send" sends it

	mux.HandleFunc("GET /api/apps", s.need(V, s.listApps))
	mux.HandleFunc("GET /api/search", s.need(V, s.search))
	mux.HandleFunc("GET /api/apps/{name}", s.need(V, s.getApp))
	mux.HandleFunc("GET /api/apps/{name}/slo", s.need(V, s.getAppSLO))
	mux.HandleFunc("PUT /api/apps/{name}", s.need(D, s.gate("app.put", s.putApp)))
	mux.HandleFunc("PATCH /api/apps/{name}", s.need(D, s.gate("app.patch", s.patchApp)))
	mux.HandleFunc("GET /api/clouds", s.need(A, s.listClouds))
	mux.HandleFunc("GET /api/clouds/{name}", s.need(A, s.getCloud))
	mux.HandleFunc("PUT /api/clouds/{name}", s.need(A, s.putCloud))
	mux.HandleFunc("DELETE /api/clouds/{name}", s.need(A, s.deleteCloud))
	mux.HandleFunc("GET /api/clouds/{name}/options", s.need(A, s.cloudOptions))
	mux.HandleFunc("GET /api/autoscaling", s.need(A, s.listGroups))
	mux.HandleFunc("GET /api/autoscaling/{name}", s.need(A, s.getGroup))
	mux.HandleFunc("PUT /api/autoscaling/{name}", s.need(A, s.putGroup))
	mux.HandleFunc("DELETE /api/autoscaling/{name}", s.need(A, s.deleteGroup))
	mux.HandleFunc("POST /api/autoscaling/{name}/check", s.need(A, s.checkGroup))
	mux.HandleFunc("GET /api/slos", s.needAny(V, s.listSLOs))
	mux.HandleFunc("GET /api/events", s.need(V, s.listEvents))
	mux.HandleFunc("GET /api/events/verify", s.need(A, s.verifyEventChain))
	mux.HandleFunc("GET /api/events/export", s.need(A, s.exportEvents))
	mux.HandleFunc("GET /api/audit-stream", s.need(A, s.listAuditSinks))                   // audit log streaming: sinks with lag and errors
	mux.HandleFunc("GET /api/audit-stream/sinks/{name}", s.need(A, s.getAuditSink))        // one sink (credentials never returned)
	mux.HandleFunc("PUT /api/audit-stream/sinks/{name}", s.need(A, s.putAuditSink))        // create or change a sink
	mux.HandleFunc("DELETE /api/audit-stream/sinks/{name}", s.need(A, s.deleteAuditSink))  // remove a sink
	mux.HandleFunc("POST /api/audit-stream/sinks/{name}/test", s.need(A, s.testAuditSink)) // send a test event now
	mux.HandleFunc("GET /api/security/anomalies", s.need(A, s.listAnomalies))              // suspicious activity findings with the events behind them; ?open=true&limit=
	mux.HandleFunc("POST /api/security/anomalies/{id}/ack", s.need(A, s.ackAnomaly))       // acknowledge a finding ({"undo":true} opens it again)
	mux.HandleFunc("GET /api/security/anomalies/policy", s.need(A, s.getAnomalyPolicy))    // the detectors with their settings and defaults
	mux.HandleFunc("PUT /api/security/anomalies/policy", s.need(A, s.putAnomalyPolicy))    // turn detectors on/off, thresholds and windows

	// Responses to suspicious activity, address blocks (anomalyresponse.go, addressblocks.go).
	mux.HandleFunc("POST /api/security/anomalies/{id}/respond", s.need(A, s.respondAnomaly))             // respond to a finding: end_sessions, disable_user, revoke_token, block_address
	mux.HandleFunc("POST /api/security/anomalies/{id}/actions/{n}/undo", s.need(A, s.undoAnomalyAction)) // undo a response: enable the user, lift the block
	mux.HandleFunc("GET /api/security/blocks", s.need(A, s.listBlocks))                                  // temporary address blocks in force and the caller's address
	mux.HandleFunc("POST /api/security/blocks", s.need(A, s.postBlock))                                  // block an address or network for the API for a while
	mux.HandleFunc("DELETE /api/security/blocks/{id}", s.need(A, s.deleteBlock))                         // lift an address block
	mux.HandleFunc("GET /api/projects/{project}/webhooks", s.need(A, s.listWebhooks))
	mux.HandleFunc("GET /api/projects/{project}/webhooks/{hook}", s.need(A, s.getWebhook))
	mux.HandleFunc("PUT /api/projects/{project}/webhooks/{hook}", s.need(A, s.putWebhook))
	mux.HandleFunc("DELETE /api/projects/{project}/webhooks/{hook}", s.need(A, s.deleteWebhook))
	mux.HandleFunc("POST /api/projects/{project}/webhooks/{hook}/test", s.need(A, s.testWebhook))
	mux.HandleFunc("GET /api/checks", s.need(V, s.listChecks))
	mux.HandleFunc("GET /api/checks/{id}", s.need(V, s.getCheck))
	mux.HandleFunc("PUT /api/checks/{id}", s.needAny(D, s.putCheck))
	mux.HandleFunc("DELETE /api/checks/{id}", s.needAny(D, s.deleteCheck))
	mux.HandleFunc("POST /api/checks/{id}/run", s.needAny(D, s.runCheckNow))
	mux.HandleFunc("GET /api/status-pages", s.need(V, s.listStatusPages))
	mux.HandleFunc("GET /api/status-pages/{name}", s.need(V, s.getStatusPage))
	mux.HandleFunc("PUT /api/status-pages/{name}", s.needAny(D, s.putStatusPage))
	mux.HandleFunc("DELETE /api/status-pages/{name}", s.needAny(D, s.deleteStatusPage))
	mux.HandleFunc("POST /api/status-pages/{name}/incidents", s.needAny(D, s.createIncident))
	mux.HandleFunc("POST /api/status-pages/{name}/incidents/{id}", s.needAny(D, s.updateIncident))
	mux.HandleFunc("DELETE /api/status-pages/{name}/incidents/{id}", s.needAny(D, s.deleteIncident))
	mux.HandleFunc("GET /api/status-pages/{name}/subscribers", s.need(V, s.listStatusSubscribers))
	mux.HandleFunc("POST /api/status-pages/{name}/subscribers", s.needAny(D, s.addStatusSubscriber))
	mux.HandleFunc("DELETE /api/status-pages/{name}/subscribers/{id}", s.needAny(D, s.deleteStatusSubscriber))
	mux.HandleFunc("POST /api/status-pages/{name}/maintenance", s.needAny(D, s.createMaintenance))
	mux.HandleFunc("DELETE /api/status-pages/{name}/maintenance/{id}", s.needAny(D, s.deleteMaintenance))
	mux.HandleFunc("GET /api/status-pages/{name}/feed-token", s.needAny(D, s.statusFeedToken))
	mux.HandleFunc("POST /api/status-pages/{name}/feed-token", s.needAny(D, s.statusFeedToken))
	// Public status pages (no authentication).
	mux.HandleFunc("POST /hooks/slack/{channel}", s.open(s.slackHook)) // Slack's buttons and /flotila commands, signed with the channel's signing secret
	mux.HandleFunc("GET /ack/{token}", s.open(s.ackPage))
	mux.HandleFunc("POST /ack/{token}", s.open(s.ackPage))
	mux.HandleFunc("GET /oncall/ical/{file}", s.open(s.oncallFeed)) // a user's on-call calendar, the token is the secret
	mux.HandleFunc("GET /dl/dump/{token}", s.open(s.downloadDump))
	mux.HandleFunc("GET /badge/{token}", s.open(s.serveBadge)) // status badges, the token is the secret
	mux.HandleFunc("GET /s/{token}", s.open(s.serveShare))     // share links: a frozen, masked snapshot (shares.go)
	mux.HandleFunc("GET /status/{name}", s.open(s.publicStatusPage))
	mux.HandleFunc("GET /status/{name}/{rest...}", s.open(s.publicStatusPage))
	mux.HandleFunc("POST /status/{name}/{rest...}", s.open(s.publicStatusPage))
	// A sleeping service's domain, through the edge (sleep.go).
	mux.HandleFunc("GET /wake/_domain/{rest...}", s.wakePage)
	mux.HandleFunc("GET /_flotila/auth/check", s.edgeAuthCheck)
	// Uptime checks from the edge nodes: the probe's token (edgechecks.go).
	mux.HandleFunc("GET /_flotila/probe/checks", s.probeChecks)
	mux.HandleFunc("POST /_flotila/probe/results", s.probeResults)
	mux.HandleFunc("GET /_flotila/auth/start", s.edgeAuthStart)
	mux.HandleFunc("GET /_flotila/auth/callback", s.edgeAuthCallback)
	mux.HandleFunc("GET /_flotila/auth/logout", s.edgeAuthLogout)
	mux.HandleFunc("POST /wake/_domain/{rest...}", s.wakePage)
	mux.HandleFunc("GET /api/watches", s.need(V, s.listWatches))
	mux.HandleFunc("GET /api/watches/{name}", s.need(V, s.getWatch))
	mux.HandleFunc("PUT /api/watches/{name}", s.needAny(D, s.putWatch))
	mux.HandleFunc("DELETE /api/watches/{name}", s.needAny(D, s.deleteWatch))
	mux.HandleFunc("POST /api/watches/{name}/check", s.need(V, s.checkWatch))
	mux.HandleFunc("GET /api/rollouts", s.need(V, s.listRollouts))
	mux.HandleFunc("GET /api/access", s.needAny(V, s.listAccess))
	mux.HandleFunc("POST /api/access", s.needAny(V, s.requestAccess))
	mux.HandleFunc("POST /api/access/{id}/{action}", s.needAny(V, s.decideAccess))
	mux.HandleFunc("GET /api/approvals", s.needAny(V, s.listApprovals))
	mux.HandleFunc("GET /api/approvals/{id}", s.needAny(V, s.getApproval))
	mux.HandleFunc("GET /api/approvals/{id}/diff", s.needAny(V, s.approvalDiff))
	mux.HandleFunc("POST /api/approvals/{id}/approve", s.needAny(V, s.approve))
	mux.HandleFunc("POST /api/approvals/{id}/reject", s.needAny(V, s.reject))
	mux.HandleFunc("POST /api/rollouts", s.needAny(D, s.gate("rollout", s.createRollout)))
	mux.HandleFunc("GET /api/rollouts/{id}", s.need(V, s.getRollout))
	mux.HandleFunc("POST /api/rollouts/{id}/{action}", s.needAny(D, s.controlRollout))
	mux.HandleFunc("DELETE /api/apps/{name}", s.need(D, s.gate("app.delete", s.deleteApp)))
	mux.HandleFunc("GET /api/apps/{name}/status", s.need(V, s.status))
	mux.HandleFunc("GET /api/apps/{name}/deployment", s.need(V, s.deployment))
	mux.HandleFunc("GET /api/apps/{name}/explain", s.need(V, s.explainApp))
	mux.HandleFunc("GET /api/apps/{name}/progress", s.need(V, s.getProgress)) // the latest deploy as steps: build, approval, freeze, release, rollout, verification
	mux.HandleFunc("GET /api/apps/{name}/diagnose", s.need(V, s.getDiagnose)) // one checklist of what is wrong with the app and what to do
	mux.HandleFunc("GET /api/apps/{name}/traffic", s.need(V, s.getAppTraffic))
	mux.HandleFunc("GET /api/apps/{name}/canary", s.need(V, s.getCanary))
	mux.HandleFunc("POST /api/apps/{name}/canary/promote", s.need(D, s.promoteCanary))
	mux.HandleFunc("POST /api/apps/{name}/sleep", s.need(D, s.sleepApp))
	mux.HandleFunc("POST /api/apps/{name}/wake", s.need(D, s.wakeApp))
	mux.HandleFunc("POST /api/apps/{name}/pause", s.need(D, s.pauseApp))
	mux.HandleFunc("POST /api/apps/{name}/resume", s.need(D, s.resumeApp))
	mux.HandleFunc("POST /api/apps/{name}/restart", s.need(D, s.restartApp))
	mux.HandleFunc("POST /api/apps/bulk", s.needAny(D, s.bulkApps))
	mux.HandleFunc("POST /api/apps/{name}/canary/abort", s.need(D, s.abortCanary))
	mux.HandleFunc("PUT /api/apps/{name}/canary/weight", s.need(D, s.putCanaryWeight))
	mux.HandleFunc("POST /api/apps/{name}/build", s.need(D, s.idempotent(s.triggerBuild)))
	mux.HandleFunc("GET /api/apps/{name}/hooks", s.need(V, s.listDeployHooks))
	mux.HandleFunc("POST /api/apps/{name}/hooks", s.need(D, s.createDeployHook))
	mux.HandleFunc("DELETE /api/apps/{name}/hooks/{hook}", s.need(D, s.deleteDeployHook))
	mux.HandleFunc("GET /api/apps/{name}/scheduled", s.need(V, s.listScheduledDeploys))
	mux.HandleFunc("POST /api/apps/{name}/scheduled", s.need(D, s.createScheduledDeploy))
	mux.HandleFunc("DELETE /api/apps/{name}/scheduled/{id}", s.need(D, s.cancelScheduledDeploy))
	mux.HandleFunc("PATCH /api/apps/{name}/hooks/{hook}", s.need(D, s.patchDeployHook))
	mux.HandleFunc("POST /hooks/deploy/{token}", s.open(s.callDeployHook))
	mux.HandleFunc("POST /hooks/alerts/{token}", s.open(s.callAlertEndpoint))
	mux.HandleFunc("GET /api/apps/{name}/release", s.need(V, s.getRelease))
	mux.HandleFunc("POST /api/apps/{name}/release", s.need(D, s.gate("release", s.retryRelease)))
	mux.HandleFunc("POST /api/apps/{name}/source", s.need(D, s.gate("upload", s.uploadSource)))
	// For build jobs: the one-time token in the path is the credential.
	mux.HandleFunc("GET /api/sources/{token}", s.serveSource)
	mux.HandleFunc("GET /api/apps/{name}/runs", s.need(V, s.listRuns))
	mux.HandleFunc("POST /api/apps/{name}/runs", s.need(D, s.idempotent(s.startRun)))
	mux.HandleFunc("GET /api/apps/{name}/runs/{run}", s.need(V, s.getRun))
	mux.HandleFunc("DELETE /api/apps/{name}/runs/{run}", s.need(D, s.stopRun))
	mux.HandleFunc("GET /api/apps/{name}/builds", s.need(V, s.listBuilds))
	mux.HandleFunc("GET /api/apps/{name}/secret-scans", s.need(V, s.getSecretScans))           // the secret scans of the newest builds: findings as file, line, rule, hash (never a value)
	mux.HandleFunc("GET /api/apps/{name}/base-images", s.need(V, s.getBaseImages))             // the base images of the newest build, their digests and updates
	mux.HandleFunc("POST /api/apps/{name}/base-images/check", s.need(D, s.checkBaseImages))    // look up the base images now and act by source.base_updates
	mux.HandleFunc("GET /api/apps/{name}/deploy-key", s.need(V, s.getDeployKey))               // git over SSH: the deploy key's public half and the pinned host keys
	mux.HandleFunc("POST /api/apps/{name}/deploy-key", s.need(D, s.postDeployKey))             // rotate the deploy key or pin the host key again
	mux.HandleFunc("GET /api/apps/{name}/deploy-key/branches", s.need(D, s.deployKeyBranches)) // the SSH repository's branches, read with the deploy key
	mux.HandleFunc("GET /api/apps/{name}/images", s.need(V, s.listAppImages))
	mux.HandleFunc("DELETE /api/apps/{name}/images/{tag}", s.need(A, s.deleteAppImage))
	mux.HandleFunc("GET /api/apps/{name}/builds/{id}/logs", s.need(V, s.buildLogs))
	mux.HandleFunc("GET /api/apps/{name}/builds/{id}/explain", s.need(V, s.getBuildExplain))    // why a failed build failed: kind, summary, hint, the matching log lines
	mux.HandleFunc("GET /api/apps/{name}/builds/{id}/provenance", s.need(V, s.buildProvenance)) // the build's SLSA provenance attestation and its verification
	mux.HandleFunc("POST /api/apps/{name}/builds/{id}/deploy", s.need(D, s.gate("build.deploy", s.deployBuild)))
	mux.HandleFunc("GET /api/apps/{name}/logs", s.need(V, s.logs))
	mux.HandleFunc("GET /api/apps/{name}/deploys", s.need(V, s.listDeploys))
	mux.HandleFunc("GET /api/apps/{name}/undo", s.need(V, s.getUndo))  // whether the last change can be undone, and what comes back
	mux.HandleFunc("POST /api/apps/{name}/undo", s.need(D, s.undoApp)) // undo the last change through the gated PATCH (If-Match)
	mux.HandleFunc("GET /api/apps/{name}/deploys/diff", s.need(V, s.deployDiff))
	mux.HandleFunc("GET /api/apps/{name}/deploys/{seq}/notes", s.need(V, s.getReleaseNotes)) // release notes: generated from commits and settings, or the own text
	mux.HandleFunc("PUT /api/apps/{name}/deploys/{seq}/notes", s.need(D, s.putReleaseNotes)) // the deploy's own release notes (Markdown, 8 KiB; empty: generated)
	mux.HandleFunc("GET /api/apps/{name}/env/history", s.need(V, s.envHistory))
	mux.HandleFunc("POST /api/apps/{name}/env/rotate", s.need(D, s.rotateAppEnv)) // new generated values for env keys, like a PATCH (envrotate.go)
	mux.HandleFunc("GET /api/apps/{name}/notes", s.need(V, s.getNote))
	mux.HandleFunc("PUT /api/apps/{name}/notes", s.need(D, s.putNote))
	mux.HandleFunc("GET /api/apps/{name}/notes/versions/{version}", s.need(V, s.getNoteVersion))
	mux.HandleFunc("GET /api/addons/{name}/notes", s.need(V, s.getNote))
	mux.HandleFunc("PUT /api/addons/{name}/notes", s.need(D, s.putNote))
	mux.HandleFunc("GET /api/addons/{name}/notes/versions/{version}", s.need(V, s.getNoteVersion))
	mux.HandleFunc("GET /api/apps/{name}/env/ages", s.need(V, s.envAges))
	mux.HandleFunc("GET /api/apps/{name}/metrics", s.need(V, s.metrics))
	mux.HandleFunc("GET /api/apps/{name}/metrics/history", s.need(V, s.appHistory))
	mux.HandleFunc("GET /api/apps/{name}/markers", s.need(V, s.appMarkers))           // deploys, restarts, pauses, scaling in a chart's window
	mux.HandleFunc("GET /api/apps/{name}/activity", s.need(V, s.appActivity))         // the app's timeline: deploys, builds, env, alerts, incidents, approvals
	mux.HandleFunc("GET /api/apps/{name}/errors", s.need(V, s.getAppErrors))          // error groups from central logs (errors.go)
	mux.HandleFunc("GET /api/apps/{name}/errors/{group}", s.need(V, s.getAppError))   // one error group with its latest sample
	mux.HandleFunc("POST /api/apps/{name}/errors/{group}", s.need(D, s.postAppError)) // resolve, ignore or reopen an error group
	mux.HandleFunc("GET /api/apps/{name}/metrics/custom", s.need(V, s.appMetricCharts))
	mux.HandleFunc("GET /api/apps/{name}/metrics/custom/names", s.need(V, s.appMetricNames))
	mux.HandleFunc("GET /api/apps/{name}/metrics/custom/labels", s.need(V, s.appMetricLabels))
	mux.HandleFunc("GET /api/apps/{name}/metrics/custom/query", s.need(V, s.appMetricQuery))
	mux.HandleFunc("PUT /api/apps/{name}/metrics/custom/charts", s.need(D, s.putAppMetricCharts))
	mux.HandleFunc("GET /api/apps/{name}/verification", s.need(V, s.getVerification))
	mux.HandleFunc("GET /api/policies", s.need(V, s.getGlobalPolicies))
	mux.HandleFunc("PUT /api/policies", s.need(A, s.putGlobalPolicies))
	mux.HandleFunc("GET /api/projects/{project}/policies/violations", s.need(V, s.policyViolations))
	mux.HandleFunc("GET /api/apps/{name}/rightsizing", s.need(V, s.appRightsizing))
	mux.HandleFunc("GET /api/projects/{project}/rightsizing", s.need(V, s.projectRightsizing))
	mux.HandleFunc("GET /api/apps/{name}/scaling", s.need(V, s.appScaling))
	mux.HandleFunc("GET /api/apps/{name}/exec", s.need(D, s.exec))
	mux.HandleFunc("GET /api/addons/{name}/exec", s.need(A, s.exec))
	mux.HandleFunc("GET /api/apps/{name}/session-access", s.need(D, s.sessionAccess)) // what a terminal, file copy or proxy here needs: reason, approval; the caller's grant
	mux.HandleFunc("GET /api/addons/{name}/session-access", s.need(D, s.sessionAccess))
	mux.HandleFunc("GET /api/apps/{name}/files", s.need(D, s.downloadFiles))
	mux.HandleFunc("PUT /api/apps/{name}/files", s.need(D, s.uploadFiles))
	mux.HandleFunc("GET /api/apps/{name}/files/stat", s.need(D, s.statFiles))
	mux.HandleFunc("GET /api/addons/{name}/files", s.need(A, s.downloadFiles))
	mux.HandleFunc("PUT /api/addons/{name}/files", s.need(A, s.uploadFiles))
	mux.HandleFunc("GET /api/addons/{name}/files/stat", s.need(A, s.statFiles))
	mux.HandleFunc("GET /api/recordings", s.need(A, s.listRecordings))
	mux.HandleFunc("GET /api/recordings/settings", s.need(A, s.getRecordingSettings))
	mux.HandleFunc("PUT /api/recordings/settings", s.need(A, s.putRecordingSettings))
	mux.HandleFunc("GET /api/recordings/{id}", s.need(A, s.getRecording))
	mux.HandleFunc("GET /api/addons/{name}/users", s.need(V, s.getDBUsers))
	mux.HandleFunc("GET /api/addons/{name}/databases", s.need(V, s.getInnerDBs))
	mux.HandleFunc("DELETE /api/addons/{name}/databases/{database}", s.need(A, s.deleteInnerDB))
	mux.HandleFunc("POST /api/addons/{name}/users", s.need(A, s.createDBUser))
	mux.HandleFunc("POST /api/addons/{name}/users/{user}/rotate", s.need(A, s.rotateDBUser))
	mux.HandleFunc("DELETE /api/addons/{name}/users/{user}", s.need(A, s.deleteDBUser))
	mux.HandleFunc("GET /api/addons/{name}/proxy", s.need(D, s.proxy))
	mux.HandleFunc("GET /api/apps/{name}/proxy", s.need(D, s.proxy))
	mux.HandleFunc("GET /api/addons/{name}/logs", s.need(V, s.logs))
	mux.HandleFunc("GET /api/addons/{name}/metrics", s.need(V, s.metrics))
	mux.HandleFunc("GET /api/addons/{name}/metrics/history", s.need(V, s.dbHistory))
	mux.HandleFunc("GET /api/addons/{name}/markers", s.need(V, s.dbMarkers)) // changes, updates, failovers in a chart's window
	mux.HandleFunc("GET /api/addons", s.need(V, s.listDBs))
	mux.HandleFunc("GET /api/addons/{name}", s.need(V, s.getDB))
	mux.HandleFunc("PUT /api/addons/{name}", s.need(D, s.gate("db.put", s.putDB)))
	mux.HandleFunc("DELETE /api/addons/{name}", s.need(A, s.deleteDB))
	mux.HandleFunc("GET /api/addons/{name}/status", s.need(V, s.status))
	mux.HandleFunc("GET /api/addons/{name}/deployment", s.need(V, s.deployment))
	mux.HandleFunc("GET /api/addons/{name}/credentials", s.need(D, s.dbCredentials))
	mux.HandleFunc("GET /api/addons/{name}/temp-credentials", s.need(D, s.listTempCredentials))
	mux.HandleFunc("POST /api/addons/{name}/temp-credentials", s.need(D, s.createTempCredential))
	mux.HandleFunc("DELETE /api/addons/{name}/temp-credentials/{user}", s.need(D, s.revokeTempCredential))
	mux.HandleFunc("GET /api/apps/{name}/backups", s.need(D, s.listAppBackups))
	mux.HandleFunc("POST /api/apps/{name}/backups", s.need(D, s.idempotent(s.backupApp)))
	mux.HandleFunc("GET /api/apps/{name}/backups/pins", s.need(D, s.getPins))
	mux.HandleFunc("GET /api/apps/{name}/backups/stats", s.need(V, s.getAppBackupStats)) // size, files and duration per run, anomalies (backupstats.go)
	mux.HandleFunc("POST /api/apps/{name}/backups/{snapshot}/pin", s.need(D, s.pinBackup))
	mux.HandleFunc("DELETE /api/apps/{name}/backups/{snapshot}/pin", s.need(A, s.unpinBackup))
	mux.HandleFunc("POST /api/apps/{name}/restore", s.need(A, s.idempotent(s.restoreApp)))
	mux.HandleFunc("GET /api/apps/{name}/restore", s.need(V, s.getRestore))
	mux.HandleFunc("GET /api/addons/{name}/backups", s.need(D, s.listBackups))
	mux.HandleFunc("POST /api/addons/{name}/restore", s.need(A, s.idempotent(s.restoreDB)))
	mux.HandleFunc("GET /api/addons/{name}/restore", s.need(V, s.getRestore))
	mux.HandleFunc("GET /api/addons/{name}/preview-data", s.need(V, s.getPreviewData))
	mux.HandleFunc("GET /api/apps/{name}/preview-data", s.need(V, s.getAppPreviewData))
	mux.HandleFunc("POST /api/addons/{name}/backups", s.need(D, s.idempotent(s.backupDB)))
	mux.HandleFunc("GET /api/addons/{name}/backups/pins", s.need(D, s.getPins))
	mux.HandleFunc("GET /api/addons/{name}/backups/status", s.need(V, s.getBackupStatus)) // last run and success, next run, retention, repository set (no restic)
	mux.HandleFunc("GET /api/addons/{name}/backups/stats", s.need(V, s.getDBBackupStats)) // size, files and duration per run, anomalies (backupstats.go)
	mux.HandleFunc("GET /api/addons/{name}/backups/{snapshot}/tables", s.need(A, s.getBackupTables))
	mux.HandleFunc("POST /api/addons/{name}/backups/{snapshot}/pin", s.need(D, s.pinBackup))
	mux.HandleFunc("DELETE /api/addons/{name}/backups/{snapshot}/pin", s.need(A, s.unpinBackup))
	mux.HandleFunc("POST /api/addons/{name}/query", s.need(D, s.queryDB))                      // SQL console; writes: admin
	mux.HandleFunc("GET /api/addons/{name}/queries", s.need(V, s.listSavedQueries))            // saved queries + the built-in library
	mux.HandleFunc("POST /api/addons/{name}/queries", s.need(D, s.saveSavedQuery))             // save (own or shared); one that writes: admin
	mux.HandleFunc("DELETE /api/addons/{name}/queries/{query}", s.need(D, s.deleteSavedQuery)) // delete a saved query
	mux.HandleFunc("POST /api/addons/{name}/masking/check", s.need(D, s.checkMasking))
	mux.HandleFunc("GET /api/addons/{name}/drills", s.need(V, s.getDrills))
	mux.HandleFunc("GET /api/apps/{name}/drills", s.need(V, s.getAppDrills)) // volume backups' restore drills
	mux.HandleFunc("POST /api/apps/{name}/drills", s.need(D, s.runAppDrill)) // start a volume restore drill now
	mux.HandleFunc("GET /api/addons/{name}/refresh", s.need(V, s.getRefresh))
	mux.HandleFunc("POST /api/addons/{name}/refresh", s.need(A, s.postRefresh))   // restore the refresh source's latest backup now
	mux.HandleFunc("GET /api/addons/{name}/import", s.need(V, s.getImport))       // the import in progress and the last ones
	mux.HandleFunc("POST /api/addons/{name}/import", s.need(A, s.postImport))     // fill the database from an external one by URL
	mux.HandleFunc("DELETE /api/addons/{name}/import", s.need(A, s.cancelImport)) // stop the running import
	mux.HandleFunc("GET /api/addons/{name}/update", s.need(V, s.getDBUpdate))
	mux.HandleFunc("POST /api/addons/{name}/update", s.need(D, s.postDBUpdate)) // minor version update now
	mux.HandleFunc("POST /api/addons/{name}/drills", s.need(D, s.runDrill))
	mux.HandleFunc("GET /api/addons/{name}/pitr", s.need(D, s.getPITR))
	mux.HandleFunc("POST /api/addons/{name}/pitr", s.need(A, s.createPITR))
	mux.HandleFunc("GET /api/addons/{name}/origin", s.need(V, s.getOrigin))
	mux.HandleFunc("POST /api/addons/{name}/switch", s.need(D, s.switchDB))
	mux.HandleFunc("POST /api/addons/{name}/upgrade", s.need(A, s.upgradeDB))
	mux.HandleFunc("GET /api/addons/{name}/upgrade", s.need(V, s.getDBUpgrade))
	mux.HandleFunc("GET /api/addons/{name}/members", s.need(V, s.getDBMembers))
	mux.HandleFunc("GET /api/addons/{name}/health", s.need(V, s.getDBHealth)) // connections, the longest transaction, replica lag; thresholds and alerts
	mux.HandleFunc("GET /api/addons/{name}/rotation", s.need(V, s.getRotation))
	mux.HandleFunc("POST /api/addons/{name}/rotate", s.need(D, s.rotateDBPassword))
	mux.HandleFunc("GET /api/addons/{name}/buckets", s.need(D, s.listBuckets))
	mux.HandleFunc("GET /api/addons/{name}/objects", s.need(D, s.listObjects))
	mux.HandleFunc("GET /api/addons/{name}/objects/usage", s.need(D, s.objectsUsage))
	mux.HandleFunc("GET /api/addons/{name}/object", s.need(D, s.getObject))
	mux.HandleFunc("PUT /api/addons/{name}/object", s.need(D, s.putObject))
	mux.HandleFunc("DELETE /api/addons/{name}/object", s.need(D, s.deleteObject))
	mux.HandleFunc("GET /api/addons/{name}/dumps", s.need(D, s.listDumps))
	mux.HandleFunc("POST /api/addons/{name}/dumps", s.need(D, s.idempotent(s.createDump)))
	mux.HandleFunc("POST /api/addons/{name}/dumps/{id}/link", s.need(D, s.dumpLink))
	mux.HandleFunc("DELETE /api/addons/{name}/dumps/{id}", s.need(D, s.deleteDump))
	mux.HandleFunc("GET /api/addons/{name}/insights", s.need(D, s.getInsights))
	mux.HandleFunc("GET /api/addons/{name}/schema", s.need(D, s.getDBSchema))
	mux.HandleFunc("GET /api/addons/{name}/schema/table", s.need(D, s.getDBSchemaTable))
	mux.HandleFunc("POST /api/addons/{name}/insights/reset", s.need(D, s.resetInsights))
	mux.HandleFunc("GET /api/addons/{name}/insights/indexes/advice", s.need(D, s.getIndexAdvice))             // postgres: missing indexes from the heaviest statements' plans
	mux.HandleFunc("POST /api/addons/{name}/insights/indexes/advice/create", s.need(A, s.createAdvisedIndex)) // CREATE INDEX CONCURRENTLY of a suggestion, built by the server
	mux.HandleFunc("GET /api/addons/{name}/insights/keys", s.need(D, s.redisBigKeys))
	mux.HandleFunc("GET /api/addons/{name}/insights/keys/browse", s.need(D, s.redisBrowseKeys))
	mux.HandleFunc("GET /api/addons/{name}/insights/key", s.need(D, s.redisGetKey))
	mux.HandleFunc("POST /api/addons/{name}/insights/key", s.need(A, s.redisWriteKey)) // TTL, persist, delete
	mux.HandleFunc("POST /api/addons/{name}/connections/{pid}/{action}", s.need(A, s.stopConnection))
	mux.HandleFunc("GET /api/addons/{name}/maintenance", s.need(D, s.getMaintenance))
	mux.HandleFunc("POST /api/addons/{name}/maintenance", s.need(A, s.postMaintenance)) // VACUUM, ANALYZE, REINDEX in the background
	mux.HandleFunc("GET /api/addons/{name}/params", s.need(D, s.getDBParams))
	mux.HandleFunc("GET /api/addon-params/{kind}", s.need(V, s.getParamDefs))
	mux.HandleFunc("GET /api/addons/{name}/extensions", s.need(D, s.getPGExtensions))
	mux.HandleFunc("DELETE /api/addons/{name}/extensions/{ext}", s.need(A, s.dropPGExtension))
	mux.HandleFunc("POST /api/addons/{name}/promote", s.need(A, s.promoteDB))
	mux.HandleFunc("POST /api/addons/{name}/move", s.need(A, s.postDBMove)) // to another node or pool (dbmove.go)
	mux.HandleFunc("POST /api/addons/{name}/resync", s.need(A, s.resyncDB))
	// Webhooks authenticate with the per-app secret (HMAC), not the API token.
	mux.HandleFunc("POST /hooks/{name}", s.open(answerSoon(hookAnswerWithin, s.webhook)))
	for _, m := range []string{"GET", "POST", "HEAD"} { // heartbeat checks, the token is the secret
		mux.HandleFunc(m+" /ping/{token}", s.open(s.ping))
		mux.HandleFunc(m+" /ping/{token}/{kind}", s.open(s.ping))
	}
	mux.HandleFunc("POST /hooks/github/{name}", s.open(answerSoon(hookAnswerWithin, s.githubWebhook))) // HMAC with the GitHub App's secret
	mux.HandleFunc("POST /hooks/git/{name}", s.open(answerSoon(hookAnswerWithin, s.gitWebhook)))       // GitLab token or Gitea HMAC
	// MCP for AI agents: authenticates itself, its tools go through need(...).
	mux.HandleFunc("POST /api/mcp", s.mcp)
	mux.HandleFunc("GET /api/mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", "POST")
		httpErr(w, http.StatusMethodNotAllowed, errors.New("POST JSON-RPC messages; no server-sent stream"))
	})
	s.mux = mux
	return securityHeaders(instrument(mux))
}

type appSummary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Project     string   `json:"project"`
	Environment string   `json:"environment"`
	Image       string   `json:"image"`
	Domains     []string `json:"domains"`
	Count       int      `json:"count"`
	Running     int      `json:"running"`
	Status      string   `json:"status"`
	// Updating: a deployment is starting instances and none of them failed
	// (updating), so fewer running than count is not a problem yet.
	Updating bool              `json:"updating,omitempty"`
	Services []svcSummary      `json:"services"`
	Labels   map[string]string `json:"labels,omitempty"`
	// VolumeBackups: backup kind volumes (copies can start from it).
	VolumeBackups bool `json:"volume_backups,omitempty"`
	// Paused: since when the app is paused (pause.go).
	Paused *time.Time `json:"paused,omitempty"`
	// Builds: a git app (builds its own image); FromApp: the app whose
	// builds it deploys (source.from_app).
	Builds  bool   `json:"builds,omitempty"`
	FromApp string `json:"from_app,omitempty"`
	// Databases: the app's links (database ID and env name).
	Databases []appLink `json:"addons,omitempty"`
	// DeployedAt: when the app's job was last submitted (its last deploy;
	// the lists' "Last deploy" column, #752).
	DeployedAt *time.Time `json:"deployed_at,omitempty"`
}

type svcSummary struct {
	Name     string `json:"name"`
	Port     int    `json:"port,omitempty"`
	Count    int    `json:"count"`
	Running  int    `json:"running"`
	Sleeping bool   `json:"sleeping,omitempty"`
	Volumes  int    `json:"volumes,omitempty"`
	// NodeVolumes: its own volumes on a node's disk; Moving: they are being
	// moved from or to shared storage.
	NodeVolumes int  `json:"node_volumes,omitempty"`
	Moving      bool `json:"moving,omitempty"`
	// Global: one instance per eligible node (Count: how many nodes).
	Global bool `json:"global,omitempty"`
	// Unhealthy: running instances whose health check has not passed (yet).
	Unhealthy int `json:"unhealthy,omitempty"`
}

// listApps answers in one pass: the app records read a few at a time
// (specs only: the list shows no env), one job list for the statuses and
// running counts, and a job read only for apps with autoscaled services
// (their live count). Before #550 it read each app's env and its job twice.
func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	names, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	id := who(r)
	jobs, deps := s.jobStubs(), s.deployments()
	updating, unhealthy := updatingJobs(deps), s.unhealthy(deps)
	out := []appSummary{}
	for _, a := range s.store.GetSpecs(names) {
		if a == nil || !id.sees(a.Project) {
			continue
		}
		sum := s.appSummaryOf(a, jobs)
		sum.Updating = updating[a.ID]
		for i := range sum.Services {
			sum.Services[i].Unhealthy = unhealthy[[2]string{a.ID, sum.Services[i].Name}]
		}
		out = append(out, sum)
	}
	writeJSON(w, out)
}

// jobStubs lists the jobs of the default namespace (apps and databases) by
// ID, with their summaries; nil when Nomad does not answer (the callers
// then read each job on its own, as before).
func (s *Server) jobStubs() map[string]*api.JobListStub {
	stubs, _, err := s.nomad.Jobs().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil
	}
	out := make(map[string]*api.JobListStub, len(stubs))
	for _, j := range stubs {
		out[j.ID] = j
	}
	return out
}

// updating names the jobs (apps and databases) whose deployment runs and has
// no failed instance: a scale-up or a new version on its way. Nil when Nomad
// does not answer.
func (s *Server) updating() map[string]bool { return updatingJobs(s.deployments()) }

// deployments of the default namespace; nil when Nomad does not answer.
func (s *Server) deployments() []*api.Deployment {
	deps, _, err := s.nomad.Deployments().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil
	}
	return deps
}

// unhealthy counts the running instances per job and task group whose health
// check has not passed: Nomad calls them running as soon as they start.
func (s *Server) unhealthy(deps []*api.Deployment) map[[2]string]int {
	allocs, _, err := s.nomad.Allocations().List(&api.QueryOptions{AllowStale: true, Params: map[string]string{"task_states": "false"}})
	if err != nil {
		return nil
	}
	return unhealthyAllocs(deps, allocs)
}

func unhealthyAllocs(deps []*api.Deployment, allocs []*api.AllocationListStub) map[[2]string]int {
	rolling := map[string]uint64{} // job -> the version being deployed
	for _, d := range deps {
		if !terminalDeployment(d.Status) {
			rolling[d.JobID] = d.JobVersion
		}
	}
	out := map[[2]string]int{}
	for _, al := range allocs {
		if al.ClientStatus != api.AllocClientStatusRunning || al.DesiredStatus != api.AllocDesiredStatusRun {
			continue
		}
		// Not judged: on its way while its version is being deployed.
		v, deploying := rolling[al.JobID]
		bad := deploying && v == al.JobVersion
		if al.DeploymentStatus != nil && al.DeploymentStatus.Healthy != nil {
			bad = !*al.DeploymentStatus.Healthy
		}
		if bad {
			out[[2]string{al.JobID, al.TaskGroup}]++
		}
	}
	return out
}

func updatingJobs(deps []*api.Deployment) map[string]bool {
	out := map[string]bool{}
	for _, d := range deps {
		switch d.Status {
		case "successful", "failed", "cancelled":
			continue
		}
		ok := true
		for _, g := range d.TaskGroups {
			ok = ok && (g == nil || g.UnhealthyAllocs == 0)
		}
		if ok {
			out[d.JobID] = true
		}
	}
	return out
}

// appLink: a database link in the app list (the environment page draws
// them without reading each app).
type appLink struct {
	DB  string `json:"addon"`
	Env string `json:"env,omitempty"`
}

// appSummaryOf is an app as the list shows it. jobs: from jobStubs (nil:
// read the app's job).
func (s *Server) appSummaryOf(a *app.App, jobs map[string]*api.JobListStub) appSummary {
	s.setGlobalNodes(a)
	sum := appSummary{ID: a.ID, Name: a.Name, Project: a.Project, Environment: a.Environment,
		Image: a.Image, Domains: a.AllDomains(), Status: "missing", Services: []svcSummary{}, Labels: a.Labels,
		VolumeBackups: a.Backup != nil && a.Backup.Kind == app.BackupVolumes, Builds: a.Builds(), FromApp: a.FollowsApp()}
	for _, l := range a.Databases {
		sum.Databases = append(sum.Databases, appLink{DB: l.DB, Env: l.Env})
	}
	if a.Paused != nil {
		sum.Paused = &a.Paused.At
	}
	if a.Image == "" && a.Source != nil {
		sum.Status = "awaiting build"
	}
	autoscaled := slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.Autoscale != nil })
	live := map[string]int{} // autoscaled services: the job's count
	var groups map[string]api.TaskGroupSummary
	readJob := func() {
		if job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale); err == nil && job.Status != nil {
			sum.Status = *job.Status
			if job.SubmitTime != nil && *job.SubmitTime > 0 {
				t := time.Unix(0, *job.SubmitTime).UTC()
				sum.DeployedAt = &t
			}
			for _, tg := range job.TaskGroups {
				if tg.Scaling != nil && tg.Name != nil && tg.Count != nil {
					live[*tg.Name] = *tg.Count
				}
			}
		}
	}
	if jobs == nil {
		readJob()
		if js, _, _ := s.nomad.Jobs().Summary(a.ID, store.Stale); js != nil {
			groups = js.Summary
		}
	} else if j := jobs[a.ID]; j != nil {
		sum.Status = j.Status
		if j.SubmitTime > 0 {
			t := time.Unix(0, j.SubmitTime).UTC()
			sum.DeployedAt = &t
		}
		if j.JobSummary != nil {
			groups = j.JobSummary.Summary
		}
		if autoscaled {
			readJob()
		}
	}
	for _, sv := range a.Services {
		ss := svcSummary{Name: sv.Name, Port: sv.Port, Count: desiredCount(a, &sv, live), Sleeping: a.Asleep(sv.Name), Volumes: len(sv.Volumes), Global: sv.Global(),
			Moving: a.VolumeMove.Active() && a.VolumeMove.Service == sv.Name}
		if !sv.SharedStorage() {
			ss.NodeVolumes = len(sv.OwnVolumes())
		}
		if groups != nil {
			ss.Running = groups[sv.Name].Running
		}
		sum.Count += ss.Count
		sum.Running += ss.Running
		sum.Services = append(sum.Services, ss)
	}
	sum.Status = liveStatus(sum.Status, groups)
	return sum
}

// liveStatus is a job's status for the lists. Nomad calls a job "pending"
// also when its instances failed or were lost and it waits to start new
// ones; nothing is being deployed then: "failed".
func liveStatus(status string, groups map[string]api.TaskGroupSummary) string {
	if status != "pending" {
		return status
	}
	ended := 0
	for _, g := range groups {
		if g.Running > 0 || g.Starting > 0 {
			return status
		}
		ended += g.Failed + g.Lost + g.Unknown
	}
	if ended > 0 {
		return "failed"
	}
	return status
}

// desiredCount is how many instances of service sv are expected now: its
// count, the schedule's entry in force, the autoscaler's count (live: the
// job's count per autoscaled group), none while it sleeps or the app is
// paused.
func desiredCount(a *app.App, sv *app.Service, live map[string]int) int {
	if a.Asleep(sv.Name) || a.IsPaused() {
		return 0
	}
	if sv.Global() { // one per eligible node (setGlobalNodes)
		if n, ok := a.GlobalNodes[sv.Name]; ok {
			return n
		}
		return 1
	}
	n := sv.Count
	if sc, ok := a.Scheduled[sv.Name]; ok && (sv.Autoscale == nil || sc.Off()) {
		n = sc.Count // the schedule's entry in force
	}
	if c, ok := live[sv.Name]; ok && sv.Autoscale != nil {
		n = c
	}
	return n
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	// Never echo secret values back; list env keys only.
	keys := make([]string, 0, len(a.Env))
	for k := range a.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	schemaProblems := s.envSchemaProblems(a) // env_schema (envschema.go): keys, never values
	a.Env = nil
	svcKeys := a.ServiceEnvKeys()
	a.HideServiceEnv()
	a.HideSecretFiles()
	if a.Backup != nil && a.Backup.Source != "" {
		a.Backup.Source = "(hidden)"
	}
	out := map[string]any{"app": a, "env_keys": keys, "service_env_keys": svcKeys}
	if et := s.setETag(w, "app", a.ID, store.Stale); et != "" {
		out["etag"] = et // for If-Match (etag.go)
	}
	if len(a.EnvSchema) > 0 {
		out["env_schema_problems"] = append([]app.EnvSchemaProblem{}, schemaProblems...)
	}
	if next := a.NextScheduled(time.Now().UTC()); next != nil {
		out["schedule_next"] = next
	}
	if cas := clientCAViews(a, time.Now()); len(cas) > 0 {
		out["client_cas"] = cas // facts of each service's client_auth CAs
	}
	if a.Builds() {
		out["webhook_url_path"] = "/hooks/" + a.ID
		if who(r).Role.Allows(auth.Deployer) { // a secret: not for viewers
			out["webhook_secret"], _ = s.store.WebhookSecret(a.ID)
		}
	}
	writeJSON(w, out)
}

func (s *Server) putApp(w http.ResponseWriter, r *http.Request) {
	expect, ok := s.ifMatch(w, r, "app", r.PathValue("name"))
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var a app.App
	var present map[string]json.RawMessage
	if err := json.Unmarshal(body, &a); err != nil {
		httpErr(w, 400, err)
		return
	}
	json.Unmarshal(body, &present)
	// A service without "count" gets the default (2, or 1 with volumes), not 0.
	var rawSvcs []map[string]json.RawMessage
	json.Unmarshal(present["services"], &rawSvcs)
	for i := range a.Services {
		if a.Services[i].Count < 0 {
			httpErr(w, 422, fmt.Errorf("service %s: count must be 0-100", a.Services[i].Name))
			return
		}
		if i < len(rawSvcs) && rawSvcs[i]["count"] == nil {
			a.Services[i].Count = -1 // default, see App.Defaults
		}
	}
	a.ID = r.PathValue("name")
	a.Normalize() // older clients send port/domains/count: one "web" service
	old, err := s.savedApp(a.ID)
	// Secret-bearing fields are never returned by GET, so a client editing an
	// app cannot echo them back. Omitted = keep; {} / null = clear.
	if err == nil {
		a.Name, a.Project, a.Environment = old.Name, old.Project, old.Environment // part of the ID
		if len(a.Services) == 0 {
			a.Services = old.Services
		}
		if _, ok := present["env"]; !ok {
			a.Env = old.Env
		}
		// A service's env, write-only too: a service sent without "env"
		// keeps what the service of that name has.
		for i := range a.Services {
			if i < len(rawSvcs) && rawSvcs[i]["env"] == nil && a.Services[i].Env == nil {
				if osv := old.Service(a.Services[i].Name); osv != nil {
					a.Services[i].Env = osv.Env
				}
			}
		}
		if _, ok := present["backup"]; !ok {
			a.Backup = old.Backup
		} else if a.Backup != nil && a.Backup.Source == "" && old.Backup != nil && old.Backup.Kind == a.Backup.Kind {
			a.Backup.Source = old.Backup.Source // unchanged: GET never shows it
		}
		_, links := present["addons"]
		if _, oldKey := present["databases"]; !links && !oldKey { // databases: the old name
			a.Databases = old.Databases
		}
		if _, ok := present["env_schema"]; !ok {
			a.EnvSchema = old.EnvSchema // omitted = kept (Terraform, older clients)
		}
	} else if errors.Is(err, store.ErrNotFound) {
		old = nil
		var p, e, n string
		if b, ok := present["project"]; ok {
			json.Unmarshal(b, &p)
		}
		if b, ok := present["environment"]; ok {
			json.Unmarshal(b, &e)
		}
		if b, ok := present["name"]; ok {
			json.Unmarshal(b, &n)
		}
		if a.Project, a.Environment, a.Name, err = s.newID(a.ID, p, e, n); err != nil {
			httpErr(w, 422, err)
			return
		}
		if _, err := s.store.GetDB(a.ID); err == nil {
			httpErr(w, 409, fmt.Errorf("a database named %q exists in this environment", a.Name))
			return
		}
		if err := s.trashConflict(a.ID); err != nil {
			httpErr(w, 409, err)
			return
		}
	} else {
		httpErr(w, 500, err)
		return
	}
	// A token with scopes changes env only with "env" (scopes.go).
	if id := who(r); id.note != nil || !id.can(scopeEnv) {
		var was, wasSvc map[string]string
		if old != nil {
			was, wasSvc = old.Env, app.FlatEnv(nil, old.ServiceEnv())
		}
		var wasSchema map[string]*app.EnvSchemaKey
		if old != nil {
			wasSchema = old.EnvSchema
		}
		// env_schema too: its checks say things about the values (envschema.go).
		// An empty schema ({}, Terraform) is no schema.
		changed := !maps.Equal(a.Env, was) || !maps.Equal(app.FlatEnv(nil, a.ServiceEnv()), wasSvc) || schemaChanged(a.EnvSchema, wasSchema)
		if changed && id.can(scopeEnv) {
			id.used(scopeEnv) // token usage (tokenusage.go)
		} else if changed {
			httpErr(w, 403, fmt.Errorf("the token's scopes (%s) do not include env: the request changes the app's env or env_schema", strings.Join(id.Scopes, ", ")))
			return
		}
	}
	if err := hostPathBackupAllowed(who(r), &a, old); err != nil {
		httpErr(w, 403, err)
		return
	}
	if err := s.hostPathBackupPlaceable(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkProject(r, a.Project); err != nil {
		httpErr(w, 422, err)
		return
	}
	a.Defaults()
	linkPw, err := s.resolveLinks(r, &a)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	follow, err := s.checkFromApp(&a, old)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkAppDepends(&a); err != nil {
		httpErr(w, 422, err)
		return
	}
	if a.Source != nil {
		if s.buildOpts().Registry == "" {
			httpErr(w, 422, errNoRegistry)
			return
		}
		if a.Source.GitHub != "" {
			if err := s.checkGitHubSource(r.Context(), a.Source); err != nil {
				httpErr(w, 422, err)
				return
			}
		}
		if a.Source.Git != "" {
			if err := s.checkGitSource(r.Context(), a.Source); err != nil {
				httpErr(w, 422, err)
				return
			}
		}
		// For git apps the image is owned by the platform: keep the last
		// build, unless a promotion brings another app's (promote.go). A
		// new follower starts from its source's image; the reconciler
		// brings newer builds (fromapp.go).
		switch {
		case old != nil && old.Source != nil && old.FollowsApp() == a.FollowsApp():
			promoted, err := s.promotedImage(r, &a, old)
			if err != nil {
				httpErr(w, 422, err)
				return
			}
			if !promoted {
				a.Image = old.Image
			}
			a.Build = old.Build
		case follow != nil:
			a.Image, a.Build = follow.Image, ""
		default:
			a.Image = ""
		}
	}
	if old == nil || a.Image != old.Image {
		if err := s.scanBlocked(a.Image); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if err := s.checkSignature(r.Context(), &a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	a.Released = "" // owned by the platform, like a git app's image
	if old != nil {
		a.Released = old.Released
	}
	a.RepoConfig = nil // what the last build's config file did
	if old != nil && a.Source != nil && a.Source.ConfigPath != "" {
		a.RepoConfig = old.RepoConfig
	}
	a.KeepSleep(old)  // the sleep state too
	a.KeepPause(old)  // and a pause
	a.Scheduled = nil // owned by the platform: the entries in force
	a.Restoring = nil // and a volume restore in progress
	a.Filling = nil   // and services waiting for their volumes' data
	a.VolumeMove = nil
	if old != nil {
		a.Scheduled = old.Scheduled
		a.VolumeMove = old.VolumeMove
		if old.Restoring != nil && a.Service(old.Restoring.Service) != nil {
			a.Restoring = old.Restoring
		}
		for _, sv := range old.Filling {
			if a.Service(sv) != nil {
				a.Filling = append(a.Filling, sv)
			}
		}
	} else {
		a.Filling = s.volumeDataHold(&a) // a copy whose volumes get data
	}
	if a.Restarted == "" && old != nil {
		a.Restarted = old.Restarted // set by a redeploy; a full PUT need not repeat it
	}
	a.ApplySchedule(time.Now().UTC()) // the schedule entry in force
	for i := range a.Services {
		var prev *app.Service
		if old != nil {
			prev = old.Service(a.Services[i].Name)
		}
		if err := a.Services[i].HashPasswords(prev); err != nil {
			httpErr(w, 422, err)
			return
		}
		if err := a.Services[i].KeepFiles(prev); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	// container.no_new_privileges: on for new services, kept when left out.
	a.DefaultNoNewPrivileges(old)
	// volumes' storage: kept, and shared storage for a new service's.
	onNode := false
	a.DefaultVolumeStorage(old, func() bool { return s.sharedNow(&onNode) })
	if code, err := s.checkVolumeStorage(&a, old); err != nil {
		httpErr(w, code, err)
		return
	}
	if err := s.resolveAutoDomains(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.resolveAutoPorts(&a, old); err != nil {
		code := 502
		if errors.Is(err, errNoTCPPort) {
			code = 409
		}
		httpErr(w, code, err)
		return
	}
	if err := a.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkDomains(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkRoutes(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := checkClientAuth(&a, old, time.Now()); err != nil {
		httpErr(w, 422, err)
		return
	}
	if clientAuthChanged(&a, old) {
		if err := s.edgeKnowsClientAuth(); err != nil {
			code := 502
			if err == errEdgeTooOld {
				code = 422
			}
			httpErr(w, code, err)
			return
		}
	}
	if cacheTurnedOn(&a, old) {
		if err := s.edgeKnowsCache(); err != nil {
			code := 502
			if err == errEdgeNoCache {
				code = 422
			}
			httpErr(w, code, err)
			return
		}
	}
	if geoChanged(&a, old) {
		if err := s.edgeKnowsGeo(); err != nil {
			code := 502
			if err == errNoGeoDB {
				code = 422
			}
			httpErr(w, code, err)
			return
		}
	}
	ps, err := s.policiesFor(a.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	viol := appViolations(ps, &a)
	if onNode {
		viol.Warn = append(viol.Warn, "volumes: shared storage is not ready yet, so the new volumes are on a node's disk; Move volumes on the app's page takes them there later")
	}
	lic, noSBOM, err := s.checkLicenses(ps, &a, old)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	viol.Deny, viol.Warn = append(viol.Deny, lic.Deny...), append(viol.Warn, lic.Warn...)
	nr := s.checkNonRoot(r.Context(), ps, &a)
	viol.Deny, viol.Warn = append(viol.Deny, nr.Deny...), append(viol.Warn, nr.Warn...)
	if a.Backup != nil && a.Backup.Schedule != "" {
		if m := s.backupRepoWarning(); m != "" {
			viol.Warn = append(viol.Warn, m)
		}
	}
	if m := s.appImageProjectWarning(&a); m != "" {
		viol.Warn = append(viol.Warn, m)
	}
	viol.Warn = append(viol.Warn, s.appCredentialWarnings(&a)...) // credentials in env values (credentials.go)
	schemaWarn, err := s.checkEnvSchema(&a, old)                  // env_schema (envschema.go)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	viol.Warn = append(viol.Warn, schemaWarn...)
	dryGate, dry := dryRunOf(r)
	if err := viol.Error(); err != nil {
		if noSBOM && len(lic.Deny) > 0 && !dry {
			s.queueLicenseScan(a.Image)
		}
		httpErr(w, 422, err)
		return
	}
	{
		var ps []*app.Placement
		for _, sv := range a.Services {
			ps = append(ps, sv.Placement)
		}
		if err := s.checkPools(ps...); err != nil {
			httpErr(w, 422, err)
			return
		}
		for _, sv := range a.Services {
			if hadVolumes := old != nil && old.Service(sv.Name) != nil && len(old.Service(sv.Name).Volumes) > 0; sv.NodeVolumes() && !hadVolumes {
				if err := s.checkVolumeHome(sv.Placement); err != nil {
					httpErr(w, 422, fmt.Errorf("service %s: %w", sv.Name, err))
					return
				}
			}
			if old == nil {
				continue
			}
			if prev := old.Service(sv.Name); prev != nil && prev.NodeVolumes() && poolOf(prev.Placement) != poolOf(sv.Placement) {
				httpErr(w, 422, fmt.Errorf("service %s: placement: its volumes live on a node of pool %s; the pool cannot change", sv.Name, poolOf(prev.Placement)))
				return
			}
		}
	}
	if err := s.checkMemoryMax(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkGPU(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	// Whether the instances fit the pools' free resources (capacity.go).
	if cv := s.appCapacity(r.Context(), ps, &a, old); len(cv.Deny) > 0 {
		httpErr(w, 422, cv.Error())
		return
	} else {
		viol.Warn = append(viol.Warn, cv.Warn...)
	}
	if err := s.checkPlatforms(&a); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.appQuota(&a, old); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.resolveEnv(&a); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := checkBuildSecrets(&a); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.resolveFiles(&a); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.checkTCPPorts(&a); err != nil {
		httpErr(w, 409, err)
		return
	}
	// A dry run (dryrun.go) answers here, before the first write.
	if dry {
		s.dryRunAnswer(w, dryGate, &a, old, follow, viol)
		return
	}
	// Who changes the env, for its history (store/envhistory.go).
	if id := who(r); id.Name != "" {
		a.EnvBy, a.DeployBy = id.Name, id.Name
		if by, _ := r.Context().Value(deployByKey{}).(string); by != "" {
			a.DeployBy = by // a build's deploy: who started the build
		}
		if id.Via != "" && id.Via != "session" && id.Via != id.Name {
			a.EnvBy += " (" + id.Via + ")"
		}
	}
	if n, ok := r.Context().Value(envRestoreKey{}).(int); ok {
		a.EnvRestored = n
	}
	if ks, ok := r.Context().Value(envRotateKey{}).([]string); ok {
		a.EnvRotated = ks
	}
	// The edge's client certificate CAs before the record and the job
	// that name them (clientauth.go).
	if err := s.syncClientCAs(&a); err != nil {
		code := 500
		if errors.Is(err, store.ErrClientCAsFull) {
			code = 422
		}
		httpErr(w, code, err)
		return
	}
	// Persist first: if registration fails, the desired state is still recorded
	// and a re-PUT (from any replica) converges.
	a.Expect = expect
	if err := s.store.Put(&a); err != nil {
		if !s.writeConflict(w, "app", a.ID, err) {
			httpErr(w, 500, err)
		}
		return
	}
	s.pruneClientCAs(&a, old)
	etag := s.setETag(w, "app", a.ID, nil) // also in the answer: what an undo of this change checks (undo.go)
	if len(a.Sleeping) > 0 || old != nil && len(old.Sleeping) > 0 || a.IsPaused() {
		// A sleeping service's domains may have changed, or it woke
		// (sleep_after removed), or a paused app's domains changed: the
		// edge's list follows.
		if err := s.syncSleepEdge(time.Now().UTC()); err != nil {
			slog.Warn("sleep: edge", "err", err)
		}
	}
	if id := who(r); id.Via != "rollout" && a.Project != "" {
		// Apps referencing this one may resolve to new values now.
		go func() {
			if _, err := s.refreshEnv(id, a.Project, "app "+a.Name+" changed", a.ID); err != nil {
				slog.Warn("env refresh", "app", a.ID, "err", err)
			}
		}()
	}
	// Users of links with a role (dbusers.go): before the apps get their
	// passwords.
	if err := s.syncLinkUsers(r.Context(), &a, old); err != nil {
		httpErr(w, 502, fmt.Errorf("database users: %w", err))
		return
	}
	// Linked database passwords, one copy per service: a task group can read
	// only nomad/jobs/<job>/<group>. Copies of removed services go.
	items := linkPw
	if a.Resolved != nil {
		items = maps.Clone(linkPw)
		if items == nil {
			items = map[string]string{}
		}
		maps.Copy(items, a.Resolved.Passwords)
	}
	for _, sv := range a.Services {
		if err := s.store.PutVar("default", render.LinkPath(a.ID, sv.Name), withFiles(&a, sv.Name, resolvedItems(&a, sv.Name, items))); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	if old != nil {
		for _, sv := range old.Services {
			if a.Service(sv.Name) == nil {
				s.store.PutVar("default", render.LinkPath(a.ID, sv.Name), nil)
			}
		}
	}
	if err := s.syncPullAuth(&a, old); err != nil {
		httpErr(w, 500, err)
		return
	}
	if a.Builds() {
		if err := s.store.PutGitToken(render.SystemNamespace, render.BuildJobID(a.ID), a.Source.Token); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	// Git over SSH (deploykeys.go): the deploy key made or kept; dropped
	// when the app no longer clones over SSH.
	if err := s.syncDeployKey(&a); err != nil {
		httpErr(w, 500, fmt.Errorf("deploy key: %w", err))
		return
	}
	if err := s.syncCron(&a, old, linkPw); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.ensureAppVolumes(&a); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.syncBackup(&a); err != nil { // after the volumes: kind volumes backs them up
		httpErr(w, 502, err)
		return
	}
	if a.Image == "" && follow != nil {
		// The source has no image yet: its first build deploys here too.
		writeJSON(w, withWarnings(map[string]any{"app": a.ID, "waiting": "build", "from_app": follow.ID, "etag": etag}, viol))
		return
	}
	if a.Image == "" && a.Source.Upload {
		// Built from uploads: nothing to build until the first one.
		writeJSON(w, map[string]string{"app": a.ID, "waiting": "upload", "etag": etag})
		return
	}
	if a.Image == "" && a.Source.SSH() && (old == nil || !old.Source.SSH()) {
		// An app newly cloned over SSH: its deploy key must be on the git
		// host before the first build (Deploy starts it).
		v, _ := s.deployKeyOf(&a)
		writeJSON(w, withWarnings(map[string]any{"app": a.ID, "waiting": "deploy_key", "public_key": v.PublicKey, "etag": etag}, viol))
		return
	}
	if a.Image == "" {
		// First deploy of a git app: build; the reconciler deploys on success.
		id, err := s.startBuildWith(&a, a.Source.Ref, false, starter(r))
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		writeJSON(w, withWarnings(map[string]any{"app": a.ID, "build_id": id, "etag": etag}, viol))
		return
	}
	resp, err := s.deployApp(&a)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if resp == nil {
		writeJSON(w, withWarnings(map[string]any{"app": a.ID, "release": "running", "etag": etag}, viol))
		return
	}
	slog.Info("deployed", "app", a.ID, "eval", resp.EvalID)
	writeJSON(w, withWarnings(map[string]any{"app": a.ID, "eval_id": resp.EvalID, "etag": etag}, viol))
}

func (s *Server) syncBackup(a *app.App) error {
	id := render.BackupJobID(a.ID)
	sys := &api.WriteOptions{Namespace: render.SystemNamespace}
	if err := s.syncVolumeDrill(a); err != nil { // voldrills.go
		return err
	}
	if a.Backup == nil {
		if err := s.purgeWithRuns(id, sys); err != nil {
			return err
		}
		return s.store.DeleteBackupSource(render.SystemNamespace, id)
	}
	if a.Backup.Kind == app.BackupVolumes {
		locs, err := s.volumeLocs(a)
		if err != nil {
			return err
		}
		if err := s.store.DeleteBackupSource(render.SystemNamespace, id); err != nil {
			return err
		}
		if _, _, err = s.nomad.Jobs().Register(render.Stamp(render.VolumeBackupJob(a, locs)), sys); err == nil {
			s.noteJob(render.SystemNamespace, id, "platform", a.ID)
		}
		return err
	}
	if err := s.store.PutBackupSource(render.SystemNamespace, id, a.Backup.Source); err != nil {
		return err
	}
	_, _, err := s.nomad.Jobs().Register(render.Stamp(render.BackupJob(a)), sys)
	if err == nil {
		s.noteJob(render.SystemNamespace, id, "platform", a.ID)
	}
	return err
}

// deleteApp: DELETE /api/apps/{name}. In a project that keeps a trash
// (trash_days), the app is stopped and moved to the trash (trash.go);
// ?purge=true (the project's admin) removes it at once, as a project
// without a trash does.
func (s *Server) deleteApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.ifMatch(w, r, "app", name); !ok {
		return
	}
	rec, err := s.store.Get(name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	purge := r.URL.Query().Get("purge") == "true"
	purgeData := r.URL.Query().Get("purge_data") == "true"
	if code, err := s.checkPurge(r, name, purge); err != nil {
		httpErr(w, code, err)
		return
	}
	if isDryRun(r) { // what the delete would do, nothing deleted (deleteimpact.go)
		s.appImpact(w, r, name, rec, purge, purgeData)
		return
	}
	if rec == nil {
		if e, err := s.store.GetTrash(name); err == nil {
			if !purge {
				httpErr(w, 409, fmt.Errorf("%s is in the trash: restore it, or purge it (?purge=true)", name))
				return
			}
			if err := s.purgeTrash(r, e, purgeData); err != nil {
				httpErr(w, 502, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if rec != nil && !purge {
		if days := s.trashDays(rec.Project); days > 0 && store.TrashPath(name) != "" {
			e, warn, code, err := s.trashApp(r, rec, days, purgeData)
			if err != nil {
				httpErr(w, code, err)
				return
			}
			w.Header().Set("X-Flotila-Trash", e.Expires.Format(time.RFC3339)) // in the trash until
			if len(warn) > 0 {
				writeJSON(w, map[string]any{"app": name, "warnings": warn, "trash": viewTrash(e)})
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	warn, code, err := s.removeApp(name, rec, purgeData)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	if len(warn) > 0 {
		writeJSON(w, map[string]any{"app": name, "warnings": warn})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// stopApp takes what runs of an app off the cluster: its job (with it
// its Consul services and edge routes), canary weights, backup, cron,
// release, run, restore and build jobs, scheduled deploys and the
// followers of its builds. What it is made of (record, env, files,
// volumes, backups, link variables) stays: both a delete and a move to
// the trash start here. rec may be nil (no record, a job left over).
func (s *Server) stopApp(name string, rec *app.App) ([]string, int, error) {
	if err := s.purgeJob(name, nil); err != nil {
		return nil, 502, err
	}
	if rec != nil {
		s.clearWeights(rec)
	}
	s.releaseClientCAs(name) // after the job: its sites are gone
	defer func() {
		if rec != nil && (len(rec.Sleeping) > 0 || len(rec.Woken) > 0 || rec.Paused != nil || rec.Resumed != nil) {
			s.syncSleepEdge(time.Now().UTC()) // its domains leave the edge's list
		}
	}()
	if err := s.syncBackup(&app.App{ID: name}); err != nil {
		return nil, 502, err
	}
	if err := s.removeAllCron(name); err != nil {
		return nil, 502, err
	}
	if rec != nil { // entries without a job yet (no build so far): their env
		for _, c := range rec.Cron {
			if err := s.removeCron(app.CronJobID(name, c.Name)); err != nil {
				return nil, 502, err
			}
		}
	}
	if err := s.removeRelease(name); err != nil {
		return nil, 502, err
	}
	if err := s.removeRuns(name); err != nil {
		return nil, 502, err
	}
	// A restore leaves its job and a copy of the backup source behind.
	s.purgeJob(render.RestoreJobID(name), sysW)
	s.purgeJob(render.SnapshotsJobID(name), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.RestoreJobID(name)), nil)
	s.store.DeleteQueuedBuild(name)
	if err := s.purgeJob(render.BuildJobID(name), sysW); err != nil { // its token stays (removeBuilds)
		return nil, 502, err
	}
	s.store.DeleteScheduledDeploys(name)
	var warn []string
	if rec.Builds() {
		warn = s.detachFollowers(name) // source.from_app (fromapp.go)
	}
	return warn, 0, nil
}

// removeApp deletes an app for good: stopApp, then everything it was
// made of. ?purge_data (purgeData) takes its volumes too.
func (s *Server) removeApp(name string, rec *app.App, purgeData bool) ([]string, int, error) {
	services := []string{"web"}
	if rec != nil {
		services = services[:0]
		for _, sv := range rec.Services {
			services = append(services, sv.Name)
		}
	}
	warn, code, err := s.stopApp(name, rec)
	if err != nil {
		return nil, code, err
	}
	if rec != nil {
		go func() { // its own database users go (best effort)
			logLinkUsers(s.syncLinkUsers(context.Background(), nil, rec), rec.ID)
		}()
	}
	s.removePins(name)                             // pinned backups' notes (backuppins.go)
	s.store.DeleteBackupStats(name)                // backup run statistics (backupstats.go)
	s.store.DeleteVolumeDrills(name)               // volume restore drill runs (voldrills.go)
	s.store.PutVar("default", doraPath(name), nil) // builds' commit times
	s.store.DeleteDeploys(name)                    // deploy history (deploys.go)
	s.store.DeleteErrorGroups(name)                // error groups (errors.go)
	s.store.DeleteDeployHooks(name)
	s.store.DeleteSecretLeaks(name)    // printed secrets' keys (masksecrets.go)
	s.store.DeleteAutoSize(name)       // its last self-adjusted sizes (autosize.go)
	s.store.DeleteTemplateOrigin(name) // the template it came from (templateupdates.go)
	s.store.PutMetricCharts(name, nil) // saved charts of its own metrics (appmetrics.go)
	if rec != nil {
		s.deleteBadgesOf(rec.Project, store.BadgeApp, name)
		s.store.DeleteSharesOf(rec.Project, name) // share links of the app (shares.go)
	}
	if err := s.removeBuilds(name); err != nil {
		return nil, 502, err
	}
	for _, sv := range services {
		if err := s.store.PutVar("default", render.LinkPath(name, sv), nil); err != nil {
			return nil, 500, err
		}
	}
	if rec != nil {
		if err := s.syncPullAuth(&app.App{ID: name}, rec); err != nil {
			return nil, 500, err
		}
	}
	// Volumes (data) are kept unless asked; re-creating the app finds them.
	if purgeData {
		if err := s.deleteAppVolumes(name); err != nil {
			return nil, 502, fmt.Errorf("app stopped, but its data is still there: %w", err)
		}
	}
	if err := s.store.Delete(name); err != nil {
		return nil, 500, err
	}
	return warn, 0, nil
}

type allocView struct {
	ID      string `json:"id"`
	Node    string `json:"node"`
	Status  string `json:"status"`
	Version uint64 `json:"version"`
	Healthy *bool  `json:"healthy,omitempty"`
	Service string `json:"service"` // task group
	// Tasks: the state of each sidecar, init and post_stop task
	// (pending, running, dead, failed; app/sidecars.go).
	Tasks map[string]string `json:"tasks,omitempty"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	allocs, _, err := s.nomad.Jobs().Allocations(r.PathValue("name"), false, store.Stale)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	// The running ones first, then the newest: what a crashed app wrote last.
	slices.SortStableFunc(allocs, func(a, b *api.AllocationListStub) int {
		ra, rb := a.ClientStatus == "running", b.ClientStatus == "running"
		switch {
		case ra && !rb:
			return -1
		case rb && !ra:
			return 1
		}
		return cmp.Compare(b.CreateIndex, a.CreateIndex)
	})
	out := []allocView{}
	isDB := strings.HasPrefix(r.URL.Path, "/api/addons/")
	for _, al := range allocs {
		v := allocView{ID: al.ID[:8], Node: al.NodeName, Status: al.ClientStatus, Version: al.JobVersion, Service: al.TaskGroup}
		if al.DeploymentStatus != nil {
			v.Healthy = al.DeploymentStatus.Healthy
		}
		for name, ts := range al.TaskStates {
			if isDB || name == app.MainTask || name == render.DependsTask || ts == nil {
				continue
			}
			if v.Tasks == nil {
				v.Tasks = map[string]string{}
			}
			v.Tasks[name] = ts.State
			if ts.Failed {
				v.Tasks[name] = "failed"
			}
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

// deployment: GET /api/{apps,dbs}/{name}/deployment: the job's version and
// its latest deployment, so a client can wait for the version it caused.
func (s *Server) deployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("name")
	job, _, err := s.nomad.Jobs().Info(id, nil)
	if isNotFound(err) {
		httpErr(w, 404, store.ErrNotFound)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	out := map[string]any{"version": job.Version, "status": job.Status}
	if deps, _, err := s.nomad.Jobs().Deployments(id, false, nil); err == nil {
		if dep := latestDeployment(deps); dep != nil {
			out["deployment"] = map[string]any{"version": dep.JobVersion, "status": dep.Status, "description": dep.StatusDescription}
		}
		// The version is Nomad's return to an older one: what failed.
		if d := revertedFrom(deps, *job.Version); d != nil {
			out["reverted"] = map[string]any{"version": d.JobVersion, "description": deployEnd(d.StatusDescription)}
		}
	}
	writeJSON(w, out)
}

func isNotFound(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "not found"))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, err error) {
	// Nomad without quorum: tell clients to retry rather than report a bug.
	// With ACLs on, a leaderless cluster fails token resolution instead.
	if msg := err.Error(); code >= 500 && (strings.Contains(msg, "No cluster leader") || strings.Contains(msg, "Server error authenticating request")) {
		code = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "10")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": readableError(err)})
}

// checkProject validates the project of a resource being written: a valid
// name, and one of the caller's projects when the caller is limited.
// newID splits the ID of a new app or database into project, environment
// and name, checks them against the body (if it names them) and that the
// environment exists.
func (s *Server) newID(id, project, env, name string) (string, string, string, error) {
	parts := strings.Split(id, app.Sep)
	if len(parts) != 3 {
		return "", "", "", fmt.Errorf("new apps and databases are addressed as <project>%s<environment>%s<name>, e.g. shop%sproduction%sweb", app.Sep, app.Sep, app.Sep, app.Sep)
	}
	for i, given := range []string{project, env, name} {
		if given != "" && given != parts[i] {
			return "", "", "", fmt.Errorf("%q does not match the address %s", given, id)
		}
	}
	p, err := s.store.GetProject(parts[0])
	if errors.Is(err, store.ErrNotFound) {
		return "", "", "", fmt.Errorf("project %q does not exist", parts[0])
	} else if err != nil {
		return "", "", "", err
	}
	if !slices.Contains(p.Environments, parts[1]) {
		return "", "", "", fmt.Errorf("project %s has no environment %q", parts[0], parts[1])
	}
	return parts[0], parts[1], parts[2], nil
}

func (s *Server) checkProject(r *http.Request, project string) error {
	if err := app.ValidProject(project); err != nil {
		return err
	}
	if id := who(r); !id.sees(project) {
		return fmt.Errorf("project: you can only use %s", strings.Join(id.Projects, ", "))
	}
	return nil
}
