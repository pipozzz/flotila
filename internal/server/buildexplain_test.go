package server

import (
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
)

func TestClassifyBuild(t *testing.T) {
	head := []string{
		"flotila: building registry.internal:5000/shop--prod--web:20261225-101500-ab12",
		"flotila: commit 3f2a9c1d0e",
		render.CommitTimeMark + "1798000000",
		"flotila: builder dockerfile",
		"flotila: build cache registry",
		render.DockerfileMark + "RlJPTSBub2RlOjIyCkVSUk9SIHRvb21hbnlyZXF1ZXN0cyBTeW50YXhFcnJvcgo=",
	}
	cases := []struct {
		name, kind, summary string
		log                 []string
		matched             string // a line the explanation must carry
	}{
		{name: "git auth", kind: "git", summary: "refused the clone", log: []string{
			"Cloning into '/tmp/x/src'...",
			"fatal: could not read Username for 'https://github.com': No such device or address",
		}, matched: "could not read Username"},
		{name: "git ref", kind: "git", summary: "does not exist", log: []string{
			"fatal: couldn't find remote ref refs/heads/relase",
		}, matched: "couldn't find remote ref"},
		{name: "git unreachable", kind: "git", summary: "could not reach", log: []string{
			"fatal: unable to access 'https://git.example.com/a/b.git/': Could not resolve host: git.example.com",
		}},
		{name: "ssh host key changed", kind: "git", summary: "not the pinned one", log: []string{
			"flotila: git over SSH with the app's deploy key",
			"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@",
			"@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @",
			"Host key verification failed.",
			"fatal: Could not read from remote repository.",
		}, matched: "Host key verification failed"},
		{name: "ssh key refused", kind: "git", summary: "refused the app's deploy key", log: []string{
			"git@bitbucket.org: Permission denied (publickey).",
			"fatal: Could not read from remote repository.",
		}, matched: "Permission denied (publickey)"},
		{name: "dockerfile missing", kind: "dockerfile_missing", log: []string{
			"sha256sum: can't open '/tmp/x/src/docker/Dockerfile': No such file or directory",
			"#1 [internal] load build definition from Dockerfile",
			"#1 ERROR: failed to read dockerfile: open Dockerfile: no such file or directory",
			"error: failed to solve: failed to read dockerfile: open Dockerfile: no such file or directory",
		}, matched: "failed to read dockerfile"},
		{name: "railpack no stack", kind: "stack_unknown", log: []string{
			"flotila: builder railpack",
			"↳ Detected nothing",
			"Error: failed to detect a provider: no provider matched the app",
		}},
		{name: "secret scan blocked", kind: "secrets", log: []string{
			"flotila-secret: aws_access_key 0123456789abcdef 3 QUtJQQ== Y29uZmlnL3Byb2QuZW52",
			"flotila-secret-scan: block all - 10 0 0 1 0 0 0",
			"flotila: secret scan: the build is blocked: remove the secrets (and rotate them), or add their hashes or paths to source.secret_scan.ignore",
		}, matched: "secret scan: the build is blocked"},
		{name: "build secret", kind: "build_secret", log: []string{
			"#9 [build 4/6] RUN --mount=type=secret,id=NPM_TOKEN npm ci",
			"#9 ERROR: secret NPM_TOKEN: not found",
		}, matched: "secret NPM_TOKEN: not found"},
		{name: "disk", kind: "disk_full", log: []string{
			"#12 41.20 npm WARN deprecated inflight@1.0.6",
			"#12 ERROR: failed to copy files: copy file range failed: no space left on device",
		}, matched: "no space left"},
		{name: "node heap", kind: "oom", log: []string{
			"#14 [build 6/7] RUN npm run build",
			"#14 88.1 FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory",
			`#14 ERROR: process "/bin/sh -c npm run build" did not complete successfully: exit code: 134`,
		}, matched: "heap out of memory"},
		{name: "exit 137", kind: "oom", log: []string{
			`ERROR: process "/bin/sh -c go build -o /app ./cmd/app" did not complete successfully: exit code: 137`,
		}},
		{name: "push denied", kind: "push", log: []string{
			"#16 exporting to image",
			"#16 pushing layers 1.2s done",
			"#16 ERROR: failed to push registry.internal:5000/shop--prod--web:20261225: unexpected status from POST request to https://registry.internal:5000/v2/shop--prod--web/blobs/uploads/: 401 Unauthorized",
		}, matched: "failed to push"},
		{name: "base image missing", kind: "base_image", summary: "does not exist", log: []string{
			"#2 [internal] load metadata for docker.io/library/node:23-bookwormm",
			"#2 ERROR: docker.io/library/node:23-bookwormm: not found",
			"error: failed to solve: node:23-bookwormm: failed to resolve source metadata for docker.io/library/node:23-bookwormm: docker.io/library/node:23-bookwormm: not found",
		}, matched: "failed to resolve source metadata"},
		{name: "rate limited", kind: "base_image", summary: "rate-limited", log: []string{
			"error: failed to solve: python:3.13-slim: failed to resolve source metadata for docker.io/library/python:3.13-slim: failed to copy: httpReadSeeker: failed open: unexpected status code https://registry-1.docker.io/v2/library/python/manifests/sha256:abc: 429 Too Many Requests - Server message: toomanyrequests: You have reached your pull rate limit.",
		}},
		{name: "npm", kind: "dependencies", log: []string{
			"#10 [build 3/6] RUN npm ci",
			"#10 3.112 npm error code ETARGET",
			"#10 3.113 npm error notarget No matching version found for left-pad@9.9.9.",
			`#10 ERROR: process "/bin/sh -c npm ci" did not complete successfully: exit code: 1`,
		}, matched: "notarget"},
		{name: "pip", kind: "dependencies", log: []string{
			"#8 4.2 ERROR: Could not find a version that satisfies the requirement django==9.0 (from versions: 1.1.3)",
			"#8 4.2 ERROR: No matching distribution found for django==9.0",
		}},
		{name: "go modules", kind: "dependencies", log: []string{
			"#7 2.3 go: github.com/acme/missing@v1.2.3: reading github.com/acme/missing/go.mod at revision v1.2.3: unknown revision v1.2.3",
			`#7 ERROR: process "/bin/sh -c go mod download" did not complete successfully: exit code: 1`,
		}},
		{name: "bundler", kind: "dependencies", log: []string{
			"#11 12.0 An error occurred while installing pg (1.5.4), and Bundler cannot continue.",
		}},
		{name: "composer", kind: "dependencies", log: []string{
			"#9 1.1 Your requirements could not be resolved to an installable set of packages.",
		}},
		{name: "typescript", kind: "compile", log: []string{
			"#14 12.3 src/routes/index.ts(12,7): error TS2322: Type 'string' is not assignable to type 'number'.",
			`#14 ERROR: process "/bin/sh -c npm run build" did not complete successfully: exit code: 2`,
		}, matched: "TS2322"},
		{name: "go compile", kind: "compile", log: []string{
			"#13 5.1 # example.com/app/internal/web",
			"#13 5.1 internal/web/server.go:42:9: undefined: handler",
			`#13 ERROR: process "/bin/sh -c go build -o /out/app ./cmd/app" did not complete successfully: exit code: 1`,
		}, matched: "server.go:42:9"},
		{name: "rust", kind: "compile", log: []string{
			"#13 20.1 error[E0425]: cannot find value `x` in this scope",
			"#13 20.2 error: could not compile `app` (bin \"app\") due to 1 previous error",
		}},
		{name: "platform", kind: "platform", log: []string{
			"flotila: platforms linux/amd64,linux/arm64",
			"flotila: platform linux/arm64 is not available on the build node n1 (BuildKit offers: linux/amd64). Install QEMU binfmt handlers on the build nodes: docker run --privileged --rm tonistiigi/binfmt --install all",
		}},
		{name: "timeout", kind: "timeout", log: []string{
			"wget: download timed out",
		}},
		{name: "unknown", kind: "unknown", log: []string{
			"step 3",
			"Error: something odd broke",
		}, matched: "something odd broke"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := classifyBuild(append(append([]string{}, head...), c.log...), nil, "failed")
			if e.Kind != c.kind {
				t.Fatalf("kind %q, want %q (%s)", e.Kind, c.kind, e.Summary)
			}
			if e.Summary == "" || e.Hint == "" || !strings.HasPrefix(e.Docs, "https://flotila.dev/guide/") {
				t.Fatalf("incomplete: %+v", e)
			}
			if c.summary != "" && !strings.Contains(e.Summary, c.summary) {
				t.Fatalf("summary %q, want %q in it", e.Summary, c.summary)
			}
			if len(e.Lines) == 0 || len(e.Lines) > buildExplainLines {
				t.Fatalf("lines %d", len(e.Lines))
			}
			if c.matched != "" && !strings.Contains(strings.Join(e.Lines, "\n"), c.matched) {
				t.Fatalf("lines %q lack %q", e.Lines, c.matched)
			}
			for _, l := range e.Lines {
				if strings.HasPrefix(l, render.DockerfileMark) || strings.HasPrefix(l, render.CommitTimeMark) {
					t.Fatalf("marker line kept: %q", l)
				}
			}
		})
	}
}

