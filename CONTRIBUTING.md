# Contributing to Vesta

Vesta is a personal project, built for and run on its author's machines (see the [README](README.md)). It is public
because others may find it useful, so issues and pull requests are welcome. Expect a slow, opinionated review: the
maintainer keeps the scope small and may decline a change that does not fit.

Before a larger change, open an issue first and say what you want to change and why. Read [CONTEXT.md](CONTEXT.md) for
the vocabulary (Host, Fleet, Cookbook, Registry, Pool, Harness...) and [docs/adr](docs/adr) for the decisions already
made; use those words in code, commit messages and issues.

## Build

You need Linux, Go (the version in `go.mod`), Node 22 or later (24 in CI) and bubblewrap (`bwrap`, the jail the Exam's
tests run Attempts in; on Ubuntu 23.10 and later also see [Exams](https://getvesta.app/docs/guides/exams/#isolation)).
NVIDIA cards, Berth and Docker are only needed to run models on a real Host, never to build or test.

    go build -o ~/.local/bin/vesta ./cmd/vesta
    go test ./...

The tests use fake engines and temporary directories. They never touch your `~/.config/vesta`, Berth, the cards or
ports 7700 and 18200.

## Run the checks

`scripts/check.sh` is the gate; a change merges only when it is green (under a minute on the maintainer's laptop; the first run fetches staticcheck
into the module cache, so it needs network). It runs, in order, and stops at the first red step: no large files and no
conflict markers in tracked files, `gofmt`, `go vet`, staticcheck, `go test ./...`, the same three for the `uidev` build,
the race detector on the packages where goroutines meet, and the node test suites.

    scripts/check.sh

A change under `internal/ui/assets` or `internal/ui/devserver` also needs the browser gate, which runs the web UI over
fake engines in Chromium (under a minute on the same laptop; it installs `playwright-core` into `~/.cache/vesta-uicheck` and wants a Chromium
under `~/.cache/ms-playwright`, or `CHROME=/path/to/chromium`; the script's header lists the environment it reads):

    scripts/uicheck.sh

A change to the README, `CONTEXT.md`, `docs/adr`, `skills/`, `docs-site/` or a command in `cmd/vesta` also needs
`scripts/docscheck.sh`: the public documentation is `docs-site/` (its glossary, decisions and agent skill pages are
generated from `CONTEXT.md`, `docs/adr` and `skills/`, the rest is written by hand; `docs/maintaining.md` says which),
and every command and flag needs its place in `docs-site/src/content/docs/reference/cli.md`.

CI runs the same scripts on every pull request.

## The web UI without a GPU

`internal/ui/devserver` serves the web UI over fake engines, with its state in a temporary directory:

    go build -tags uidev -o /tmp/vesta-devserver ./internal/ui/devserver
    /tmp/vesta-devserver -addr 127.0.0.1:18300

It prints a pairing URL once; open it. `-h` lists the flags (`-fixture full|single|empty`, and more).

## Issues

Use GitHub issues: pick the bug or feature template. A bug report needs the `vesta version`, how Vesta runs (the
`vesta.service` unit or by hand), the cards and engines involved, and the output of `vesta doctor` and of the
failing command. Do not paste API keys, Fleet tokens or `host.json` files that hold them.

Security problems do not go in a public issue: see [SECURITY.md](SECURITY.md).

## Pull requests

- One logical change per pull request, based on `main`, small enough to read in one sitting. Say what changes and how
  you checked it; link the issue.
- `scripts/check.sh` must be green (and `scripts/uicheck.sh` or `scripts/docscheck.sh` when the sections above apply).
  CI runs them, and a red CI is not reviewed.
- A behavior change comes with a test that fails without it; a bug fix with a test that reproduces the bug. Tests sit next
  to the code in `*_test.go` and must be deterministic and isolated: no network, no real cards, no real home directory.
- Match the existing code: one file per command group in `cmd/vesta`, the package boundaries in `internal/`, `strictjson`
  for config files, `atomicfile` for files a reader may see half-written. `gofmt` is enforced.
- A user-visible change updates the documentation (`docs-site/src/content/docs/`, and the README when the Quick start
  changes) and, for a CLI change, the CLI reference. A new decision with lasting consequences is an ADR in `docs/adr`.
- Never commit built binaries, databases, real Host names, tailnet addresses, API keys or tokens. Examples use the demo
  Hosts alpaca, vicuna and guanaco and addresses like `100.64.0.1`.
- Commit messages say what changed and why, in the imperative; no merge commits in a pull request.

By contributing you agree that your work is released under the [MIT license](LICENSE).
