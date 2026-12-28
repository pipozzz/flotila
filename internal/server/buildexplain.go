package server

// Build failure explanations: why a build failed, from the tail of its log
// and the build task's events, as a kind, a one-line summary, a hint with
// a docs link and the log lines that matched (masked like the build log).
// Nothing is stored; finished builds' explanations are cached per replica.

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/secretscan"
)

// buildExplanation of a failed build; Kind "" while it has not failed.
type buildExplanation struct {
	Build  string `json:"build"`
	Status string `json:"status"`
	// Kind: dockerfile_missing | stack_unknown | git | platform |
	// build_secret | disk_full | oom | push | base_image | dependencies |
	// compile | timeout | repo_config | start | lost | unknown.
	Kind    string   `json:"kind,omitempty"`
	Summary string   `json:"summary,omitempty"`
	Hint    string   `json:"hint,omitempty"`
	Docs    string   `json:"docs,omitempty"`  // the guide's section for the hint
	Lines   []string `json:"lines,omitempty"` // the matching log lines (logs scope)
	// last: the unknown kind's last error line, unmasked (the summary
	// is made from it after masking).
	last string
}

// buildLineMax: a returned log line is cut at this many bytes (a
// minified bundle's error line can be huge).
const buildLineMax = 1000

// buildExplainLines: at most this many matching log lines.
const buildExplainLines = 20

const buildDocs = "https://flotila.dev/guide/builds#"

// buildRule: a kind recognised by any of its patterns in a log line.
type buildRule struct {
	kind     string
	patterns []*regexp.Regexp
	summary  string
	hint     string
	docs     string
	// refine adjusts summary and hint from the lines that matched.
	refine func(e *buildExplanation, lines []string)
	// script: only lines of the build script itself (the clone, the
	// Dockerfile check), never output of a BuildKit step ("#<n> …": a
	// RUN step cloning a private Go module is a dependency problem).
	script bool
	// skip: lines that look like a match but are not (npm's trailer
	// after any failed script).
	skip *regexp.Regexp
}

// buildkitStep: a line of a BuildKit step's output.
var buildkitStep = regexp.MustCompile(`^#\d+ `)

// stepFailed: BuildKit's line naming the RUN command that failed.
var stepFailed = regexp.MustCompile(`process "(.*)" did not complete successfully: exit code: (\d+)`)

// Commands of a failed step that install dependencies or build the code:
// the step's command decides between the two kinds when it says.
var (
	installCmd = regexp.MustCompile(`(?i)(npm (ci|install|i)\b|yarn( install| --|$)|pnpm (i|install)\b|bun install|pip3? install|poetry install|uv (sync|pip)|pipenv install|bundle install|composer install|go mod download|cargo fetch|apt-get|apk add|mix deps\.get)`)
	buildCmd   = regexp.MustCompile(`(?i)(npm run build|yarn build|pnpm (run )?build|bun run build|go build|cargo build|mvn|gradle|make\b|tsc\b|next build|vite build|dotnet (build|publish)|mix compile)`)
)

func buildRes(ps ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(ps))
	for i, p := range ps {
		out[i] = regexp.MustCompile(p)
	}
	return out
}

// npmTrailer: what npm and pnpm print after any failed script.
var npmTrailer = regexp.MustCompile(`(?i)npm (err!|error) (code|path|command|lifecycle|a complete log|workspace|location|errno|syscall|signal)|ERR_PNPM_RECURSIVE_RUN|npm error$`)

