---
title: "Operate"
description: "Metrics, measuring speed, a failing Cookbook commit, updating a Host, releases, moving other services in, retention."
sidebar:
  order: 9
editUrl: false
---
## Metrics

`vesta metrics` prints the Host's current state in one document: the Deployment running on the card, the latest
hardware sample (VRAM, util, power, temperature, RAM), the cards that fell off the bus or cannot be used, the claims and free-hold, the
aliases the Cookbook serves, what each Plan's quota does to its models (see [Plans](/docs/guides/plans-and-roles/#plans)) and the measured speed of
every recipe it ran (last 24 h by default; `--since 7d` or `--since 12h` for another window). `--json` prints the same
document as JSON, with times to the whole second and without a time that is zero (a quota reading with no reset has no
`resets_at`). Use it for "how is the Host doing" questions instead of scraping several routes; `vesta plans --json` has
the quota of the cloud Plans in detail.

The document comes from `GET /metrics` on the control socket, which every Host serves — `vesta metrics` calls it locally,
or on a peer through `--host NAME` — and which the endpoint forwards to peers as `/v1/vesta/control/metrics` (the Host
switcher). Peers read it with the peer key the same way they read `/v1/vesta/control/status`. `GET /ps?warnings=1`
answers `{deployments, gpu_lost, gpu_unusable, catalog_error, yielded, kept}` where plain `GET /ps` answers the bare list peers read; `vesta ps` uses
it so one call shows both.

## Measuring speed

