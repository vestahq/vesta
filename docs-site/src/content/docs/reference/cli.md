---
title: "CLI reference"
description: "Every vesta command, its flags, what it prints, its --json shape and its exit status."
sidebar:
  order: 1
---

`vesta` is one Go binary. `vesta serve` is the daemon; every other command is a client of it, except where a command
says it runs without the daemon. `vesta` with no arguments prints a short getting-started page (six commands, in the
order of a first run, from `vesta init` to `vesta connect`); `vesta help` lists the commands by group, `vesta help COMMAND` (or `COMMAND --help`) prints a
command's usage and each flag with its unit and default.

This page is checked against the commands the binary registers: a command or flag missing here fails
`go test ./cmd/vesta`.

## Global behavior

### `--json`

`--json` can stand anywhere on the command line and prints one JSON document instead of text. Times are cut to the
whole second. A command that does not honor it exits 2: `serve`, `berth`, `init`, `service`, `registry`, `guard`, `peer` and `audition run`.

### `--host NAME`

`--host NAME` (or `--host=NAME`) can stand anywhere and runs the command on that Fleet Host: this Host's daemon sends the
call to NAME's endpoint with its key for NAME, so nothing needs ssh. It works for `up`, `down`, `ps`, `fit`, `free`,
`keep`, `install` and `metrics`; every other command exits 2. A Host that does not answer, runs an older `vesta` or
refuses the key is named in the error. `up` and `install` keep waiting and following through it. `models` is Fleet-wide
already: `vesta models vicuna` lists one Host's rows.

With `--host`, the commands an error tells you to run carry it too (`vesta install --host vicuna X`).

### Exit status

| Status | Meaning |
| --- | --- |
| `0` | success, including `vesta fit` answering `fits: no` |
| `1` | the command ran and failed; a check command found errors (`doctor`, `cookbook check`, `clients check`); `prove` failed a gate |
| `2` | a mistake on the command line: the reason, then the usage and flags of that command only, on stderr |

Errors go to stderr: the reason first, then the next step as a command to run. A command that needs the daemon and
finds none says `no vesta serve answers on …/control.sock` and names the next step: `vesta service install` the first time (on a machine without systemd, `vesta serve` started by hand), else `vesta service status` and `vesta doctor`. A daemon older than the CLI says which route it lacks:
restart it.

### Names a command takes

`up`, `fit`, `install`, `prove`, `publish` and `cookbook render` take an **alias** (`inkling`) or a full **recipe id**
(`rtx-5090-32gb/inkling-2-mini.basalt.256k`); the ALIASES and RECIPE columns of `vesta models` list them. A name nothing
matches gets a "did you mean" with at most three of this Host's names, and a recipe on a card this Host lacks names the
Hosts that have it.

### Check commands

