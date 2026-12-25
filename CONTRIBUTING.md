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

## Screenshots

The UI screenshots on the docs home page
(`docs/public/screenshots/<page>-<light|dark>.webp`) are shot from the demo
data (`?mock`) by headless Chrome. Retake them after a UI change that shows
on those pages, and look at them before committing:

```sh
(cd web && npm ci && npm run build) && node docs/brand/screenshots.mjs
```

`CHROME` names the browser binary; page names as arguments shoot only
those. See `docs/brand/README.md`.

## Template images

The built-in templates (`internal/templates/builtin/*.yaml`) pin image
tags. A test behind the `network` build tag resolves the manifest of every
image they deploy (each app's, sidecar's and cron entry's image, and each
database's image from its kind's default version) from its registry,
without pulling layers, so `go test ./...` stays offline:

```sh
go test -tags network -run TestTemplateImages ./internal/templates/ -v
```

It fails for each image that does not resolve, naming the template and
where the image is used; fix the template with the closest existing tag
of the same version line. Tags more than one major version behind the
newest tag of the same shape are only logged (`info:`). Run it after
changing a template's image or a database kind's default version.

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