// buildRules, most specific first: the first kind with a matching line
// wins (a push denied after a long compile is a push problem). Between
// compile and dependencies the failed step's command decides when it
// names one (classifyBuild).
var buildRules = []buildRule{
	{kind: "secrets", patterns: buildRes(`^` + regexp.QuoteMeta(secretscan.BlockedLine)),
		summary: "the secret scan found credentials in the repository and blocked the build",
		hint:    "remove the secrets from the repository and rotate them; list a false positive's hash or path in source.secret_scan.ignore (the Builds tab shows the findings)",
		docs:    buildDocs + "secret-scanning"},
	{kind: "platform", patterns: buildRes(`is not available on the build node`, `(?i)exec format error`, `(?i)no match for platform in manifest`),
		summary: "the build node cannot build for a requested platform",
		hint:    "install QEMU binfmt handlers on the build nodes (docker run --privileged --rm tonistiigi/binfmt --install all) or remove the platform from source.platforms",
		docs:    buildDocs + "multi-platform-builds"},
	{kind: "git", script: true, patterns: buildRes(`(?i)fatal: could not read (username|password)`, `(?i)authentication failed for`, `(?i)remote: (invalid username or password|repository not found|http basic: access denied)`,
		`(?i)fatal: repository '.*' not found`, `(?i)fatal: couldn't find remote ref`, `(?i)fatal: unable to access`, `(?i)fatal: invalid refspec`, `(?i)could not read from remote repository`,
		`(?i)fatal: unable to read tree`, `(?i)fatal: reference is not a tree`,
		`(?i)host key verification failed`, `(?i)remote host identification has changed`, `(?i)no .* host key is known for`, `(?i)permission denied \(publickey`,
		`flotila: the app's deploy key is missing`, `flotila: no pinned host key`),
		summary: "the repository could not be cloned",
		hint:    "check source.repo and that the repository connection (or git token) can still read it",
		docs:    buildDocs + "private-repositories",
		refine: func(e *buildExplanation, lines []string) {
			all := strings.ToLower(strings.Join(lines, "\n"))
			switch {
			case strings.Contains(all, "host key verification failed") || strings.Contains(all, "remote host identification has changed") || strings.Contains(all, "host key is known for") || strings.Contains(all, "no pinned host key"):
				e.Summary = "the git host's SSH key is not the pinned one: the build refused to connect"
				e.Hint = "if the host's key changed on purpose (check with its admin), pin it again on the app's Deploy key card (flotila apps deploy-key -pin) or set source.known_hosts; otherwise someone may be intercepting the connection"
				e.Docs = buildDocs + "git-over-ssh"
			case strings.Contains(all, "permission denied (publickey") || strings.Contains(all, "deploy key is missing"):
				e.Summary = "the git host refused the app's deploy key"
				e.Hint = "add the app's public deploy key (Deploy key card, flotila apps deploy-key) to the repository's deploy or access keys with read access, then build again"
				e.Docs = buildDocs + "git-over-ssh"
			case strings.Contains(all, "couldn't find remote ref") || strings.Contains(all, "invalid refspec") || strings.Contains(all, "not a tree") || strings.Contains(all, "unable to read tree"):
				e.Summary = "the branch, tag or commit to build does not exist in the repository"
				e.Hint = "check source.ref (or the ref you asked to build): it may have been renamed or deleted"
			case strings.Contains(all, "unable to access") && !strings.Contains(all, "403") && !strings.Contains(all, "401"):
				e.Summary = "the build node could not reach the git server"
				e.Hint = "check the repository URL and that the build nodes can reach the git host (DNS, firewall, proxy)"
			default:
				e.Summary = "the git server refused the clone: the repository is private or gone"
				e.Hint = "connect the repository through a GitHub/GitLab/Gitea connection or set a git token with read access, and check source.repo"
			}
		}},
	{kind: "dockerfile_missing", patterns: buildRes(`(?i)failed to read dockerfile`, `(?i)open .*dockerfile.*: no such file or directory`, `(?i)sha256sum: (can't open|.*no such file).*dockerfile`),
		summary: "the Dockerfile the build uses is not in the repository",
		hint:    "check source.dockerfile (relative to source.context) at that ref, or set the builder to auto so Railpack builds without one",
		docs:    buildDocs + "builders"},
	{kind: "stack_unknown", patterns: buildRes(`(?i)no provider (found|matched|detected)`, `(?i)(could not|unable to|failed to) (determine|detect) (how to build|the (language|provider|stack)|a provider)`,
		`(?i)railpack.*(no start command|could not detect)`, `(?i)no start command (was )?(found|detected)`),
		summary: "Railpack could not tell how to build the app (no Dockerfile and no known stack)",
		hint:    "add a Dockerfile, point source.context at the app's folder (monorepos), or check that the project's manifest (package.json, go.mod, requirements.txt…) is committed",
		docs:    buildDocs + "without-a-dockerfile-railpack"},
	{kind: "build_secret", patterns: buildRes(`(?i)secret [^ ]+: not found`, `(?i)secret .* is required`, `(?i)/secrets/build/[^ :]+: no such file`, `(?i)failed to (find|read) secret`,
		`(?i)(build[- ]arg|argument) .* (is required|is not set|is missing)`),
		summary: "a build secret or argument the build needs is missing",
		hint:    "add the name to source.build_secrets (its value from the app's env) or source.build_args, and match the id in RUN --mount=type=secret",
		docs:    buildDocs + "build-arguments-and-secrets"},
	{kind: "disk_full", patterns: buildRes(`(?i)no space left on device`, `(?i)disk quota exceeded`),
		summary: "the build node ran out of disk space",
		hint:    "free disk on the build node (old images and BuildKit cache), or make the build write less (a .dockerignore, multi-stage builds)",
		docs:    buildDocs + "build-cache"},
	{kind: "oom", patterns: buildRes(`(?i)javascript heap out of memory`, `(?i)fatal error: runtime: out of memory`, `(?i)cannot allocate memory`, `(?i)out of memory`, `(?i)exit code: 137`,
		`(?i)signal: killed`, `(?i)java\.lang\.OutOfMemoryError`, `(?i)killed signal terminated program`),
		summary: "the build ran out of memory (2 GiB) and was killed",
		hint:    "make the build use less memory (fewer parallel jobs, NODE_OPTIONS=--max-old-space-size=1536 as a build argument) or build in CI and deploy the image",
		docs:    buildDocs + "when-a-build-fails"},
	{kind: "push", patterns: buildRes(`(?i)failed to push`, `(?i)push access denied`, `(?i)exporting to image.*(denied|unauthorized|forbidden)`, `(?i)server gave http response to https client`,
		`(?i)error: failed to solve: .*(unauthorized|denied).*(push|blobs/uploads)`),
		summary: "the image could not be pushed to the build registry",
		hint:    "check the build registry's address and push login on the Components page (an expired or rotated login, or a registry that is down)",
		docs:    buildDocs + "the-build-registry"},
	{kind: "base_image", patterns: buildRes(`(?i)failed to resolve source metadata`, `(?i)pull access denied`, `(?i)toomanyrequests`, `(?i)pull rate limit`, `(?i)manifest unknown`,
		`(?i)failed to (do request|fetch|authorize).*(registry|docker\.io|ghcr\.io|/v2/)`, `(?i)(not found|unexpected status).*: (docker\.io|ghcr\.io|quay\.io)`),
		summary: "a base image (FROM) could not be pulled",
		hint:    "check the image name and tag in the Dockerfile's FROM lines; a private base image needs credentials for its host under Registries",
		docs:    "https://flotila.dev/guide/registries",
		refine: func(e *buildExplanation, lines []string) {
			all := strings.ToLower(strings.Join(lines, "\n"))
			switch {
			case strings.Contains(all, "toomanyrequests") || strings.Contains(all, "rate limit"):
				e.Summary = "the registry rate-limited pulls of a base image"
				e.Hint = "Docker Hub limits anonymous pulls per address: add Docker Hub credentials (docker.io) under Registries, or wait and build again"
			case strings.Contains(all, "not found") || strings.Contains(all, "manifest unknown") || strings.Contains(all, "does not exist"):
				e.Summary = "a base image (FROM) does not exist"
				e.Hint = "check the image name and tag in the Dockerfile's FROM lines (a tag may have been removed)"
			case strings.Contains(all, "denied") || strings.Contains(all, "unauthorized") || strings.Contains(all, "authorization"):
				e.Summary = "the registry refused to give a base image"
				e.Hint = "a private base image needs credentials for its host under Registries; a public one may have been made private or renamed"
			}
		}},
	{kind: "compile", patterns: buildRes(`error TS\d+:`, `(?i)syntaxerror`, `\.go:\d+:\d+: `, `error\[E\d+\]`, `(?i)error: cannot find symbol`, `(?i)compilation (error|failed)`,
		`(?i)module not found: (error|can't resolve)`, `(?i)failed to compile`, `(?i)build failed with \d+ error`, `(?i)error: could not compile`, `(?i)\[error\] .*(compil|cannot find)`,
		stepFailed.String()),
		summary: "the app's code did not compile",
		hint:    "fix the error in the lines below (the same build fails locally: try it from a clean checkout of that commit)",
		docs:    buildDocs + "when-a-build-fails"},
	{kind: "dependencies", skip: npmTrailer, patterns: buildRes(`(?i)^.*npm (err!|error)`, `ERR_PNPM_`, `(?i)error an unexpected error occurred`, `(?i)yarn.*(couldn't find package|error.*404)`,
		`(?i)could not find a version that satisfies the requirement`, `(?i)no matching distribution found`, `(?i)error: (failed building wheel|subprocess-exited-with-error)`,
		`(?i)poetry.*(solverproblemerror|because .* depends on)`, `(?i)bundler::gemnotfound`, `(?i)could not find gem`, `(?i)an error occurred while installing`,
		`(?i)your requirements could not be resolved`, `(?i)go: .*: (reading|verifying) .*(404|410|not found|checksum mismatch|unknown revision)`, `(?i)go: (module|downloading) .* (not found|unknown revision)`,
		`(?i)failed to (select|download) (a version|.* crate)`, `(?i)could not resolve dependencies`, `(?i)e: unable to locate package`,
		stepFailed.String()),
		summary: "installing the app's dependencies failed",
		hint:    "run the same install locally from a clean checkout: a lock file out of date, a package or version that does not exist, or a private package without its token (a build secret)",
		docs:    buildDocs + "when-a-build-fails"},
	{kind: "timeout", patterns: buildRes(`(?i)context deadline exceeded`, `(?i)i/o timeout`, `(?i)tls handshake timeout`, `(?i)timed out`, `(?i)timeout exceeded`),
		summary: "the build timed out waiting on the network",
		hint:    "a download (packages, base images, the Railpack frontend) was too slow: check the build nodes' network and DNS, then build again",
		docs:    buildDocs + "when-a-build-fails"},
}