`scripts/bench-speed.py MODEL` measures a running model through this Host's endpoint (Python 3, standard library only; `vesta
up MODEL` first, it never loads anything): decode tokens/s of one ~1K-token answer with thinking off, seconds to its first
token, prompt tokens/s reading a fresh ~16K-token prompt, and total tokens/s with four answers at once. It prints one row
per run (`--runs N`, default 2: the first read of a [Basalt](/docs/concepts/glossary/#native-engine-profile) model's n-gram table comes cold from the disk, so a first run can
read prompts slower). `--endpoint URL` (default `http://127.0.0.1:7700/v1`, or a peer's) and `--key-file FILE` (default
`~/.config/vesta/keys/bench.key`) say where to ask and with which Client's key: make one with `vesta clients add bench
--harness other`, so the requests stay apart from a Harness's in the telemetry.

The method is [p4u's `bench-speed.sh`](https://github.com/p4u/rtx5090-vllm) (MIT), unchanged, so a number can be compared with
his table (Qwen4-35B-A3B on Basalt: 444 / 0.05 s / 34,353 / 970 on a headless RTX 5090). It measures the engine as the
endpoint serves it, so the Dialect and the forwarding are in it; it says nothing about quality.

## A Cookbook commit that fails

A Cookbook or Registry commit that fails to load or to pass `vesta cookbook check` does not stop `vesta serve`, at start or
later. A running serve keeps the Catalog it has; a start loads the last good Catalog (the commits of the last good
load, kept in `catalog-good.json` in the state directory and read back from git) or, when none is recorded or it no
longer loads, an empty one with no recipes. The endpoint, the socket and the web UI come up either way, the watcher
keeps looking for the next commit, and the refusal stays in `catalog_error` (null when there is none) of `GET /metrics`
and `GET /status` (the commits, the first problems, when, and what is served instead), in the output of `vesta metrics`
and `vesta ps`, in `GET /roles`' warnings and in a notice in the web UI's rail, until a good commit is swapped in.

## Update a Host

On one Host, run the installer again (see [Releases](#releases)) and restart the service: `systemctl --user restart vesta`
(`launchctl kickstart -k gui/$(id -u)/app.getvesta.vesta` on a Mac). Every Host of a Fleet must run the same `vesta`.
For a Fleet you build yourself from a checkout:

`scripts/deploy.sh [--dry-run] [HOST...]` builds `vesta` once with `-X main.Version=<12 hex of HEAD>`, rolls it to every
peer in `vesta host ls` over ssh (the target `vesta host add` recorded; a peer reported down is skipped with a warning),
then to this Host last, and ends with the `vesta host ls` table, failing if a Host runs another version. Per Host it
swaps the binary atomically, restarts `vesta.service` with `--no-block` and waits up to 5 minutes for a new process to be
active (a Host that is serving drains for up to about 2 minutes). It refuses a dirty tree. `HOST` limits the run to those peers (`local`
or this Host's own name for this Host). `--dry-run` prints the steps and changes nothing.

Each Host keeps the binary a deploy replaced as `~/.local/bin/vesta.prev` (copied before the swap, so one level deep: the
next deploy of another version overwrites it; a rerun of the same version keeps it). `scripts/deploy.sh --rollback
[--dry-run] [HOST...]` puts it back the same way (peers first, this Host last, same restart and wait), checks first that
every Host has a `vesta.prev` so it restarts none otherwise, builds nothing and needs no clean tree. `vesta.prev` stays
after a rollback.

## Releases

A tag `vX.Y.Z` on `main` publishes a GitHub Release (`.github/workflows/release.yml`): `scripts/release.sh TAG [OUTDIR]`
builds `vesta` with `CGO_ENABLED=0` for linux/amd64, linux/arm64 and darwin/arm64, with the tag and the commit stamped in
(`vesta version` prints both, as does `vesta --version`), into `vesta_X.Y.Z_OS_ARCH.tar.gz` (the binary and `LICENSE`) and a
`checksums.txt`; the workflow installs those archives in a clean container with `site/install.sh` before it publishes
them, with the notes in `docs/release-notes/vX.Y.Z.md` when that file exists, then the generated list of pull requests
(`vX.Y.Z-rc1` makes a pre-release; any other tag becomes the latest, which `install.sh` takes). Versions are `0.x` until
the CLI settles; nothing is signed. `go install github.com/vestahq/vesta/cmd/vesta@latest` resolves to the newest tag
and reports it.

`site/install.sh` is what getvesta.app/install.sh serves (published with the landing page): it picks the
archive for the OS and architecture, takes the latest release (`VESTA_VERSION=v0.1.0` for another), refuses a download
that does not match `checksums.txt`, and installs to `~/.local/bin` (`VESTA_BIN_DIR` elsewhere; it stops at `INSTALL_DIR`
or `BIN_DIR`, other installers' names, rather than ignore them). Upgrading is running it again.
`scripts/release.sh v0.0.0-snapshot /tmp/out` is a release without a tag; `scripts/installtest.sh` runs the installer
against one in a container (checksum mismatch, unsupported architecture, upgrade, the install directory; about a minute,
needs docker). It also runs in CI when a pull request changes the release or the installer.

`scripts/onboarding-smoke.sh` is the Quick start as a test: in a fresh `ubuntu:24.04` container with Docker and no GPU it
runs `install.sh` (over a snapshot release of the tree, or the published one with `VESTA_VERSION`), `vesta init --yes
--cpu`, `vesta serve`, `vesta try`, `vesta connect other` and the `curl` it prints, and prints each step's time against
its budget (30 s, 90 s, 10 min, 30 s), failing over any. It pulls about 1.2 GiB and takes about five minutes; CI runs it
nightly, on demand and on a pull request that changes it (`onboarding-smoke` workflow), not on every pull request.

## Moving other services in

Move one service at a time. Turn a service off only once its recipe or launch runs under Vesta: until then the Executor
sees it as a stray holder of card memory. Vesta's endpoint listens on port 7700, so an old server on another port (11434,
8090) and Vesta never collide while they coexist.

## Reload and retention

A running `vesta serve` reads `host.json` at start only, so a change there needs a restart; the Cookbook is reloaded on
its own (and `pace.json` with it).

Telemetry (`telemetry.db`) keeps a Host's hardware samples at one second for 24 hours, then folds them into one-minute
rows, and deletes one-minute rows older than 90 days, except for each Deployment's highest RAM and highest VRAM row,
which `vesta fit` reads as measured peaks. Events and requests stay for good: they are small and feed the measured
speeds. No window of the web UI (1 h, 24 h, 7 d) or of `vesta metrics --since` reaches past 90 days of samples:
`--since` reads requests only, so any window works. These values are fixed, not settings.
