# Vesta — agent notes

Personal project of Genar. Read `README.md` and `CONTEXT.md` (vocabulary) first; decisions live in `docs/adr`.

## Where things live

`cmd/vesta` is the CLI: one file per command group, each registering its commands into the `commands` map of `main.go`
from an `init`. `docs-site/src/content/docs/reference/cli.md` must cover every command and flag (`cmd/vesta/docs_test.go` checks it).
In text output, `cmd/vesta/format.go` is where times, durations, shares and token counts are written and where a line
longer than 119 columns is wrapped.

`docs-site/` is the public documentation (Starlight, served at getvesta.app/docs; `docs/maintaining.md`). The
pages of `start/`, `guides/` and `reference/` are written by hand in `docs-site/src/content/docs/`; the glossary, the
decisions and the agent skill page are generated from CONTEXT.md, `docs/adr` and `skills/vesta/SKILL.md` by
`docs-site/scripts/sync.mjs`, so edit those, not `concepts/`, `adr/` or `agents/skill.md`. A command or flag added to
`cmd/vesta` needs its place in `reference/cli.md` (`cmd/vesta/docs_test.go` fails without it) and a changed route needs
`control-api.md`. The README keeps the requirements table and the Quick start, which `readme_test.go` keeps equal to
the docs'. A link to a page that does not exist fails the docs build, and so does a banned word (`docs-site/scripts/textlint.mjs`: the
old name, "demo data", "fixture"). `scripts/docscheck.sh` is its gate. The docs are public: no real Host names (the generator rewrites them with the
landing's aliases) and no links into this private repo. Their design is the landing's (`site/index.html`'s tokens, read
at build time; style in `docs-site/src/styles/vesta.css`). The docs' screenshots are `docs-site/public/shots/*.png`,
captured from the dev server by `docs-site/scripts/shots.mjs`: recapture the ones a UI change alters.

The packages are under `internal/`; each has a package doc comment (`go doc ./internal/NAME`). Tests sit next to the
code in `*_test.go`, and so does code only a test calls. These contracts are not in the doc comments' first line:

- `wire` is the composition root: `wire.Build` assembles the control API, the web UI (`/ui/`) and the endpoint on one mux
  from the adapters `vesta serve` and the dev server bring.
- `control` has one `*_routes.go` file per route group; the web UI's subset and the Fleet forwarding reuse it. The
  unix socket answers `GET /metrics` (the Host's state, read by `vesta metrics`), `GET /ps?warnings=1` (what `vesta ps`
  reads; plain `GET /ps` is the bare list peers read) and `GET /plans?fleet=1`.
- `apierr` maps the errors of `deploy` and `cookbook` to one HTTP status for the endpoint and the control socket.
- `deploy`: a `Cause` is a typed token (`cause.go`); `causeStep` is the one place that turns a cause into the next
  step, which feeds the error's text and the `Hint`. `Hint.Next` writes each command with a `{host}` marker,
  `Hint.NextFor` fills it for a peer, `Hint.Force` says a forced start gets past it.
- `dialect`: a Dialect reads the members named in `Reads` and returns an `Edit`, the top-level members it sets or
  deletes, never a whole body; the endpoint splices them into the request's raw bytes, so messages, tools and input
  reach the engine as the client sent them.
- `endpoint`: every reply carries the request's id (`X-Request-Id`, `Request-Id`), which telemetry keeps; a peer Host
  adopts the id it is sent; an engine's own id is kept as `X-Engine-Request-Id`.
- `fleet`: `Route` is the one rule for which Host serves a model (endpoint, Pool members, peer paths, `clients` all call
  it); `PeersOf` serves a Host that may have no Fleet; `ReadKey` is the one way a token or Client key file is read.
  `peerapi` is how this Host calls a peer (one HTTP client, one GET), and `Classify` files a failed call in a `Bucket`
  that gives the one sentence the 502, the Host switcher and `vesta host ls` show.
- `strictjson.Decode` reads `host.json` and the Cookbook's files and refuses unknown fields; `atomicfile` writes every
  file a reader may see half-written (holds, marks, manifests, configs); `httpjson` writes the JSON replies of every
  HTTP surface; `units` and `duration.Short` write sizes, shares and durations.
- `telemetry`: `Activity` is what the web UI's charts draw, already in buckets, and the one place that splits a card's load
  over the requests running at the time; `Live` holds the requests in flight, which have no record until they end. In the
  UI, `activitydata.js` turns that reply into words and layers (pure), `activitydraw.js` draws them, `activity.js` is the
  component the Host view and the Fleet view share.
- `cookbook`: `cookbook/cookbooktest` builds a throwaway Cookbook for tests, `cookbook/testdata` holds the golden launch
  pins. `fit/fittest` lays out a Host's files for tests; `executor/executortest` is the contract every Executor
  adapter's tests run.
- `clients` embeds `omp_extension.ts`; `clients/jstest` tests it under node.

## Git workflow

- Work on a branch in a worktree under `.worktrees/` and open a pull request: `main` is protected, and its `check` and
  `ui` jobs must pass. Push only when asked.
- Gate before opening the pull request: `scripts/check.sh` (about 30 s; the script lists its steps and stops at the first
  red one). Plain `go vet ./... && go test ./...` skips its guards, staticcheck, the `uidev` build, the race runs and the
  node suites.
- Browser gate: `scripts/uicheck.sh [ADDR]` (about 40 s), green before opening a pull request with any change under `internal/ui/assets` or
  `internal/ui/devserver`; update `internal/ui/devserver/check.mjs` in the same commit when a change moves text or
  selectors it looks for. `scripts/check.sh` does not run it.

## Web UI dev server

`internal/ui/devserver` (build tag `uidev`) serves the web UI over fake engines, with its config, state and data in a
temporary directory, so the UI runs without a GPU and never touches the real config, Berth or ports 7700 and 18200.
`scripts/uicheck.sh` builds it, starts three (`-fixture full`, `empty` and `single`), runs `check.mjs` in Chromium and
stops them; its header lists the environment it takes. To run one by hand:

    go build -tags uidev -o /tmp/vesta-devserver ./internal/ui/devserver
    /tmp/vesta-devserver -addr 127.0.0.1:18300 > /tmp/vesta-devserver.log 2>&1 &
    grep -o 'http://[^ ]*' /tmp/vesta-devserver.log | head -1

- Build a binary first: the fake engines are child processes of the same executable. Stop it with SIGTERM.
- The pair URL works once: start a fresh dev server for every run.
- The fake engines listen on the `-addr` port plus an offset (20 ports at most), so each worktree or agent uses its own
  `-addr`, at least 20 ports from any other (150 for `scripts/uicheck.sh`).
- `-week` fills a week of use before the last hour, for the 24 h and 7 d charts; `-db FILE` starts from a copy of a telemetry
  database instead (set its rows' `host` to `dev` first; never point anything at the live one).
- `-fixture full|single|empty` picks the starting state; `-claim-at` and `-claim-for` fake a claim on the cards (`-h`
  lists the flags).

## Live services: hands off

`vesta serve` runs as `vesta.service` on alpaca and vicuna (`llos.service` on a Host not yet moved, see `docs/migrating-from-llamos.md`) and serves every Harness. Build and test only: never
restart, stop or reinstall it, never run `vesta up/down/free/berth install` or anything else that loads or unloads
models on the cards, and never edit `~/.config` Harness files, unless the issue asks for exactly that. The landing page
(`site/`) is published by Genar.
`scripts/mactrial.sh` is Genar's, for a borrowed MacBook: never run it (it launches agents, a server and Tailscale). `go test ./scripts`
runs it against fakes (`scripts/testdata/mactrial`), which is safe and needs bash and jq.

## Deploying

Only when Genar asks. `scripts/deploy.sh [--dry-run] [--rollback] [HOST...]` deploys (docs, "Operate": "Update a Host"); agents
may run `--dry-run`, never the real thing. It refuses a dirty tree, except for `--rollback`.

## Issues

Work is tracked in GitHub issues (bug and feature templates). Reference the issue in the pull request; a change that
alters behavior says in its description how it was checked.