// errorLine: a fallback's summary, the last line that names an error.
var errorLine = regexp.MustCompile(`(?i)(error|failed|fatal)`)

// classifyBuild explains a failed build from its log lines (stdout and
// stderr) and the build task's state (nil: unknown) and the allocation's
// client status.
func classifyBuild(lines []string, ts *api.TaskState, clientStatus string) buildExplanation {
	var e buildExplanation
	// The build's own marker lines carry base64 (a Dockerfile, the config
	// file): never classified.
	lines = slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		for _, m := range []string{render.DockerfileMark, render.BaseImageMark, render.BuildInputMark, render.RepoConfigMark, render.CommitTimeMark, secretscan.FindingMark, secretscan.SummaryMark} {
			if strings.HasPrefix(l, m) {
				return true
			}
		}
		return false
	})
	set := func(r buildRule) {
		e.Kind, e.Summary, e.Hint, e.Docs = r.kind, r.summary, r.hint, r.docs
	}
	// An OOM kill of the build task is certain: before any log line.
	if ts != nil {
		for _, ev := range ts.Events {
			if ev.Type == api.TaskTerminated && (ev.Details["oom_killed"] == "true" || strings.Contains(ev.DisplayMessage, "OOM") || ev.Details["exit_code"] == "137") {
				set(ruleOf("oom"))
				e.Lines = lastN(lines, 5)
				return e
			}
		}
	}
	// The failed step's command, when it names an install or a build.
	step := ""
	for _, l := range lines {
		if m := stepFailed.FindStringSubmatch(l); m != nil {
			switch {
			case m[2] == "137":
				step = "oom"
			case buildCmd.MatchString(m[1]):
				step = "compile"
			case installCmd.MatchString(m[1]):
				step = "dependencies"
			default:
				step = ""
			}
		}
	}
	for _, r := range buildRules {
		if (r.kind == "compile" || r.kind == "dependencies") && step != "" && step != "oom" && step != r.kind {
			continue
		}
		var hit []string
		for _, l := range lines {
			if (r.script && buildkitStep.MatchString(l)) || (r.skip != nil && r.skip.MatchString(l)) {
				continue
			}
			if stepFailed.MatchString(l) && (r.kind == "compile" || r.kind == "dependencies") {
				if step == r.kind {
					hit = append(hit, l)
				}
				continue
			}
			for _, p := range r.patterns {
				if p.MatchString(l) {
					hit = append(hit, l)
					break
				}
			}
		}
		if len(hit) == 0 {
			continue
		}
		set(r)
		if r.refine != nil {
			r.refine(&e, hit)
		}
		e.Lines = lastN(hit, buildExplainLines)
		return e
	}
	// Nothing in the log: the task's events (could not start) or the
	// allocation (lost with its node).
	if ts != nil {
		for i := len(ts.Events) - 1; i >= 0; i-- {
			ev := ts.Events[i]
			if ev.Type == api.TaskDriverFailure || ev.Type == api.TaskSetupFailure || ev.Type == "Failed Validation" {
				e.Kind = "start"
				e.Summary = "the build could not start on its node: " + truncate(errorText(orDefault(ev.DriverError, orDefault(ev.SetupError, ev.DisplayMessage))), 300)
				e.Hint = "the build runs the moby/buildkit image on a node of the cluster: check that the node can pull it and runs Docker, then build again"
				e.Docs = buildDocs + "when-a-build-fails"
				return e
			}
		}
	}
	if clientStatus == "lost" {
		e.Kind = "lost"
		e.Summary = "the build's node went away while it ran"
		e.Hint = "build again: another node takes it"
		e.Docs = buildDocs + "when-a-build-fails"
		return e
	}
	e.Kind = "unknown"
	e.Summary = "the build failed"
	e.Hint = "read the build log: the last lines above the failure say why"
	e.Docs = buildDocs + "when-a-build-fails"
	var hit []string
	for _, l := range lines {
		if errorLine.MatchString(l) {
			hit = append(hit, l)
		}
	}
	if len(hit) > 0 {
		// The summary names it once masked (explainBuildView), and only
		// with the logs scope (getBuildExplain): it is a log line.
		e.last = hit[len(hit)-1]
		e.Lines = lastN(hit, buildExplainLines)
	} else {
		e.Lines = lastN(lines, 10)
	}
	return e
}

