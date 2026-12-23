# Contributing

Thanks for looking. [CLAUDE.md](CLAUDE.md) is the short version of how the
project works and of its house rules; [DESIGN.md](DESIGN.md) says why
things are the way they are; the user docs are in `docs/`.

## Checks

Run the checks for what you touched before opening a pull request:

```sh
gofmt -l .                                # prints nothing
go build ./... && go vet ./... && go vet -tags integration ./...
go test ./...                             # unit tests (also runs the fuzz seeds)
(cd web && npm ci && npm run build)       # the UI
(cd docs && npm ci && npm run build)      # the docs site
test/integration/run.sh                   # API end to end on a dev Nomad + Consul
```

## CI

`.github/workflows/ci.yml` runs on every pull request and push to `main`:

| Job | What it checks |
| --- | --- |
| go vet + unit tests | gofmt, `go vet` (also with `-tags integration`), `go test -race`, the Terraform provider's build, generated docs and release config |
| UI build | `npm ci && npm run build` in `web/`; its output is the `ui-dist` artifact the UI jobs use |
| UI first run + accessibility | `test/ui/first-run.mjs` and `test/ui/a11y.mjs` on the demo in headless Chrome (`test/ui/chrome-docker.sh`), about 4 minutes; a failure fails the change |
| UI visual comparison (informational) | `test/ui/visual.mjs` against the baselines; a difference is a warning and the `ui-visual-report` artifact, not a failure |
| dependency vulnerabilities | `govulncheck` of both Go modules (fails on vulnerabilities reachable from our code) and `npm audit --omit=dev --audit-level=high` in `web/` and `docs/` |
| edge image | a change under `deploy/caddy/` comes with a new `deploy/caddy/VERSION` and builds |
| docs build | the VitePress site; dead links fail |
| integration (four parts) | `test/integration/run.sh` on Nomad + Consul from releases.hashicorp.com |
| docker image | the control plane's image builds |
| shellcheck | `deploy/*.sh`, `internal/render/*.sh`, `docs/public/cli.sh`, `test/ui/*.sh` |

The same locally:

```sh
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
(cd web && npm audit --omit=dev --audit-level=high)
CHROME=test/ui/chrome-docker.sh node test/ui/a11y.mjs    # or a local Chrome
```

govulncheck checks the standard library of the Go version CI installs (the
`go` line of `go.mod`): after a Go security release, raise that line.
Dependabot (`.github/dependabot.yml`) proposes Go, npm, GitHub Actions and
Docker updates weekly, minor and patch versions grouped. Releases
(`release.yml`) sign the images and files with cosign keyless and attach
SBOMs: [Verify the release](https://flotila.dev/guide/install#verify-the-release).

## Fuzzing

The parsers of untrusted input have Go fuzz targets (`func FuzzX(f
*testing.F)` in a `*_test.go` file next to the code). Their seed corpus
(the `f.Add` calls and the files in `testdata/fuzz/FuzzX/`) runs as normal
unit tests with `go test ./...`, so CI checks them on every change.
Fuzzing itself is run by hand, one target at a time:

```sh
go test -run='^$' -fuzz='^FuzzConvert$' -fuzztime=60s ./internal/compose
go clean -fuzzcache                       # the generated corpus grows quickly
```

| Package | Targets | What they check |
| --- | --- | --- |
| `internal/yamlx` | `FuzzToJSON`, `FuzzFromJSON` | YAML 1.2 to JSON gives valid JSON that reads back as itself; YAML written by `FromJSON` reads back as the same value |
| `internal/dotenv` | `FuzzParse` | valid names and line numbers; entries written back as `KEY="value"` parse to the same variables |
| `internal/compose` | `FuzzConvert` | a compose file converts or fails cleanly; the flotila.yaml reads back |
| `internal/paasimport` | `FuzzHeroku`, `FuzzRender` | Procfile + app.json and render.yaml the same way |
| `internal/tarsafe` | `FuzzName`, `FuzzGuard` | accepted names are relative, clean, without `..`; nothing is accepted at or under a symlink of the archive |
| `internal/app` | `FuzzParseLicense`, `FuzzCron`, `FuzzLogRegex` | SPDX expressions print back to the same tree; cron expressions through every validation and schedule window; accepted log regexes compile and their VRL literal cannot end early |
| `internal/seal` | `FuzzOpen`, `FuzzSealOpen`, `FuzzOpenPayload` | malformed sealed values fail cleanly; what seals opens to the same payload |
| `internal/cosign` | `FuzzParseKeys` | PEM keys parse or fail cleanly; a parsed private key's signature verifies |
| `internal/sigstore` | `FuzzParseTrustedRoot`, `FuzzVerifyBundle`, `FuzzVerifyClassic`, `FuzzTUFMeta` | trusted roots, bundles, classic signatures and TUF metadata fail cleanly; the canonical JSON form is stable |
| `internal/server` | `FuzzNotifyTemplate`, `FuzzEscapers`, `FuzzLogFilter`, `FuzzPlainMarkdown`, `FuzzSanitizeTar` | notification templates stay within the output cap without control characters; escaped values cannot open Markdown or mention a channel; a limited user's log filter keeps to their projects; an uploaded tar is re-encoded with safe names only, and the result passes again unchanged |

Each target skips inputs over 64 KiB or so: the parsers' own size limits
are tested by their unit tests, the fuzzers look for panics, hangs and
broken invariants. When the fuzzer finds a failing input it writes it to
`testdata/fuzz/FuzzX/<hash>`: fix the code, keep the file as a regression
seed and commit both.