func TestClassifyBuildEvents(t *testing.T) {
	oom := &api.TaskState{Events: []*api.TaskEvent{{Type: api.TaskStarted}, {Type: api.TaskTerminated, Details: map[string]string{"oom_killed": "true", "exit_code": "137"}}}}
	if e := classifyBuild([]string{"#5 [build 2/4] RUN make"}, oom, "failed"); e.Kind != "oom" {
		t.Fatalf("oom event: %+v", e)
	}
	start := &api.TaskState{Events: []*api.TaskEvent{{Type: api.TaskDriverFailure, DriverError: "failed to pull moby/buildkit:v0.18.2-rootless: i/o\nmore"}}}
	e := classifyBuild(nil, start, "failed")
	if e.Kind != "start" || strings.Contains(e.Summary, "more") {
		t.Fatalf("driver failure: %+v", e)
	}
	if e := classifyBuild(nil, nil, "lost"); e.Kind != "lost" {
		t.Fatalf("lost: %+v", e)
	}
	if e := classifyBuild(nil, nil, "failed"); e.Kind != "unknown" || len(e.Lines) != 0 {
		t.Fatalf("empty: %+v", e)
	}
	// At most buildExplainLines matching lines, the last ones.
	var many []string
	for range 50 {
		many = append(many, "#10 npm error 404 Not Found")
	}
	many = append(many, "#10 npm error last")
	if e := classifyBuild(many, nil, "failed"); len(e.Lines) != buildExplainLines || e.Lines[buildExplainLines-1] != "#10 npm error last" {
		t.Fatalf("lines: %d %q", len(e.Lines), e.Lines[len(e.Lines)-1])
	}
}

