---
name: vesta
description: Drive the vesta CLI, the control plane for local AI models on the user's own GPU Hosts. Use it when a task is about installing Vesta on a machine, what model is running or holding the GPU, starting, stopping or installing a model, whether a model fits a Host, why a start failed, a Fleet of Hosts, or whether a coding agent is configured to call the local endpoint.
---

# Driving vesta

`vesta` is the command line of Vesta: one `vesta serve` daemon per Host runs inference engines on the Host's GPUs
(Deployments), serves an OpenAI- and Anthropic-compatible endpoint on port 7700, and keeps the record of what ran and how
fast. A Fleet is Hosts registered with each other; any Host's endpoint serves every Host's models. Most commands talk to
the local daemon through a unix socket. Docs: https://getvesta.app/docs/ (as Markdown: https://getvesta.app/docs/llms.txt).

**Installing Vesta** or setting up a new Host is a procedure of its own: follow
https://getvesta.app/docs/start/install-with-an-agent.md step by step (what to ask the user, `vesta init --yes`, the
checks, the fixes). The rules below are for a Host that already runs.

## Ground rules

1. **Look before you change.** `vesta metrics`, `vesta ps`, `vesta models`, `vesta fit`, `vesta host ls`, `vesta keep`,
   `vesta plans`, `vesta pools` (and `pools explain`, a dry run), `vesta roles` and the `check` commands only read. Run them freely.
2. **The GPU is shared.** `vesta up MODEL` stops whatever holds the card to make room; `vesta down` and `vesta free`
   stop Deployments other people or agents may be using right now. Start, stop or free only when the task asks for it,
   after `vesta ps` shows what would be stopped. Never run `vesta free` unless asked: it holds the cards, and every
   client gets a 409 until `vesta free --release`.
3. **Never touch the service.** Do not restart, stop or reinstall `vesta.service`, `berthd` or an engine by hand, and
   do not run `vesta berth install` unless the task is exactly that.
4. **Harness config is Vesta's output.** Change what a Harness sees with `vesta clients sync`, never by editing the
   provider section Vesta wrote. Check with `vesta clients check`.
5. **Keys are secrets.** Never print the contents of `~/.config/vesta/keys/*.key`, of a pairing URL or of an engine key.
   `vesta clients add` prints the new Client's token once (`--json` has it as `token`): keep it out of logs and replies.
6. **Only the commands `vesta help` lists exist.** Run `vesta help COMMAND` when unsure. No command prints engine logs:
   the log path of a failed Deployment is in `vesta ps`; read the file.

## Conventions every command follows

- `--json` can stand anywhere on the line and prints one JSON document. It is refused by `serve`, `berth`, `init`,
  `service`, `registry`, `guard`, `peer` and `audition run`. Parse JSON, not the text tables.
- `--host NAME` can stand anywhere and runs the command on another Fleet Host through this Host's daemon, with no ssh. It
  works for `up`, `down`, `ps`, `fit`, `free`, `keep`, `install` and `metrics`; other commands refuse it with exit 2.
  `vesta models` already lists every Host.
- Exit status: `0` success; `1` the command ran and failed, or a check found errors (`doctor`, `cookbook check`,
  `clients check`) or `prove` failed a gate; `2` a command-line mistake (the message names the usage of that command only).
- Errors go to stderr, one reason and then the next step as a command to run. Follow that step rather than guessing.
- `no vesta serve answers on .../control.sock` means the daemon is down; the CLI cannot start it. The error names the next step: `vesta service install` the first time (without systemd, `vesta serve` started by hand), else `vesta service status` and `vesta doctor`. Tell the user; do not install a service unasked.
- Commands that follow a long operation (`up`, `install`) wait; Ctrl-C stops waiting, not the load. Set a generous
  timeout (a cold start can take minutes: `ready_timeout` defaults to 15 minutes).
- Model names: `up`, `fit`, `install`, `prove` and `publish` take an **alias** (`inkling`) or a full **recipe id**
  (`rtx-5090-32gb/inkling-2-mini.basalt.256k`). `vesta models` lists both columns. An unknown name gets a "did you mean".

## Orient first

```sh
vesta metrics --json           # one document: running Deployment, VRAM sample, claims, hold, aliases, speeds, Plans
vesta ps --json                # the list of Deployments: name, recipe, alias, state, url, cause, detail, log
vesta models --here --json     # recipes this Host can run: aliases, recipe, card, host, installed, running
vesta host ls                  # the Fleet: each Host's version and whether it answers
```

`vesta ps --json` prints only the list of Deployments. The Host-level warnings that the text output adds under it (cards
that fell off the bus, a refused Cookbook commit, units stopped for a model, Keeps) are in `vesta metrics --json` as
`gpu_lost`, `gpu_unusable`, `catalog_error`, `held` and `claims`; units stopped for a model and Keeps are in `vesta ps` text only.

Deployment `state` is `starting`, `ready`, `drained`, `stopped` or `failed`. For a `failed` one, `detail` is the engine's
line and `log` the file to read. `cause` says why it is in that state (`cli`, `switch`, `oom`, `timeout`, `gpu-lost`,
`gpu-unusable`, `berth`, `claim-ended`, `restore`, `orphan`, `start`, `stop`, and with a value after a colon `claim:RULE`, `exit:CODE`
and `client:NAME`).