`cookbook check` and `clients check` print one line per finding, `ok|warn|error CHECK: message`, and end with
`N ok, N warn, N error`. They exit 1 on any error. With `--json` they print `{ok, findings}` and every finding has
`level` and `message`, plus `check` and, when set, `fix` (`cookbook check`) or `harness`, `client` and `host`
(`clients check`). [`vesta doctor`](#vesta-doctor) groups its findings by what to do about them instead.

## Run models

These commands call the daemon on the local control socket.

### `vesta up`

```
vesta up [--force] [--allow-image] MODEL
```

Starts a recipe or alias on this Host and waits until it is ready: the Host stops what holds the card to make room,
loads the engine and answers once the model is loaded (up to `timings.ready_timeout`, 15 minutes by default).

| Flag | What it does |
| --- | --- |
| `--force` | start even when this Host lacks the RAM or disk the launch needs (`needs` too cautious: swap, a smaller context) |
| `--allow-image` | start a Registry recipe whose container image is not in `images.allow` of `host.json`, this once |

On a terminal it redraws one line every two seconds: the state, the time waited, the Deployment it stops to make room, the
claim holding the cards. Ctrl-C stops waiting, not the load, and says so. Success prints
`ready NAME at URL (served as SERVED)`; `--json` prints the Deployment (see [`vesta ps`](#vesta-ps)). A failed start
prints the engine's own line, its log path and the next step for the cause; the kinds are in the
[control API](/docs/reference/control-api/#the-hint-on-a-refused-start).

### `vesta down`

```
vesta down [MODEL]
```

Stops MODEL, or every Deployment with no argument, and says which it stopped and in what state, or that MODEL was not
running. `--json` prints `{ok, stopped: [{name, alias, state}]}`.

### `vesta ps`

```
vesta ps
```

Lists the Deployments: `NAME STATE ALIAS URL PID CAUSE SERVED`. Under a failed one, `detail:` gives the engine's line
and its log file; a start that has waited for the card longer than `timings.card_wait` (3 minutes) with nothing ahead of
it gets one too. After the table come the Host-level facts: a refused Cookbook commit, cards that fell off the bus
(`gpu-lost`), cards that cannot be used because `nvidia-smi` cannot start NVML (`gpu-unusable`, with the kernel module's
and the libraries' versions), units stopped for a model (`yielded`) and the Keeps in force.

`--json` prints the **list of Deployments only** (`name`, `recipe`, `alias`, `state`, `url`, `served`, `pid`, `since`,
`cause`, `detail`, `log`). `state` is `starting`, `ready`, `drained`, `stopped` or `failed`. The Host-level facts are not
in it; `vesta metrics --json` carries most of them.

### `vesta free`

```
vesta free [--release]
```

Stops every Deployment and holds the cards: until `--release`, every start (a client's request included) is refused with
a 409. It says what it stopped, and that clients get 409 until released. The hold survives a restart of `vesta serve`.

| Flag | What it does |
| --- | --- |
| `--release` | return the cards to Vesta; says so when nothing was held |

`--json` prints `{held, stopped, already_held, released}`. The web UI's "Free the GPU" is the same call.

### `vesta keep`

```
vesta keep [--for DURATION] [--note TEXT] UNIT
vesta keep --release UNIT...
vesta keep
```

Keeps the card for a systemd user unit (on a Mac, a launchd job) that `host.json`'s `yield` lists: Vesta neither stops that unit nor starts a
model, and a start is refused with a 409 naming the unit. A Deployment already serving keeps serving. With no argument it
lists the `yield` units, whether each runs and its Keep. A Keep survives a restart of `vesta serve`.

| Flag | What it does |
| --- | --- |
| `--for DURATION` | end the Keep by itself after this long (`4h`, `90m`); without it, until released |
| `--note TEXT` | one line for whoever is refused, in the error and the web UI |
| `--release` | end the Keep of each UNIT (several allowed); takes no `--for` or `--note` |

Keeping takes exactly one UNIT. `--json` prints `{units: [{unit, active, kept: {unit, at, until, note}}], released}`; after
`--release` with several units it prints the last unit's reply only.

### `vesta fit`

```
vesta fit MODEL
```

Whether MODEL fits this Host: one line with `fits:` (`yes`, `no` or `unknown`), VRAM, RAM and disk
needs and the card, then the source (`measured`, `registry` or `estimate`, in that order of trust) with its detail; a
`registry` source says which of `host.json`'s Registries proved it. An `estimate` counts the weights and, for a GGUF
model, the KV cache of the context the launch gives (`-c`), with its cache types (`-ctk`, `-ctv`). On a Mac, an
estimate over the GPU memory limit, or one that leaves less than `gpu.reserve` of the RAM, is `no` and a start is refused,
since macOS would swap; a proof run on this very card outweighs the limit. `--json` prints `{recipe, card, fits, vram, ram,
disk, source, registry, detail, others}` with sizes in bytes (0 is unknown; `registry` only with that source). It applies the
same checks as every start and exits 0 whatever it answers. While no card can be used (`gpu-unusable`) the answer is `no`
and the detail starts with why. The detail ends with the largest processes outside Vesta that hold card memory now
(`other processes hold the card: gnome-shell 7.4 GiB, sunshine 600.0 MiB`), so a model that does not fit says what to close;
`others` has them as `{pid, name, bytes, kind}`, at most five, and is absent on a Host that cannot say (no NVIDIA card, a Mac).

### `vesta install`

```
vesta install [--force|--cancel] [--source hf|http|peers|torrent] MODEL
```

Makes a recipe ready to start on this Host and follows the install's log: weights fetched into the store, a container
image pulled, a Nix engine built and prepared, or an archive engine downloaded, verified and unpacked. Until it has run, the recipe does not start. A Host installs one launch at
a time.

| Flag | What it does |
| --- | --- |
| `--force` | install again what is installed |
| `--cancel` | stop the install that is running (not with `--force`) |
| `--source NAME` | fetch the weights from that source alone: `hf`, `http`, `peers` or `torrent` (default: the order in `host.json`'s `sources`, the hub first); a source other than the hub needs the revision in the Cookbook's weights lock, see [`vesta cookbook lock`](#vesta-cookbook) |

Ctrl-C stops following, not the install. An installed recipe says so and tells you the `--force` command. With `--json`
the log is not printed; the command prints the final status `{recipe, launch, out, phase, error, already, started}`
(`phase` is `fetching`, `pulling`, `building`, `preparing`, `done`, `failed` or `none`). See
[Install a recipe](/docs/guides/run-models/#install-a-recipe).

### `vesta models`

```
vesta models [--here] [PATTERN]
```

The recipes of the Fleet, one row per Host: ALIASES, RECIPE, CARD, HOST, whether it is installed and whether it runs.

| Flag | What it does |
| --- | --- |
| `--here` | list only the recipes of this Host |

PATTERN keeps the rows whose alias, recipe, card or Host contains it. It takes no `--host`. `--json` prints rows
`{aliases, recipe, card, host, installed, running, note}` with `installed` `yes`, `no` or `unknown`.

## Observe

### `vesta metrics`

```
vesta metrics [--since 24h]
```

The Host's state in one document: the Deployment running on the card, the latest hardware sample (VRAM, load, power,
temperature, RAM), cards that fell off the bus or cannot be used, claims and the free-hold, the aliases the Cookbook serves, the measured
speed of every recipe over the window and each Plan's state. Use it for "how is the Host doing" questions instead of
scraping several routes. On a Host with an NVIDIA card it also lists, under `VRAM held outside Vesta`, the processes
that hold card memory but are not a Deployment's engine, largest first, with what each does on the card (`compute` or
`graphics`: a desktop shell is graphics) and its PID; processes beyond the eighth are summed as `N more`. A Host that cannot
say (no NVIDIA card, a Mac) prints no such list.

| Flag | What it does |
| --- | --- |
| `--since WINDOW` | speeds over the last WINDOW: days as `7d` or a duration as `12h` (default `24h`) |

`--json` prints the document of [`GET /metrics`](/docs/reference/control-api/#get-metrics). It reads another Host's with
`--host NAME`.

### `vesta plans`

```
vesta plans
```

Each Plan's quota window (used, share of the window passed, Pace in points, the reset, which Host read it and when), its
ceiling, and what that does to its models; then the Hosts whose readings could not be read and the peers that did not
answer. Read-only. `--json` prints the reply of `GET /plans?fleet=1`. See
[Plans](/docs/guides/plans-and-roles/#plans).

### `vesta pools`

```
vesta pools [--since 30d]
vesta pools explain MODEL [--prompt-tokens N] [--reply-tokens N] [--images N] [--tools] [--effort LEVEL]
                          [--harness H] [--role R] [--client NAME] [--pool-file FILE] [--local] [--fresh]
                          [--card-taken] [--loaded M,...] [--unloaded M,...] [--host-down M,...]
                          [--over-pace M,...] [--group-partner-loaded M,...]
```

Each Pool across the Fleet over the window: its members in order with the Host that serves each, their speed, how many of
the Pool's requests each answered and why, loads, per member the steps Harnesses made on it with their overrides,
cancels, retries and errors, per Role the share of its last 7 days' steps that Vesta chose and the owner kept, the
switches the Pool would have avoided per client, per member its Exam status for each Role an Exam covers, for a Pool
with the step Strategy its evidence per member and class and what it rerouted, whether it follows its own order over the
loaded member or goes to one loaded on any Host, advice (an Exam's too: a candidate to
add, a member below its bar, a cheaper order; the order saved Auditions favour), and the peers it could not reach.

| Flag | What it does |
| --- | --- |
| `--since WINDOW` | report the last WINDOW: days as `7d` or a duration as `12h` (default `30d`) |

`--json` prints the reply of `GET /pools?fleet=1`. See [Pools](/docs/guides/pools/).

| Subcommand | What it does |
| --- | --- |
| `explain MODEL` | the dry run of a request: where a request of the given shape would go now, and every check behind it. Asks [`POST /pools/explain`](/docs/reference/control-api/#post-poolsexplain); starts, stops and loads nothing |

`explain` takes MODEL, a Pool, an Alias or a recipe, before or after its flags. It prints the request as the decision read it,
the **answer** (the member the endpoint would send it to, the Host, why, whether it is forwarded to a peer and whether it
would load, then each fallback in order), the Role's **choice** when `--role` is given, and then each member in the Pool's
order with its standing (`winner`, `next`, `standby`, `dropped by CHECK`, or `kept` for a Provider member its Plan keeps) and
every check made of it: the verdict (`pass`, `fail`, `prefer`, `info` or `unknown`), the Strategy and the reason. A check
a peer answered says so. A request the Pool would refuse still prints: the answer says the status and text a real
request would get. `--json` prints the reply of `POST /pools/explain`.

| `explain` flag | What it does |
| --- | --- |
| `--prompt-tokens N` | the request's prompt size in tokens, as the decision reads it (a real request estimates it high from its characters) |
| `--reply-tokens N` | the reply the request leaves room for, in tokens |
| `--images N` | the request carries N images |
| `--tools` | the request offers tools |
| `--effort LEVEL` | the reasoning level it asks for; no rule reads it yet, and the output says so |
| `--harness H` | the Harness that asks (`omp`, `claude-code`, `codex`...) |
| `--role R` | the Role of that Harness; the output also gives the Role's choice, which may be a Provider model through a Plan. Needs `--harness` or `--client` |
| `--client NAME` | ask as a known Client: its Harness is used |
| `--pool-file FILE` | decide over the Pool in FILE (the JSON of one entry of `vesta/pools.json`: a list of members, or an object with `members` and `strategies`) in place of the Cookbook's entry for MODEL; nothing is saved |
| `--local` | read this Host alone: no peer is asked |
| `--fresh` | ask the peers again now. By default it reads what a real request would: what runs on a peer up to 5 s old, its lost cards up to 10 s |
| `--card-taken` | what if a game or another app held this Host's card: no member that is not loaded fits it |
| `--loaded M,...` | what if these members held their Host's card, ready (names comma separated or repeated) |
| `--unloaded M,...` | what if these members did not |
| `--host-down M,...` | what if the Host that serves these members could not take an engine |
| `--over-pace M,...` | what if the Plan of these Provider members (written `plan:model`) were ahead of Pace |
| `--group-partner-loaded M,...` | what if the rest of the [Group](/docs/guides/groups/) of these members were loaded with them |

A what-if flag changes only what the dry run reads, never the Host. A name that is no member of MODEL is refused.

### `vesta roles`

```
vesta roles
```

Per Harness on this Host, each Role the Cookbook claims: the model it uses now, the one its Pool recommends, the members
dropped on the way and why; for a Role an Exam covers, the status of each Pool member (`passed`, `failed`, `missing`,
`stale` or the `reference`) with its reason, and advice; then warnings (what omp on this Host cannot resolve or has no
approval for). It changes no Harness config. `--json` prints `{roles, warnings, errors, unreachable}`.

## Fleet, Clients and the web UI

### `vesta host`

```
vesta host add SSH-TARGET [--remote-vesta PATH]
vesta host rm NAME [--remote-vesta PATH]
vesta host ls
vesta host check [--deep]
```

| Subcommand | What it does |
| --- | --- |
| `add SSH-TARGET` | registers the Host at SSH-TARGET with both sides over SSH (key login, no prompt). Both Hosts need `vesta serve` running and an address the other can reach in `listen` (a LAN or Tailscale address). Nothing is kept unless the whole exchange finishes; the error says what state each side is in. Run again to repair keys |
| `rm NAME` | removes NAME from the Fleet on both sides; warns when the other side may still list this Host |
| `ls` | lists the other Hosts, probed at once (a peer that does not answer within 1 s is down): cards, URL, version (marked when it differs from this Host's), whether it answers and why not (`timeout`, `refused`, a refused key, an older vesta); a peer that answers but whose cards cannot take an engine shows `gpu-lost` or `gpu-unusable` there, and the line under the table says why |
| `check [--deep]` | the older name of [`vesta doctor`](#vesta-doctor): the same checks, output and `--deep` flag |

`--remote-vesta PATH` says where `vesta` is on the other Host (default `~/.local/bin/vesta`). `add` and `rm` need ssh
keys; `ls` and `check` do not. `add --json` prints the peer as registered, `{name, ssh, url, cards, warning}`, `rm --json` prints `{removed, warning}`,
`ls --json` the rows `{name, ssh, url, cards, state, version, reason, answers_as, down}`, `down` being `gpu-lost: …` or `gpu-unusable: …` when the peer's cards cannot take an engine. `vesta serve` runs the file checks of `doctor` at
start and logs the warnings and errors; it starts anyway. See [Join a Fleet](/docs/guides/join-a-fleet/).

### `vesta clients`

```
vesta clients add NAME --harness omp|claude-code|opencode|pi|codex|hermes|other
vesta clients rm NAME
vesta clients sync
vesta clients check
```

| Subcommand | What it does |
| --- | --- |
| `add NAME --harness H` | registers a Client and its key, written to `~/.config/vesta/keys/NAME.key`; prints the token once (and `--json` has it as `token`). `other` gets a key only. `web` Clients are made by `ui pair`, `peer` ones by `host add`; `add` refuses both |
| `rm NAME` | removes the Client; its key stops working at once. Harness files that still name its key are listed (`named_in`); they are not rewritten. A `web` Client (a paired browser) is removed on every peer of the Fleet too, and the command lists each peer that had it and each it could not ask, with the command to run there (`--json` has them as `peers`, `{host, removed, error}` each); a Client of any other Harness is removed on this Host only |
| `sync` | writes each Harness's config (omp, Claude Code, OpenCode, Pi, Codex, Hermes) |
| `check` | reports where the configs differ and whether the default alias and each Harness's Vesta model is served; findings are grouped by Client |

`add` flags: `--harness HARNESS` (required). See [Connect a Harness](/docs/start/connect-a-harness/).

### `vesta connect`

```
vesta connect [HARNESS...|--all] [--test] [--force]
```

Connects coding tools to this Host in one step: for each Harness it registers its Client when it has none (named after
the Harness, or the one it already has), writes every Harness config (`clients sync`), checks them (`clients check`) and
prints the command that starts the Harness with Vesta. HARNESS is `omp`, `claude-code` (or `claude`), `opencode`, `pi`,
`codex`, `hermes` or `other`. Without names it takes the Harnesses found on `PATH`.

| Start line | Harness |
| --- | --- |
| `omp --model vesta/ALIAS` | omp |
| `claude --settings ~/.config/vesta/claude-code.settings.json` | Claude Code |
| `opencode --model vesta/ALIAS` | OpenCode |
| `pi --model vesta/ALIAS` | Pi |
| `codex --profile vesta` | Codex |
| `hermes`, then `/model custom:vesta:ALIAS` | Hermes Agent |

ALIAS is the Cookbook's default alias, else its first. Flags: `--all` connects all six; `--test` sends one request to
ALIAS with each connected Harness's own key and prints the answer (a model that only thought shows its reasoning), which starts the model when it is not running;
`--force` writes the config of a Harness that is not on `PATH`, which is otherwise skipped with its install link.
`connect other` makes a key-only Client named `other` and prints the base URL, the key file and a `curl` that uses it.

It needs one alias: without one it fails and names `vesta try` and `vesta alias add`, and changes nothing. It exits 1
when a Harness's check has an error, when a `--test` request does not answer, or when no Harness is found. `--json`
prints a list of `{harness, status, client, added, start, then, install, base_url, key_path, curl, findings, test}`,
`status` being `connected`, `skipped` or `failed`. See [Connect a Harness](/docs/start/connect-a-harness/).

### `vesta alias`

```
vesta alias add [NAME] RECIPE
vesta alias rm NAME
vesta alias ls
```

Keeps the Cookbook's `vesta/aliases.json`. It runs without the daemon.

| Subcommand | What it does |
| --- | --- |
| `add [NAME] RECIPE` | makes NAME mean RECIPE (a recipe id, or a name that resolves on this Host's cards). The file is written atomically and, when the Cookbook is a git repo, that file is committed (never pushed), so a Host following the Cookbook reloads it. NAME defaults to the recipe's model name when no other alias has it; an existing NAME is never rebound, `rm` it first. The first alias also sets `vesta/default.json`. A recipe that could not be offered (no launch, an unknown dialect) is refused. `--json` prints `{alias, recipe, default, changed, files, committed, note}` |
| `rm NAME` | removes the alias; when it was the default, `default.json` is emptied; an alias a Pool lists is refused |
| `ls` | lists the aliases with their recipe, marking the default; `--json` prints `[{alias, recipe, default, card, model}]` |

A launch with no entry in `dialects.json` runs: see [Cookbook files](/docs/reference/cookbook-files/).

### `vesta suggest`

```
vesta suggest [--n N] [--max-download SIZE] [--all]
```

Lists the recipes to try first on this Host. It reads host.json, the Cookbook and the Registry and runs without the daemon.
A recipe qualifies when this Host can install it (a container image with Docker, an archive, a Nix package with Nix; a
pip or shell install is not), it fits its card with 15 % of the memory kept free and 5 GiB of disk beyond the download,
a proof for this card passed the `chat` and `tools` gates at 20 tok/s or more, and it downloads at most `--max-download`.
What it takes of the card is its weights and the KV cache of its context, plus 10 %; the KV cache is read from the header
of a GGUF model (from Hugging Face before it is downloaded). A recipe whose size cannot be read is listed with that
reason, after the reasons that would rule it out anyway. On a Mac, a recipe proven on the same chip with less memory
counts as proven, and its speed says on which card. They are ordered by Artificial Analysis index, then size, one recipe
per model. The Cookbook's `vesta/starter.json`, a list of model names, puts those models first. When nothing qualifies,
a recipe of the Cookbook with no proof at all that passes the other gates is listed as `unproven` (the Apple starter
`vesta init` writes on a Mac).

| Flag | Meaning |
| --- | --- |
| `--n N` | list at most N recipes (default 3) |
| `--max-download SIZE` | skip recipes that download more than SIZE (default `8GiB`) |
| `--all` | also list the recipes that did not qualify, with the reason |

With no candidate it says why and names the closest recipe. `--json` prints `{card, picks, rejected, why, closest}`.

### `vesta try`

```
vesta try [RECIPE]
```

Installs RECIPE (default: the first `vesta suggest` gives), makes an alias for it, starts it, sends one request through
the endpoint as the Client `try` and prints the answer and its speed. It needs the daemon. `--json` prints
`{recipe, alias, answer, tokens, seconds, tps}`.

### `vesta ui pair`

```
vesta ui pair NAME
```

Prints a pairing URL (one per reachable listen address, a tailnet or LAN address before a loopback one) and a QR code for
a browser. When `listen` holds no address another device reaches, it says so and names the `ssh -L` tunnel. Open the URL
within 10 minutes; the code works once. The device then holds a `web` Client cookie, valid for a year. Pairing the same name replaces its
cookie; `vesta clients rm NAME` revokes it within about 2 seconds, on every Host of the Fleet. A browser that is not paired
shows this command, with a free name, on its page; opened on the Host itself the page can also pair it without the
command. A browser paired with one Host is handed to the others from the page, without the command. `--json` prints
`{name, urls, expires, loopback_only}`. See [Web UI](/docs/guides/web-ui/).

### `vesta peer`

```
vesta peer join | peer leave --name NAME
```

The other half of `host add` and `host rm`, run on the peer over SSH. Not for use by hand; it refuses `--json`.

## Cookbook, proofs and Auditions

### `vesta cookbook`

```
vesta cookbook init [DIR]
vesta cookbook check
vesta cookbook render NAME
vesta cookbook pin ID
vesta cookbook lock [--all|MODEL]
```

These run without the daemon; all but `init` work on the Cookbook and Registry named in `host.json`.

| Subcommand | What it does |
| --- | --- |
| `init [DIR]` | creates your own Cookbook in DIR (default: the current directory; created when missing, refused when it holds anything): a git repo in the Registry's layout (`cards/`, `engines/`, `launches/`, `recipes/`, `vesta/aliases.json`), a README that says what goes in it and a first commit (a note says so when git has no identity to commit as). It sets `cookbook` in `host.json` when that file exists without one; with no file, or one that names a Cookbook, it prints the line to put there. It needs no network. `--json` prints `{dir, files, committed, host, line, note}`; `host` is `set` or `unchanged`. See [ADR 0016](/docs/adr/0016-registry-is-shared-cookbook-is-yours/) |
| `check` | loads and merges the Cookbook and Registry and reports every problem with the Cookbook's own recipes, with a Pool or a [Group](/docs/guides/groups/) (an unknown member, a member in two Groups), and every Nix launch whose package no longer builds the store path it pins; warnings for the Cookbook's pins the weights lock lacks, for a launch whose reasoning effort is not translated (no `dialects.json` entry and no built-in default) and for what omp on this Host cannot resolve. `--json` prints `{ok, recipes, findings}` |
| `render NAME` | prints, as JSON, the launch a recipe runs (its engine profile rendered with its settings, or its frozen launch). NAME resolves on any card in the Catalog, not only this Host's |
| `lock [--all\|MODEL]` | writes the Cookbook's weights lock, `vesta/weights.lock.json`: for each pin of MODEL's recipe (an adapter's included), or of every recipe of the Cookbook with `--all`, every file of the pinned revision with its sha256 as the hub lists it (so the hub must answer), and the torrents that the public catalogs list for it whose file hashes agree. A locked pin keeps its files and has its torrents looked up again. It does not commit: commit the lock with the Cookbook. `--json` prints one result per pin `{pin, files, sources, notes, error, changed}`; exits 1 when a pin could not be locked. See [ADR 0015](/docs/adr/0015-weights-come-from-more-than-the-hub/) |
| `pin ID` | prints the full pin of an engine profile or launch, the hex a recipe's `engine` names after `@`. For a Nix launch of the Cookbook it first evaluates the package and **writes** a changed store path into the launch's `install` |

`render` always prints JSON. See [Cookbook files](/docs/reference/cookbook-files/).

### `vesta prove`

```
vesta prove [--keep-running] MODEL
```

Proves a recipe on this Host with the Registry's lab: the Deployment starts as `up` starts it, the lab's gates (load,
chat, reasoning, tools, context, speed) run against it, and it stops again.

| Flag | What it does |
| --- | --- |
| `--keep-running` | leave the Deployment up after the gates |

The peak card memory the run reached becomes a `measured` event that `fit` reads; a passing proof goes first in the
Cookbook recipe's `proof` list, committed and pushed; the lab's run record is kept in `~/.local/share/vesta/proofs`. It
prints the verdict, decode and prefill speed and the peak, and **exits 1 when a gate fails**. It runs for minutes and
needs `python3` and the whole Registry clone (its `lab/`); only `prove` does, and without either it fails before loading
anything, naming both. `--json` prints `{recipe, deployment, passed, gates, failed, tps, prefill,
served, peak_vram, evidence, path, commit, push_error, note, running}`.

### `vesta publish`

```
vesta publish [--dry-run] [--to NAME] MODEL
```

Sends a proved Cookbook recipe (a Draft `prove` passed counts) to the Registry ([ADR 0001](/docs/adr/0001-registry-format-personal-tool/)):
in a scratch worktree of the Registry clone its launch becomes a frozen launch of the Registry's format, `lab.py check`
must accept it, then it is pushed to your fork (`gh repo fork`, reused when it exists) and a pull request opens on the
Registry. A launch that runs only here is refused with the reason (an engine installed from a file or Nix, an image in
this Host's own registry, a path in your home, a LoRA adapter). It runs here, not in the daemon, and needs your `gh`
sign-in.

| Flag | What it does |
| --- | --- |
| `--dry-run` | check with `lab.py check`, without forking, pushing or opening the pull request |
| `--to NAME` | the Registry of `host.json`'s `registry` list to send it to, by its `name`; needed when the list has more than one. One with `"role": "own"` gets a branch of its own repository and the pull request opens there, with no fork |

### `vesta exam`

```
vesta exam build --repo PATH [--repo PATH...] [--name main] [--since 90d] [--n 20] [--build CMD] [--test CMD]
                 [--timeout 600] [--replace]
vesta exam probe --candidate MODEL [--client exam] [--url URL] [--timeout 120]
vesta exam attempt --candidate MODEL [--exam main] [--exercise ID...] [--attempts 3] [--mode both] [--wall 1200]
                   [--turns 60] [--network] [--client exam] [--url URL] [--omp omp]
vesta exam grade [--exam main] [--attempts FILE] [--judge MODEL] [--confirm-quota] [--force] [--check-timeout 600]
                 [--judge-timeout 600] [--seed N]
vesta exam report --role ROLE --candidate MODEL --attempts FILE --grades FILE [--exam main] [--probe FILE]
                  [--reference MODEL] [--harness VERSION] [--remote] [--save]
vesta exam reports [EXAM]
vesta exam calibrate [--exam main] [--since 7d] [--pass 0.5] [--min-steps 20] [--kept 0.6]
vesta exam propose [--exam main] [--since 7d]
vesta exam add EXAM (--commit COMMIT | --pr N | --session ID | --base COMMIT --task TEXT) [--repo PATH]
               [--reference COMMIT] [--task TEXT] [--check COMMAND] [--build COMMAND] [--setup COMMAND] [--kind KIND] [--timeout 600]
vesta exam rm EXAM ID...
vesta exam ls [EXAM]
```

Exams decide whether a model may join a Role's Pool by whole tasks rather than single steps. So far the builder, the
Probe, the Attempt runner, the grader and your own Exercises exist. `build`, `add`, `rm`, `ls` and `grade` run locally, not through the daemon, and read and write the
Cookbook; `probe` and `attempt` call the Host's endpoint.

| Subcommand | What it does |
| --- | --- |
| `build` | mines the merges of each repo, keeps those that pass the size, goal and kind filters, verifies each in a throwaway clone and writes the Exam to the Cookbook as `vesta/exams/<name>/`, committed when the Cookbook is a git repository |
| `probe` | asks a model 20 scripted single turns with tools through the endpoint and reports tool-call accuracy and silent stops; exits 1 below the floor (90 % right, no silent stop), so no Exercise should run |
| `attempt` | runs the Attempts of an Exam's Exercises through omp headless, in a clean shallow clone each, with wall and turn caps, in strict and forgiving mode; prints how each ended and, with `--json`, the diff it left. It does not grade |
| `grade` | grades the Attempts `attempt --json` wrote: by running each Exercise's check in a clean clone with the merge's tests, or by a judge of another family (`accept`, `partial`, `fail`); lists the disagreements, the ungraded Attempts and 3 random judge-graded ones for a human |
| `calibrate` | sets each saved Exam report beside the share of Steps the owner kept of its candidate over `--since` (through the daemon): `contested` when the report passed (the Role's bar when its reference's report is saved, else `--pass` and a passed Probe) but a member with `--min-steps` Steps had under `--kept` of them kept, with the Exercises to look at first and the re-run commands |
| `propose` | lists the omp sessions that struggled in a repo of the Exam over `--since` (through the daemon), and whether `vesta exam add --session` can make an Exercise of each now; adds nothing |
| `add` | adds one Exercise you choose to an Exam, from a commit, a merged pull request, an omp session or a task you write; verifies it like `build` does, prints what it verified, and saves the Exam as its next version (a new Exam starts at version 1), committed when the Cookbook is a git repository |
| `rm` | takes Exercises out of an Exam, which becomes its next version; an Exam keeps at least one |
| `ls` | lists the Exams of the Cookbook with their version, hash and Exercise counts, or with an Exam's name the Exercises of that Exam; an Exercise file edited after the freeze is an error |

An Exercise is test-graded when its check fails at the parent with the merge's tests applied and passes at the merge,
and judge-graded otherwise. A second `build` of the same set changes nothing; another set under the same name is refused
unless `--replace`, which makes the next version.

`build` flags: `--repo PATH` (required, repeatable), `--name NAME` (`main`), `--since AGE` (`90d`; a number of days or a Go
duration), `--n EXERCISES` (20), `--build COMMAND` (must pass at each parent; default `go build ./...` for a Go module),
`--test COMMAND` (the check; `{files}` stands for the merge's test files; default `go test` of the merge's test packages for a Go module, else the Exercise is
judge-graded), `--timeout SECONDS` (600), `--replace`.

`grade` flags: `--exam NAME` (`main`), `--attempts FILE` (the JSON array of `attempt --json`; `-` or none reads standard
input), `--judge MODEL` (`provider/model` or `vesta/ALIAS`; required when an Exercise is judge-graded; refused when it shares a
family or Provider with a candidate), `--confirm-quota` (a judge that is a Plan model spends that Plan's quota, so it is never
used without this), `--force` (grade although the judge's Plan is ahead of Pace or out), `--check-timeout SECONDS` (600),
`--judge-timeout SECONDS` (600), `--seed N` (the sample of the human-check list; default the time, and the output names it).
An Attempt that changed nothing fails without a judge call; an invalid judge answer is asked for once more, then the Attempt is
ungraded and counts as failed. A judge's accept on a failed check is a disagreement and goes on the list; the check decides.

`report` flags: `--role ROLE` and `--candidate MODEL` (required), `--attempts FILE` (the JSON array of `attempt --json`) and
`--grades FILE` (`grade --json`), both required, `--exam NAME` (`main`), `--probe FILE` (`probe --json`), `--reference MODEL` (the
provider/model whose learned output price prices the quota a local candidate saves), `--harness VERSION` (default the one
the Attempts ran in), `--remote` (a Provider model: no GPU time), `--save` (commit the report to the Cookbook). `reports`
lists the saved reports of an Exam and marks one stale when the Exam's hash or the candidate's launch changed.

`add` takes exactly one entry point. `--commit COMMIT` makes the Exercise of a commit: its first parent is the start, its message the
instructions and its diff, without the test files, the reference. `--pr N` is the same for merged pull request N, found with `gh`
(its title and body are the instructions). `--session ID` takes an omp session (a unique part of its id, or the path of its file): its
first message is the task, the last commit before it started the start and the last commit made while it ran the reference.
`--base COMMIT --task TEXT` is a task you write, starting at that commit. None of them applies the size, goal and kind
filters of `build`. Flags: `--repo PATH` (the current directory; for `--session`, the directory it ran in), `--reference COMMIT` (the
commit that does a task you wrote, or replaces a session's fix), `--task TEXT` (the instructions; replaces the commit's or the
session's), `--check COMMAND` (the check: it must fail at the start, with the reference's test files applied, and pass at the
reference, which a task you wrote must name with `--reference`; `{files}` stands for those test files; if it does not hold, or there
is no check and the reference changed no test, a judge grades the Exercise and the output says why), `--build COMMAND` (must pass at
the start; default `go build ./...` for a Go module), `--setup COMMAND` (run in each clone before an Attempt and before its check, with the
network off, and after each checkout of the verification: installed dependencies and the like; the diff an Attempt leaves must not
depend on what it makes, so put it where git ignores it), `--kind fix|feature|refactor|docs` (default: guessed), `--timeout SECONDS`
(600 for each build or check). An Exercise already in the Exam changes nothing; another under the same id is refused.
`--json` prints `{exam, version, hash, exercises, id, kind, source, graded, verified, note, unchanged, commit}`.

`probe` flags: `--candidate MODEL` (required; an alias or Pool the endpoint serves), `--client NAME` (`exam`; the Client whose
key file `~/.config/vesta/keys/NAME.key` is sent, made by `vesta clients add NAME --harness other`), `--url URL` (default:
this Host's listen address with `/v1`), `--timeout SECONDS` (120 per request; a model may need that long to load).

`attempt` flags: `--candidate MODEL` (required), `--exam NAME` (`main`), `--exercise ID` (repeatable; default every Exercise),
`--attempts N` (3 per Exercise and mode), `--mode strict|forgiving|both` (`both`; forgiving repairs the slips of local
models' tool calls before omp's parser sees them), `--wall SECONDS` (1200) and `--turns N` (60) per Attempt, `--network`
(let the tools reach the network; by default only the endpoint, through proxy variables), `--client`, `--url` and `--omp`
(the Harness binary). Ctrl-C cancels and removes the running Attempt's directory and processes.

### `vesta audition`

```
vesta audition sample --role default|task [--n 15] [--days 14] [--seed 1] [--short 100000]
                      [--max-context 420000] [--reference provider/model]
vesta audition run --role ROLE --candidate provider/model [--force] [--timeout 900]
vesta audition ls
vesta audition save ROLE CANDIDATE
vesta audition import DIR
```

The pipeline that decides whether a model is good enough for a Role, by blind comparison on that Role's own past
requests. Samples and answers are files under `~/.local/share/vesta/auditions/`; the judge's verdicts are in the
telemetry database. `sample`, `run` and `ls` end with a `next:` line naming the command to run next. `audition run`
refuses `--json`. See [Auditions](/docs/guides/auditions/).

| Subcommand | What it does |
| --- | --- |
| `sample` | picks steps the reference model took in omp's sessions, spread over five groups, and skips steps it sampled before. Runs locally, not through the daemon |
| `run` | has the candidate answer each Sample it has not answered, through `omp -p`; prints the estimated cost first and refuses when the candidate's Plan is ahead of Pace or its ceiling is full, unless `--force` |
| `ls` | per Role and candidate: wins, ties and losses against the reference, the worst group, median seconds, API-equivalent $ of each side, whether it is stale and whether the Cookbook holds it |
| `save ROLE CANDIDATE` | writes the summary to the Cookbook as `vesta/auditions/<role>/<provider>_<model>.json`, committed and pushed |
| `import DIR` | brings in the throwaway prototype's data (`samples/`, `results/`, `verdicts.jsonl`) |

`sample` flags: `--role` (required), `--n SAMPLES` (15), `--days DAYS` (14), `--seed SEED` (1), `--short TOKENS`
(100000), `--max-context TOKENS` (420000), `--reference PROVIDER/MODEL` (the model omp's config gives the Role).
`run` flags: `--role ROLE` and `--candidate PROVIDER/MODEL` (both required), `--force`, `--timeout SECONDS` (900).

## Set up and maintain a Host

### `vesta doctor`

```
vesta doctor [--deep]
```

Checks this Host and the machine under it without the daemon, and says what to do about each finding. `vesta host check`
is the same command under its older name. The findings come in three groups, what blocks first, each with its fix
beneath it, and one last line:

```
blocking
  fail  docker: the NVIDIA container toolkit is missing (docker has no gpu runtime): models in containers cannot see the card
        fix: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html  (Ubuntu: sudo apt install ...)
good to fix
  warn  PATH: ~/.local/bin is not on PATH, so typing `vesta` in a shell does not find it
        fix: add it in your shell profile: export PATH="$HOME/.local/bin:$PATH"
ok
  ok    card: rtx-4060-laptop-8gb is the card in this machine (NVIDIA GeForce RTX 4060 Laptop GPU (8 GiB))
  ...
1 blocking, 1 to fix, 9 ok
```

When the daemon runs, it also warns under `card memory` when processes outside Vesta hold card memory that grew by 2 GiB over
24 hours, or that kept a model that ran here from starting, with the largest holders (process and GiB) as `nvidia-smi` reports them.

It warns under `registry` when none of `host.json`'s Registries is the Vesta Registry (`vestahq/recipes`); the fix is a second
`vesta init`, or the list entry it prints.

It exits 1 only when something blocks (a `fail` line); warnings exit 0. Vesta never runs a `sudo` command for you: each
fix is a command or a link to copy.

| Check | What it looks at |
| --- | --- |
| `host.json`, `cookbook`, `cards`, `registry`, `lab`, `store`, `adopted`, `images` | the files: `host.json` loads, the Cookbook and Registry load and the cards are in the Catalog, the Registry holds `cards/`, the lab `prove` runs, a writable store with free space, the `adopted` paths, the image allowlist |
| `berth binary`, `berth socket`, `berth gpu` | Berth runs and answers; when it does not and `journalctl --user -u berthd` shows its GPU inventory refused the machine, the finding says the card is not supported by Berth |
| `docker`, `nix` | the tools the recipes of the Host's cards need, docker reached by this user (a permission error says to join the `docker` group) |
| `docker gpu` | docker's GPU runtime for an NVIDIA card: the NVIDIA container toolkit's runtime or a CDI device (the finding is `docker`, blocking when recipes run in a container); `--deep` runs `ubuntu:24.04` with `--gpus all` and `nvidia-smi -L` to prove docker, the toolkit and the driver work together, and pulls the image the first time |
| `nvidia driver`, `gpu` | `nvidia-smi` starts NVML; a machine with no NVIDIA card it reads and no AMD card is "not supported by Berth: Vesta supports NVIDIA on Linux, and Apple Silicon on macOS" |
| `card` | the card `cards` names against the card in the machine: `nvidia-smi`'s name and memory against the Catalog's card names and `match.names`; a wrong card is an error that names the right card id, a card the Catalog lacks a warning |
| `PATH` | the directory of `vesta`, and of an absolute `berth.bin`, is on `PATH` (a warning) |
| `user session`, `linger` | a systemd user session (`systemctl --user` answers, `XDG_RUNTIME_DIR` set; an error on a Host that runs Berth) and `loginctl enable-linger` (a warning) |
| `port` | each address of `listen` (`127.0.0.1:7700` without a `host.json`) can be bound, or is held by this Host's own `vesta serve` |
| `executor` | on a Host whose `executor` is `local`, the recipes of its cards that run in a container: docker starts them on Linux; on a Mac the local executor cannot (a warning) |
| `evaluation` | on a CPU evaluation Host (every card of `cards` is a CPU, as `vesta init --cpu` writes): says the models run on the CPU, small ones and slowly |
| `yield`, `apple card` | on a Mac: launchd jobs with `KeepAlive`, and the card id of this machine |

Without a `host.json` (or with one that does not load) the machine's checks still run. `--json` prints
`{ok, blocking, to_fix, passed}`: three lists of findings `{level, check, message, fix}`, with `level` `error`, `warn` or
`ok`. `vesta serve` runs the file checks at start and logs the warnings and errors; it starts anyway.

### `vesta init`

```
vesta init [--yes] [--dry-run] [--card ID] [--name NAME] [--cookbook DIR] [--executor berth|local] [--cpu] [--no-service]
```

Does what [Set up a Host by hand](/docs/start/set-up-a-host-by-hand/) does, for this machine, in one run, and never uses `sudo`:

1. detects the card (`nvidia-smi` against the Registry's `match.names`, sysfs for AMD, `sysctl` for Apple Silicon);
2. checks the prerequisites the way [`vesta doctor`](#vesta-doctor) does; a blocking one stops `init` before it writes
   anything, with doctor's text and the distro's command (`apt`, `dnf`, `pacman`, `brew`), which `init` never runs;
3. clones the Vesta Registry (`vestahq/recipes`, `--depth 1`) into `$XDG_DATA_HOME/vesta/recipes-repo` and Sybil's into
   `$XDG_DATA_HOME/vesta/registry-repo`, or downloads their tarballs without `git`, and sets `registry` to the list of
   their `registry/` subdirectories, `vesta` before `sybil`, both `upstream`. A second run on a Host whose `registry` is
   still the one string init wrote (the directory of its own Sybil clone) turns it into that list, asking first unless
   `--yes` (`--dry-run` shows it); a list written by hand is never changed. Sybil's recipes then read `sybil` as their
   Source, not `registry`;
4. creates the Cookbook (`vesta cookbook init`) in `~/vesta-cookbook`;
5. installs Berth on Linux (`vesta berth install`); a Mac and `--cpu` use the `local` executor;
6. writes `host.json`: the name from the hostname, the card, the Cookbook, the Registry, loopback `listen`;
7. runs [`vesta service install`](#vesta-service) and waits until the daemon answers;
8. runs `vesta doctor`, prints the pairing URL and QR code for the web UI, and ends with `next: vesta try`.

It asks about the card it found, where the Cookbook lives and, only when Tailscale is here, whether to listen on the
tailnet address as well; each question has a default (Enter takes it). `--yes` asks nothing. An NVIDIA card the
Registry has no entry for is offered its nearest smaller one, and Vesta then estimates. A Mac is its own card, its chip
and memory read from `sysctl` (`apple-m6-24gb`), even when the Registry has no card file for it: it takes the recipes of
its chip with less memory, and its Cookbook gets the Apple starter (LFM3 1.7B at a 32K context), which `vesta try`
picks when no proven recipe fits. Docker without the NVIDIA runtime stops nothing on a Mac. It never listens on
`0.0.0.0`.

Running it again repairs what is missing and changes nothing else: an existing `host.json` keeps everything it says (a
member you did not give a flag for is not touched), a change is made after copying the file to `host.json.bak`, and a
file that does not parse is replaced only when you say so.

| Flag | What it does |
| --- | --- |
| `--yes` | ask nothing: take every default |
| `--dry-run` | print every file it would write and command it would run, and change nothing |
| `--card ID` | the ID of this Host's card, instead of detecting it; replaces `cards` of an existing `host.json` |
| `--name NAME` | the Host's name (default: the hostname's first label) |
| `--cookbook DIR` | where the Cookbook lives (default `~/vesta-cookbook`) |
| `--executor berth\|local` | what starts the engines: Berth on Linux by default, `local` on a Mac |
| `--cpu` | a CPU evaluation Host: executor `local` and the `x86-64-avx2-cpu` card, for a machine without a supported GPU; the Cookbook it creates gets a `vesta/starter.json` that puts LFM3 1.7B first, so `vesta try` answers with it |
| `--no-service` | do not install or start the user service |

Runs without the daemon (it starts one); refuses `--json`.

### `vesta service`

```
vesta service install [--dry-run] [--no-start]
vesta service uninstall [--dry-run]
vesta service status
```

Manages the user service that runs `vesta serve`: the systemd user unit `~/.config/systemd/user/vesta.service` on Linux, the
LaunchAgent `~/Library/LaunchAgents/app.getvesta.vesta.plist` on a Mac. The files are the ones in the repository's `deploy/`,
built into the binary, with the path of this `vesta` filled in.

| Subcommand | What it does |
| --- | --- |
| `install` | writes the file, then enables and starts the service (`systemctl --user enable --now`, or `launchctl bootstrap`); on Linux it also tries `loginctl enable-linger` without `sudo` and, when that is refused, prints the one command to run |
| `uninstall` | stops and disables the service and removes its file |
| `status` | says whether the file is there, is the one this `vesta` would write, and whether the service is active |

| Flag | What it does |
| --- | --- |
| `--dry-run` | print the file it would write and the commands it would run, and change nothing |
| `--no-start` | write the file and enable the service, but do not start it now |

Runs without the daemon; refuses `--json`.

### `vesta registry`

```
vesta registry update
```

Moves each Registry of `host.json` to its upstream's newest commit: `git pull --ff-only` for one that is a git clone (a
clone with local commits is never merged), a fresh tarball for each one `vesta init` unpacked without `git` (the Vesta Registry's `recipes-repo` and Sybil's `registry-repo`). Updates are
never automatic: the Registry is shared ([ADR 0016](/docs/adr/0016-registry-is-shared-cookbook-is-yours/)). Runs without
the daemon; refuses `--json`.

### `vesta serve`

```
vesta serve
```

Runs the daemon: the endpoint on port 7700 (and every `listen` address), the control socket
`~/.local/state/vesta/control.sock`, the web UI at `/ui/`. It takes no flags, refuses `--json`, and holds a lock so only
one runs per user. It runs as the systemd user unit `vesta.service`, or on a Mac as the LaunchAgent `app.getvesta.vesta`; see
[Set up a Host](/docs/start/set-up-a-host-by-hand/).
A Cookbook or Registry commit that fails to load does not stop it; the failure shows in `vesta ps` and `vesta metrics`.

### `vesta berth`

```
vesta berth install [--bin PATH] [--config PATH]
```

Downloads the pinned Berth release to `~/.local/bin/berth` (checking its sha256), writes `~/.config/berth/berth.toml`
when missing, and runs `berth service install` to start `berthd`. Runs without the daemon; refuses `--json`.

| Flag | What it does |
| --- | --- |
| `--bin PATH` | put the berth binary at this PATH (default `~/.local/bin/berth`); then set `berth.bin` in `host.json` |
| `--config PATH` | the `berth.toml` the berthd service reads; created when missing; other paths are refused |

### `vesta guard`

```
vesta guard --parent PID [--grace DURATION] [--parent-file PATH] [--started-fd N] -- COMMAND [ARG...]
```

Internal: on a Host whose `executor` is `local` (no Berth), `vesta serve` starts every engine behind it. It runs
COMMAND in a process group of its own, forwards `SIGTERM` and `SIGINT` to it, exits with its status, and stops it
(`SIGTERM`, then `SIGKILL` after the grace) when the process PID exits. On Linux it asks the kernel for a signal at its
parent's death (`prctl(PR_SET_PDEATHSIG)`), on macOS it sees the exit through kqueue, and a PID that is not its parent
(after `--parent-file`) is polled.
Refuses `--json`.

| Flag | What it does |
| --- | --- |
| `--parent PID` | the process whose exit stops the engine |
| `--grace DURATION` | how long the engine gets after `SIGTERM` before its group is killed (default `30s`) |
| `--parent-file PATH` | on `SIGUSR1`, watch the pid in this file instead and cancel a stop under way: how a restarted serve adopts the engine |
| `--started-fd N` | the descriptor that receives the `started <pid>` line |

### `vesta version`

```
vesta version
vesta --version
vesta -v
```

Prints `vesta VERSION (commit COMMIT)` for a release: its tag and the commit it was built from. A build from a commit
prints just that commit (12 hex digits, `+dirty` with uncommitted changes), and `go install` of a tag prints the tag.
`--json` prints `{version}`, and `commit` too when it is known and not the version. Every Host must run the same `vesta`;
`vesta host ls` marks one that differs.

## Which commands need the daemon

Most commands call `vesta serve` on its control socket. These do not: `serve`, `berth`, `init`, `service`, `registry`, `guard`, `cookbook`, `alias`, `doctor`, `host check`,
`publish`, `suggest`, `version` and `audition sample`.