func TestClassifyBuildYarnBuildIsCompile(t *testing.T) {
	e := classifyBuild([]string{`#14 ERROR: process "/bin/sh -c yarn build" did not complete successfully: exit code: 1`}, nil, "failed")
	if e.Kind != "compile" {
		t.Fatalf("yarn build: %+v", e)
	}
	e = classifyBuild([]string{`#14 ERROR: process "/bin/sh -c yarn install --frozen-lockfile" did not complete successfully: exit code: 1`}, nil, "failed")
	if e.Kind != "dependencies" {
		t.Fatalf("yarn install: %+v", e)
	}
}

// Real logs where a broad pattern would pick the wrong kind.
func TestClassifyBuildOrdering(t *testing.T) {
	cases := []struct {
		name, kind string
		log        []string
	}{
		{"tsc with npm trailer", "compile", []string{
			"#14 12.3 src/a.ts(3,1): error TS1005: ';' expected.",
			"#14 12.4 npm error code 2",
			"#14 12.4 npm error path /app",
			"#14 12.4 npm error command failed",
			"#14 12.4 npm error command sh -c tsc -p .",
			`#14 ERROR: process "/bin/sh -c npm run build" did not complete successfully: exit code: 2`,
		}},
		{"next failed to compile", "compile", []string{
			"#14 30.1 Failed to compile.",
			"#14 30.1 ./app/page.tsx:4:1 Type error: Cannot find name 'foo'.",
			"#14 30.2 npm error code 1",
			"#14 30.2 npm error Lifecycle script `build` failed with error:",
		}},
		{"pnpm workspace", "compile", []string{
			"#14 9.1 packages/web build: src/x.ts(1,1): error TS1005: ';' expected.",
			"#14 9.2  ERR_PNPM_RECURSIVE_RUN_FIRST_FAIL  web@1.0.0 build: `tsc`",
		}},
		{"private go module in a step", "dependencies", []string{
			"#9 [build 3/6] RUN go mod download",
			"#9 2.1 go: github.com/acme/private@v1.0.0: invalid version: git ls-remote -q origin in /go/pkg/mod/cache/vcs/x: exit status 128:",
			"#9 2.1 \tfatal: could not read Username for 'https://github.com': terminal prompts disabled",
			`#9 ERROR: process "/bin/sh -c go mod download" did not complete successfully: exit code: 1`,
		}},
		{"sha256sum in a user step", "unknown", []string{
			"#7 1.0 sha256sum: can't open 'tool.tgz': No such file or directory",
			`#7 ERROR: process "/bin/sh -c ./fetch-tool.sh" did not complete successfully: exit code: 1`,
		}},
		{"npm install failure", "dependencies", []string{
			"#10 3.1 npm error code E404",
			"#10 3.1 npm error 404 Not Found - GET https://registry.npmjs.org/@acme%2fnope",
			`#10 ERROR: process "/bin/sh -c npm ci" did not complete successfully: exit code: 1`,
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if e := classifyBuild(c.log, nil, "failed"); e.Kind != c.kind {
				t.Fatalf("kind %q, want %q: %+v", e.Kind, c.kind, e)
			}
		})
	}
	// An OOM kill wins over a retry warning in the log.
	oom := &api.TaskState{Events: []*api.TaskEvent{{Type: api.TaskTerminated, Details: map[string]string{"oom_killed": "true"}}}}
	if e := classifyBuild([]string{"#10 5.0 npm warn request timed out, retrying"}, oom, "failed"); e.Kind != "oom" {
		t.Fatalf("oom event: %+v", e)
	}
	// The unknown kind's summary comes from its last error line, masked
	// later: classifyBuild keeps it apart.
	if e := classifyBuild([]string{"Error: token abc leaked"}, nil, "failed"); e.Kind != "unknown" || e.last != "Error: token abc leaked" || strings.Contains(e.Summary, "abc") {
		t.Fatalf("unknown: %+v", e)
	}
}