## Tasks

| Task | Commands |
| --- | --- |
| What is running, and where? | `vesta ps --json`, `vesta metrics --json`, `vesta ps --host NAME` |
| Will it fit? | `vesta fit MODEL` (`fits:` yes, no or unknown; source is measured, registry or estimate; exit 0 either way) |
| Make a recipe startable | `vesta install MODEL` (fetches weights, builds or pulls the engine; follows the log) |
| Start a model | `vesta up MODEL` (waits until ready; prints the URL and the served name) |
| Start despite a RAM or disk refusal | `vesta up --force MODEL`, only for a refusal you know is too cautious |
| Stop one or all | `vesta down MODEL` / `vesta down` |
| Give the GPU to a game | `vesta free`, later `vesta free --release` (only when asked) |
| Protect a non-Vesta unit using the card | `vesta keep UNIT --for 4h --note "why"`, release with `vesta keep --release UNIT` |
| Which models can the Fleet run? | `vesta models [PATTERN]` |
| Is the Host sane? | `vesta doctor` (grouped: blocking, good to fix, ok; exit 1 only when something blocks; `--deep` also runs a GPU container), `vesta cookbook check` (exit 1 on any error) |
| Are Harnesses wired to Vesta? | `vesta clients check`, then `vesta clients sync` to repair |
| New API consumer | `vesta clients add NAME --harness other` (key in `~/.config/vesta/keys/NAME.key`) |
| Pair a browser | `vesta ui pair NAME` (a URL and QR code, valid once, for 10 minutes) |
| Pool, Plan, Role questions | `vesta pools --since 7d`, `vesta plans`, `vesta roles` |
| Where would a request go, and why? | `vesta pools explain POOL --prompt-tokens 150000 --tools --harness omp --role plan` (a dry run: starts nothing; `--loaded`, `--card-taken` and the other what-if flags change the state it reads) |
| Add a Host to the Fleet | `vesta host add SSH-TARGET` (from an existing Host; needs ssh keys and an address the other Hosts can reach in `listen`, such as a LAN or Tailscale address) |

## When a start fails

`vesta up` fails with the reason and the next step. The kinds, and what to do:

| Reason (HTTP 409 unless noted) | What it means | Do |
| --- | --- | --- |
| `not installed` | weights, native engine or image missing on this Host | `vesta install MODEL` |
| `no-room` | not enough RAM or disk | free RAM or disk; `--force` only if the need is overstated |
| `card-contested` | something else holds the card's memory | stop it, or `--force`; a unit listed in `yield` is stopped for you |
| `no-gpu-sample` | the card's memory cannot be read (no GPU, or its driver does not answer) | `vesta doctor` names the cause; `--force` tries anyway |
| `unmeasured` | a Group member has no peak measured on this Host, so it cannot share the card | run it alone once (`vesta down`, `vesta up MODEL`, one request), or `--force` to start it alone |
| `oom` | the engine ran out of GPU memory | stop what shares the card, then retry or `--force` |
| `held` | `vesta free` holds the cards | `vesta free --release`, if the user wants that |
| `kept` | a Keep protects a unit | `vesta keep --release UNIT`, if the user agrees |
| `gpu-lost` (503) | a card fell off the PCIe bus | needs a Host reboot; tell the user |
| `gpu-unusable` (503) | `nvidia-smi` cannot start NVML (driver/library version mismatch, driver not loaded) | reboot the Host or reload the nvidia module; tell the user |
| `timeout` | the engine did not load in time | read the log in `vesta ps`; raise `timings.ready_timeout` in host.json (restart needed) |
| `retry` / `stuck` | the Deployment ended, or would not stop | run the command again |

Two clients asking for different models take turns on one card; a switch waits for requests using the current model
(at most 10 minutes). A slow answer is usually that, not a hang.

## Calling the models

Any OpenAI or Anthropic client can use a Host's endpoint: base URL `http://HOST:7700/v1` (`http://127.0.0.1:7700/v1`
locally), key as `Authorization: Bearer KEY` or `x-api-key: KEY`. Use a Client's own key from
`~/.config/vesta/keys/NAME.key`; make one with `vesta clients add`. `GET /v1/models` lists what the Host serves (aliases
and Pools). The endpoint starts the model a request names and forwards it to the Host that runs it. A 409 with
`x-should-retry: false` is a refusal from the same list as above, not a transient error: do not retry in a loop.

## The control socket, when the CLI has no verb

`~/.local/state/vesta/control.sock` answers the same routes the CLI uses, as JSON, to the owner only:

```sh
curl -s --unix-socket ~/.local/state/vesta/control.sock 'http://vesta/ps?warnings=1'
curl -s --unix-socket ~/.local/state/vesta/control.sock 'http://vesta/metrics?since=7d'
```

Prefer the CLI; use the socket for a field a command does not print. The routes are listed at
https://getvesta.app/docs/reference/control-api/. A route that changes state (`POST /up`, `/down`, `/free`) falls under
rule 2 above.
