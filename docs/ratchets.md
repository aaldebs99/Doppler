# Ratchets

A ratchet is a CI gate that lets a number move in one direction only. Each one has a cap, and an
exception list for the rare case where the cap is genuinely wrong for one file or function. The
exception list holds **frozen numbers**: the exact current value, plus a reason.

All of them live in `tools/xtask`, a separate Go module that never imports Doppler (its only
dependencies are `github.com/uudashr/gocognit` and `github.com/BurntSushi/toml`), and run through
mise:

| Task                            | What it checks                                              |
| ------------------------------- | ----------------------------------------------------------- |
| `mise run ratchet:lines`        | no Go file over 1000 lines, and no NUL bytes                |
| `mise run ratchet:complexity`   | cognitive complexity: function <= 25, file **sum** <= 200   |
| `mise run ratchet:suppressions` | per-file lint-suppression count may only fall               |
| `mise run ratchet:pins`         | the Go version agrees across every file that repeats it     |
| `mise run ratchet`              | all four                                                    |
| `mise run ratchet:test`         | the ratchets' own unit tests                                |
| `mise run ci:parity`            | `ci.yml` and `[tasks.ci].depends` run the same set of tasks |

Exit codes are the same for all of them: `0` pass, `1` violation, `2` layout or tool error (a
missing file, an unparsable config, a failing `git`). A layout error is never treated as a pass.

To run one by hand: `go -C tools/xtask run . ratchet lines` (or `complexity`, `suppressions`,
`pins`, or `ci-parity` instead of `ratchet lines`). Note that `go run` reports every non-zero exit
as `1`; the mise tasks run `go -C tools/xtask tool xtask …` instead, which passes the `2` through.

## The shared rules for frozen exceptions

`lines`, `complexity` and `suppressions` share one policy
(`tools/xtask/internal/ratchet/frozen.go`). An entry is `Frozen{Key, Value, Reason}`, and **the
only passing state for a frozen entry is "over the cap and exactly at its frozen number"**.
Everything else fails:

| Outcome     | Meaning                                             | Fix                                  |
| ----------- | --------------------------------------------------- | ------------------------------------ |
| offender    | over the cap and not in the list                    | bring it under the cap               |
| regression  | frozen, and the value grew                          | bring it back down                   |
| slack       | frozen, and the value shrank                        | lower the frozen number, same commit |
| stale       | frozen, but now at or under the cap                 | delete the entry                     |
| unknown     | the frozen key matches nothing (renamed or deleted) | fix or delete the entry              |
| duplicate   | the same key frozen twice                           | merge them                           |
| unjustified | the reason is 20 characters or fewer                | say why, and what would remove it    |

**Why slack fails.** If a file shrinks from 1200 lines to 1100 and the entry still says 1200,
there are now 100 lines of headroom that anyone can grow back into without the gate noticing. The
improvement is only kept if the number moves with it. Failing on slack forces that edit into the
same commit as the improvement. That is the "ratchet" part: every improvement becomes the new
ceiling.

**Why stale fails.** An entry that outlives its fix would let the next change push that file back
over the cap without anyone noticing.

All exception lists **ship empty**. Keep them that way where you can. Adding an entry should be
rare enough that a reviewer asks about it.

The three ratchets govern the same files, every `.go` file in the listing, and share one
`MinScanned` floor (in `tools/xtask/internal/ratchet/lines.go`). A scan that finds fewer files
than that is treated as broken (wrong root, broken git listing), not as clean, and fails as a
layout error. That stops the gates passing when they have checked nothing. Raise the floor as the
repo grows.

## `ratchet:lines`

- **Measures:** physical lines (comments and blanks included) of every `.go` file that is tracked
  or untracked-but-not-ignored (`git ls-files --cached --others --exclude-standard`), tests
  included. Any Go file that contains a NUL byte also fails, and that cannot be excepted: git would
  treat the file as binary and drop it from every diff.
