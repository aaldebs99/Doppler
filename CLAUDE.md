# CLAUDE.md

Doppler keeps Pi-hole v6 replicas in step with a primary. It reads both sides over the REST API,
diffs in memory, and sends only per-item adds, updates and deletes, so a run with nothing to change
makes zero writes and never restarts FTL. It syncs groups, allow/deny exact/regex domains,
adlists, clients, local DNS host records and CNAME records from one primary to any number of
replicas (replicas need FTL v6.3 or newer). It is one static Go binary in a distroless image, configured by one YAML file with
environment overrides, run once or as a daemon. Tools and tasks all come from mise
(`.mise/config.toml`).

## Definition of done

**`mise run ci` passes.** It runs exactly the gates CI runs (`ci:parity` enforces this). Do not
call a change done while any of them is red. Run a single gate with `mise run <task>`. Three of
the gates (`lint:renovate`, `test:e2e`, `build:image`) need a running Docker daemon.

## Layout

Module `github.com/aaldebs99/doppler`.

| Path                | Responsibility                                                                                                                                        |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `cmd/doppler`       | flags, subcommands, signal handling, wiring; the only package that writes to stdout/stderr                                                            |
| `internal/config`   | YAML load, env overrides, `*File` secrets, defaults, validation, redaction                                                                            |
| `internal/pihole`   | stdlib HTTP client for the Pi-hole v6 API: auth, version, groups, domains, adlists, clients, config items, restartdns, gravity, retries, typed errors |
| `internal/diff`     | generic diff producing adds, updates and deletes in a deterministic order                                                                             |
| `internal/syncer`   | one kind per category, run orchestration, CNAME restart state, run report (not `sync`: no stdlib shadowing)                                           |
| `internal/schedule` | interval and cron loop, no overlapping runs, stops on context cancel                                                                                  |
| `internal/notify`   | success/failure webhooks                                                                                                                              |
| `internal/health`   | `/healthz`, `/status`                                                                                                                                 |
| `test/e2e`          | `//go:build e2e`; a Docker CLI harness that runs real Pi-hole containers on a private network                                                         |
| `tools/xtask`       | separate Go module: the ratchets and `ci-parity`; it never imports Doppler                                                                            |
| `deploy/kubernetes` | example app-template HelmRelease, ConfigMap and Secret stub                                                                                           |
| `config/`           | annotated example config: every key, documented                                                                                                       |

The main module's only dependencies are `go.yaml.in/yaml/v4` and `github.com/adhocore/gronx`.
Adding another one needs the maintainer's approval first.

## Tasks

| Task                                                                          | Purpose                                         |
| ----------------------------------------------------------------------------- | ----------------------------------------------- |
| `fmt`, `fmt:check`                                                            | gofumpt + goimports (golangci-lint fmt) + oxfmt |
| `lint:go`, `lint:workflows`, `lint:shell`, `lint:dockerfile`, `lint:renovate` | linters                                         |
| `check:tidy`, `check:vuln`                                                    | go.mod/go.sum drift, govulncheck                |
| `test:go`, `test:e2e`                                                         | unit tests with `-race` / Pi-hole containers    |
| `ratchet`, `ratchet:{lines,complexity,suppressions,pins,test}`                | forward-only gates (docs/ratchets.md)           |
| `build`, `build:image`                                                        | static binary in `dist/` / image `doppler:dev`  |
| `release:binaries`                                                            | release archives + checksums (`VERSION=vX.Y.Z`) |
| `ci`, `ci:parity`                                                             | the full gate / CI-list parity                  |

Releases are cut by release-please (`.github/workflows/release.yml`, `release-please-config.json`).
Every push to main refreshes a `chore(main): release X.Y.Z` PR; merging it tags `vX.Y.Z` (Go
module versions need the `v`), builds the archives and the image, and publishes the GitHub
Release. Every pull request dry-runs the multi-arch image build (`image.yml`), and every push to
main that passes CI publishes `ghcr.io/aaldebs99/doppler:main` (`ci.yml`); all three go through
`build-image.yml`. Never push a release tag by hand or edit `CHANGELOG.md` or
`.release-please-manifest.json`. Commit subjects and PR titles are Conventional Commits, because
release-please derives the version and the changelog from them.

## Principles

- **Ratchets only tighten.** Never raise a cap. Never add an exception entry to get a red gate
  through. Bring the code under the cap instead: split the file, extract a function, or move code
  to a sibling file. When a frozen number improves, lower it in the same commit, because slack
  fails the gate. Complexity is measured by the gocognit library inside `tools/xtask`, not by
  golangci-lint. The limits are 25 per function and a **sum** of 200 per file. A file over the
  file cap needs code moved to another file; a helper in the same file does not help. Details are
  in `docs/ratchets.md`.
- **Every config key is documented.** Add the field with a default in `internal/config/config.go`,
  document it in `config/doppler.example.yaml` (a `# Var:` line and a description), and it is
  settable as `DOPPLER_…`; `TestExampleDocumentsEveryKey` fails CI otherwise.
- **Strong types.** Model states as typed string enums (`type Mode string` plus constants) and
  switch on them exhaustively: the `exhaustive` linter is configured so that a `default:` branch
  does not count, so a new value breaks every switch that forgot it. No mode bools in APIs; a
  `bool` parameter that selects behaviour becomes a named type.
- **No lint suppressions.** No `//nolint`, `//lint:ignore` or `#nosec`: the suppressions ratchet
  caps them at 0. Fix the code. If a linter is wrong, reconfigure it in `.golangci.yml` for
  everyone, with a comment saying why.
- **Errors are wrapped with `%w`** where context helps, and checked with `errors.Is`/`errors.As`.
  Every Pi-hole API failure is a `*pihole.APIError`.
- **Logging is `log/slog`.** `fmt.Print*` and `println` are forbidden outside `cmd/doppler`
  (forbidigo).
- **Pins move together.** The Go version is pinned in `.mise/config.toml`, both `go.mod` files and
  the Dockerfile's `ARG GO_VERSION`; change every copy in one commit (`ratchet:pins` checks it, and
  Renovate groups them). Tool and action versions are exact and at least 3 days old; actions are
  pinned by full commit SHA with a `# vX.Y.Z` comment.
- **Task bodies are POSIX `sh`**, not bash: no `[[ ]]`, no `<(...)`, no `pipefail`.
- **End-to-end tests touch only the containers the harness starts.** Never point Doppler or a test
  at a real Pi-hole.
- **Never commit `docs/superpowers/` or `.superpowers/`.** Both are gitignored local working files;
  never `git add -f` them.
