---
title: "Settings"
description: "Every key of host.json and pace.json: default, range and what it sets."
sidebar:
  order: 3
editUrl: false
---
Everything here is optional unless marked required; unset keeps the default, so a file that does not mention a knob
changes nothing. Durations are Go duration strings (`"90s"`, `"15m"`, `"24h"`).

## host.json

`~/.config/vesta/host.json`. `vesta` refuses to start on a value outside its range, naming the key, and on a key it does
not know.

| Key | Default | Range | What it sets |
| --- | --- | --- | --- |
| `name` | required | | the Host's name in the Fleet (`fleet` is taken) |
| `cards` | required | | card ids (`cards/nvidia/*.json` in the Registry); on a Mac, `apple-<chip>-<memory>gb` (`apple-m6-24gb`), which needs no card file |
| `cookbook` | required | | path of the Cookbook clone |
| `listen` | required | | addresses the endpoint listens on; to join a Fleet, add one the other Hosts can reach (see [Join a Fleet](/docs/guides/join-a-fleet/)) |
| `registry` | `~/.local/share/vesta/registry` (`vesta init` writes the list `vesta`, `sybil`) | a directory, or a list of `{name, path, role}` | the `registry/` subdirectory of the Registry clone, or the clones to merge, in order ([Several Registries](/docs/reference/settings/#several-registries)) |
| `store` | `~/.local/share/vesta/store` | | where fetched weights go |
| `adopted` | none | | `org/repo@<40 hex>` to a directory of weights already on disk |
| `executor` | `berth` on Linux, `local` elsewhere | `berth`, `local` | what starts the engines: Berth, or `vesta guard` per engine on a Host without Berth (ADR 0018); `berth.*` is ignored by `local`, and `doctor` skips the Berth findings |
| `berth.bin` | `berth` on PATH | | the Berth binary (`~/.local/bin/berth` after `vesta berth install`) |
| `berth.socket` | `$BERTH_SOCKET`, else `$XDG_RUNTIME_DIR/berth.sock` | | Berth's socket |
| `timings.ready_timeout` | `"15m"` | over 0 | how long a Deployment may take to report a loaded model |
| `timings.switch_wait` | `"10m"` | over 0 | how long a switch waits for the requests using the Deployment it stops |
| `timings.body_timeout` | `"60s"` | over 0 | how long the endpoint waits for a request's body |
| `timings.card_wait` | `"3m"` | over 0 | how long a start may wait for the card, with no other Deployment, claim or hold ahead of it, before `vesta ps` says so under its row |
| `container_port` | `18200` | 1 to 65535 | the host port container launches publish on 127.0.0.1 |
| `sources` | `["hf"]` | `hf`, `http`, `peers`, `torrent`, each once | the order weights are fetched from (see [Install a recipe](/docs/guides/run-models/#install-a-recipe)) |
| `torrent.aria2c` | `aria2c` on PATH | | the aria2c the `torrent` source runs |
| `torrent.max_upload` | `"256K"` | bytes per second, optionally with `K` or `M` | aria2c's upload limit during a torrent download |
| `serve_weights` | `false` | | let the Fleet's peers fetch this Host's verified weights (their `peers` source) |
| `images.allow` | `ghcr.io/sybil-solutions`, `ghcr.io/0xsero`, `vllm/vllm-openai`, `lmsysorg/sglang`, `ghcr.io/ggml-org` | repository prefixes (an empty list allows none) | the container images a Registry recipe may start; another one is refused at `up`, the Models view and `vesta doctor` until its repository is listed or `up --allow-image` allows it once. The Cookbook's own recipes are trusted ([ADR 0016](/docs/adr/0016-registry-is-shared-cookbook-is-yours/)) |
| `gpu.memory_limit` | the `iogpu.wired_limit_mb` sysctl when not 0, else two thirds of the RAM up to 32 GB and three quarters above | a size (`"48GiB"`, `"49152MiB"`) | on a Mac (a card of vendor `apple` or backend `metal`), the GPU memory limit, for a Mac whose limit the sysctl and the rule get wrong; it is the total of the meter and of Fit |
| `gpu.reserve` | 4 GiB up to 24 GiB of RAM, 8 GiB above | a size | on a Mac, the RAM kept for macOS and your apps: a recipe's GPU memory and host RAM needs together must fit in the RAM less this, or Fit says no |
| `pull_cookbook` | `false` | | run `git pull --ff-only` in the Cookbook about every minute, so a Draft saved on another Host arrives and the Catalog reloads. A Cookbook without an upstream is left alone; one that has diverged or cannot be reached is reported in `vesta metrics` (`cookbook_pull`) and the web UI, never merged. Git must work unattended under the service: an ssh key without a passphrase, or an https credential helper |
| `yield` | none | service unit names, not `vesta.service`; on a Mac launchd labels, not `app.getvesta.vesta` | systemd user units (`"idol-demo.service"`), on a Mac launchd jobs (`"com.example.idol-demo"`), that a start with a contested card stops first |

```json
{"timings": {"ready_timeout": "30m"}, "container_port": 18250}
```

How long the endpoint skips a peer that did not answer (30 s) is not a setting.

## Several Registries

`registry` is one directory (`"registry": "/home/me/src/local-ai-registry/registry"`, a Registry named `registry`), or
a list that merges several, in order:

```json
{"registry": [
  {"name": "mine", "path": "/home/me/src/my-registry/registry", "role": "own"},
  {"name": "sybil", "path": "/home/me/src/local-ai-registry/registry"}
]}
```

- `name` is what a recipe's `source` says in `vesta models`, the web UI and `vesta fit`, and what `publish --to` takes: lower-case
  letters, digits, `.`, `_` and `-`, not `cookbook`, each once. `path` is required.
- `role` is `upstream` (unset) for a catalog someone else keeps, or `own` for one that is yours. Only `images.allow`
  and `publish` tell them apart: an `upstream` Registry's recipes are third-party, so their container images must match
  `images.allow`, and `vesta publish` sends a recipe to it by fork and pull request. An `own` Registry's recipes are
  trusted like the Cookbook's, and `vesta publish` pushes a branch to its own repository and opens the pull request
  there, with no fork.
- Precedence is the order: the Cookbook first, then the Registries top to bottom. The first that has a card, launch,
  profile or recipe id keeps it (a launch replaces a profile of the same id, as it does between the Cookbook and one
  Registry), and a model's `models.json` entry merges field by field with the earlier fields winning. Aliases, Pools,
  Plans, Pace, dialects and roles still come from the Cookbook alone.
- `vesta prove` runs the lab of the first Registry whose clone has a `lab/lab.py` beside its `registry/` directory.
  `vesta serve` reloads and falls back to the last good commits for every directory, and a refusal lists each directory's commit by name.

## Pace (`pace.json`)

In the Cookbook's `vesta/pace.json`; every Host of the Fleet should read the same file. `vesta cookbook check` rejects
a value outside its range, and a running vesta ignores a file with one, keeping the defaults, and logs why.

| Key | Default | Range | What it sets |
| --- | --- | --- | --- |
| `margin` | `10` | 0 to 50 | points either side of the share of the window passed that count as on Pace |
| `stale_after` | `"10m"` | over 0 | a reading older than this moves nothing |
| `ceiling` | `0.95` | 0.5 to 1 | used share at which a ceiling window takes the Plan's models out |
| `reserve` | `0.1` | 0 to 0.5 | share of the quota kept for the main session, outside the Surplus |
| `reserve_release` | `"24h"` | over 0 | the reserve counts as Surplus this close to the reset |

```json
{"margin": 15, "reserve": 0.05}
```