- **Cap:** 1000 lines, inclusive.
- **Exception list:** `Exceptions` in `tools/xtask/internal/ratchet/lines.go`.
- **Updating:** split the file along a seam that already exists. Only freeze it if splitting is
  genuinely wrong. When a frozen file shrinks, lower its number in the same commit.

## `ratchet:complexity`

- **Measures:** cognitive complexity (SonarSource's definition) of every function declaration in
  every listed `.go` file, `_test.go` files included: a test nobody can follow is a test nobody
  dares change. Each file is parsed with `go/parser` and scored with
  [gocognit](https://github.com/uudashr/gocognit). A function literal counts toward the function
  that contains it, as gocognit scores it, and gets no entry of its own.
- **Not the linter.** golangci-lint's `gocognit` and `cyclop` linters are disabled in
  `.golangci.yml`, so there is one opinion on complexity, with frozen exceptions that may only
  fall, and a per-file sum no linter has. gocognit's own ignore directive has no effect here: the
  ratchet parses without comments, so a function cannot opt out.
- **Caps:** each function <= 25. Each file: the **sum** of its functions' scores <= 200.
- **The file cap is a sum.** Moving code into a helper function in the same file does not lower it,
  because the helper's score still counts toward the same file. To bring a file under the cap,
  move code into a sibling file. To bring a function under its cap, extracting a helper does work.
- **Exception lists:** `FunctionExceptions` and `FileExceptions` in
  `tools/xtask/internal/ratchet/complexity.go`. A function key is `"path/to/file.go::Func"`, and a
  method's is `"path/to/file.go::Type.Method"` (pointer or not, type parameters dropped). When one
  file has several functions with the same key (several `init` functions, say), every one gets a
  `#N` suffix in order of appearance: `"file.go::init#2"`. A file key is its path. Tolerance is +0.

## `ratchet:suppressions`

- **Measures:** the number of lint escape hatches in each `.go` file: `//nolint` and `// nolint`
  (golangci-lint), `//lint:ignore` (staticcheck) and `#nosec` (gosec). Counting is a plain
  substring match, so a marker inside a string literal or a block comment counts too. That is
  deliberate: a counter that understood Go syntax could have a bug that quietly under-counts.
- **Cap:** zero per file.
- **Exception list:** `Baseline` in `tools/xtask/internal/ratchet/suppressions.go`, which records
  each file's exact count.
- **Updating:** fix the code the linter flagged. If the linter is wrong, reconfigure it in
  `.golangci.yml` for everyone, with a comment saying why, rather than suppressing it in one place.
  If a suppression is really warranted, freeze the file at its new count, with a reason. Removing
  a suppression means lowering the count in the same commit. Otherwise the gate fails on slack.

## `ratchet:pins`

This one has no exception list. It is an equality check between files that each hold a copy of
the Go version:

- `.mise/config.toml` `[tools].go` = `go.mod` `go` directive = `tools/xtask/go.mod` `go`
  directive = every `ARG GO_VERSION=` in the `Dockerfile`

A missing file, a missing `go` directive or a `Dockerfile` without `ARG GO_VERSION=<version>` is a
layout error (exit 2), not a pass. When the versions disagree, the failure lists every location
with its value.

**Updating:** change every copy in one commit. If the version turns up in a new file, add it to
`tools/xtask/internal/ratchet/pins.go`.

## `ci:parity`

- **Checks:** the set of tasks that `.github/workflows/ci.yml` runs as `mise run` steps (YAML
  comment lines ignored) equals `[tasks.ci].depends` in `.mise/config.toml`, in both directions.
  If either set is empty, or either file is missing, the check fails with a layout error.
- **Why:** `mise run ci` promises "if this passes locally it passes in CI". A gate added to only one
  side breaks that promise without anyone noticing.
- **Updating:** a new gate is a new task, one step in `ci.yml`, and one entry in `depends`, all
  added together.