func ruleOf(kind string) buildRule {
	for _, r := range buildRules {
		if r.kind == kind {
			return r
		}
	}
	return buildRule{kind: kind}
}

func lastN(l []string, n int) []string {
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return append([]string(nil), l...)
}

// buildExplainCache keeps finished builds' explanations (unmasked lines:
// masked again on each read) per replica: build ID -> buildExplanation.
var buildExplainCache sync.Map

// buildExplainCached counts the cache's entries: past buildExplainMax it
// starts over (failed builds pile up over a replica's life).
var buildExplainCached atomic.Int64

const buildExplainMax = 500

// explainBuild explains build id of app name (a follower's are its
// source's builds).
func (s *Server) explainBuild(name, id string) (*buildExplanation, error) {
	bs, err := s.builds(name)
	if err != nil {
		return nil, err
	}
	var b *buildView
	for i := range bs {
		if bs[i].ID == id {
			b = &bs[i]
		}
	}
	if b == nil {
		return nil, errNotFoundBuild
	}
	return s.explainBuildView(name, b), nil
}

// explainBuildView explains a build listed by s.builds(name).
func (s *Server) explainBuildView(name string, b *buildView) *buildExplanation {
	id := b.ID
	e := buildExplanation{Build: id, Status: b.Status}
	if b.Status != "failed" {
		e.Summary = b.Reason // a queued one: what it waits for
		return &e
	}
	if b.Error != "" { // built, but its repository config file was refused
		e.Kind, e.Summary = "repo_config", "built, but not deployed: "+b.Error
		e.Hint = "fix the repository's config file (source.config_path) and push again"
		e.Docs = buildDocs + "config-in-the-repository"
		return &e
	}
	// The build's output holds the build owner's secrets (a follower's
	// builds are its source's).
	owner := name
	if a, err := s.store.Get(name); err == nil && a.FollowsApp() != "" {
		owner = a.FollowsApp()
	}
	key := owner + "/" + id
	if v, ok := buildExplainCache.Load(key); ok {
		c := v.(buildExplanation)
		return s.maskExplanation(owner, c)
	}
	var lines []string
	var ts *api.TaskState
	status := ""
	if b.allocID != "" {
		if al, _, err := s.nomad.Allocations().Info(b.allocID, sysQ); err == nil {
			status = al.ClientStatus
			ts = al.TaskStates["build"]
			if t := s.runLogTail(al, "build", 400, 256<<10); t != "" {
				lines = strings.Split(t, "\n")
			}
		}
	}
	c := classifyBuild(lines, ts, status)
	if len(lines) == 0 && c.Kind == "unknown" {
		c.Summary = "the build failed, and its log cannot be read from its node"
		c.Hint = "a node whose disk is nearly full removes finished builds at once: check the node's disk (Cluster page), then build again"
	}
	c.Build, c.Status = id, b.Status
	// Kept only when the log was read (it may lag the build's end by a
	// moment, or the node be out of reach) or the node is gone.
	if len(lines) > 0 || status == "lost" {
		if buildExplainCached.Add(1) > buildExplainMax {
			buildExplainCache.Clear()
			buildExplainCached.Store(1)
		}
		buildExplainCache.Store(key, c)
	}
	return s.maskExplanation(owner, c)
}

// maskExplanation masks the lines (then cuts long ones) and makes the
// unknown kind's summary from its masked last error line.
func (s *Server) maskExplanation(owner string, c buildExplanation) *buildExplanation {
	lines := append([]string(nil), c.Lines...)
	if c.last != "" {
		lines = append(lines, c.last)
	}
	lines = s.maskLines(owner, "build output", lines)
	if c.last != "" {
		c.Summary = "the build failed: " + strings.TrimSpace(truncate(lines[len(lines)-1], 200))
		lines = lines[:len(lines)-1]
	}
	for i, l := range lines {
		lines[i] = truncate(l, buildLineMax)
	}
	c.Lines = lines
	return &c
}

var errNotFoundBuild = errors.New("build not found")

// getBuildExplain: GET /api/apps/{name}/builds/{id}/explain.
func (s *Server) getBuildExplain(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.loadApp(w, r.PathValue("name")); !ok {
		return
	}
	e, err := s.explainBuild(r.PathValue("name"), r.PathValue("id"))
	if errors.Is(err, errNotFoundBuild) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	if !who(r).can(scopeLogs) {
		// Log lines need the logs scope (scopes.go), the unknown kind's
		// summary is one.
		e.Lines = nil
		if e.last != "" {
			e.Summary = "the build failed"
		}
	}
	writeJSON(w, e)
}

// buildFailedLine: " — <summary>" for a build_failed notification ("" when
// nothing more specific is known: the unknown kind's summary is a log
// line, kept out of messages).
func (s *Server) buildFailedLine(name string, b *buildView) string {
	e := s.explainBuildView(name, b)
	if e.Kind == "" || e.Kind == "unknown" || e.Kind == "repo_config" {
		return ""
	}
	return " — " + e.Summary
}
