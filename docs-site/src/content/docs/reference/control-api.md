---
title: "Control API"
description: "The JSON API on vesta serve's unix socket that the CLI, the web UI and peer Hosts call, and the inference endpoint's own routes."
sidebar:
  order: 2
---

`vesta serve` exposes three HTTP surfaces on a Host:

| Surface | Where | Who calls it | Auth |
| --- | --- | --- | --- |
| **Control API** | unix socket `~/.local/state/vesta/control.sock` | the `vesta` CLI, an agent running as the same user | the socket: mode `0600`, in a `0700` directory; the owner only |
| **Endpoint** | TCP, port 7700 on every `listen` address | Clients (Harnesses, scripts), peer Hosts | a Client's key |
| **Web UI** | `/ui/` on the same port | a paired browser | a `web` Client's cookie |

The CLI is a thin client of the control API: [`vesta` commands](/docs/reference/cli/) map one-to-one onto the routes
below. Prefer the CLI; use the socket for a field no command prints. Everything on this page is the JSON the daemon sends;
the Go types behind each reply are in `internal/control`.

```sh
curl -s --unix-socket ~/.local/state/vesta/control.sock 'http://vesta/ps?warnings=1'
curl -s --unix-socket ~/.local/state/vesta/control.sock -X POST http://vesta/keep \
  -d '{"unit":"idol-demo.service","for":"4h","note":"demo at 15:00"}'
```

The host in the URL is ignored; use `http://vesta/`.

## Conventions

- Bodies are one JSON object (an empty body is accepted). A body with a field the route does not know is **refused**
  with 400, so a typo cannot turn into a route's default (`{"modle": "x"}` to `/down` would stop everything). More than
  1 MiB is 413.
- Query parameters are plain strings; a route that takes a window reads days as `7d` or a Go duration such as `12h`.
- Errors are `{"error": "text"}` with an HTTP status. A refused start adds `"hint"` (see
  [below](#the-hint-on-a-refused-start)); the text of `error` is the same with or without it.
- Statuses: `400` a bad request or an ambiguous name, `404` an unknown model, `409` the Host's state conflicts with the
  request (cards held or kept, no room, not installed), `413` body too large, `500` anything unmapped, `503` the Host
  lacks the part (no drafts store, no installer) or a card was lost.
- `POST /up` and `POST /prove` hold the connection for minutes; the server has no write timeout, and cancelling the
  request cancels the work behind it (a Deployment already loading may carry on).
- Times are RFC 3339. Lists are always arrays, never `null`.

## Deployments

### `POST /up`

```json
{"model": "inkling", "force": false, "allow_image": false}
```

Starts the recipe or alias `model` and replies once it is ready with the Deployment:
`{name, recipe, alias, state, url, served, pid, since, cause, detail, log}`. `force` skips the RAM and disk check
(`vesta up --force`); `allow_image` starts a Registry recipe whose image is not in `images.allow` (`vesta up --allow-image`). Refusals are 409 with a hint; an unknown model 404.

### `POST /down`

```json
{"model": ""}
```

Stops `model`, or every Deployment when it is empty. Replies `{"ok": true, "stopped": [{name, alias, state}]}`; `stopped`
is empty when the model was not running.

### `GET /ps`

`GET /ps` replies with the bare **list** of Deployments (what peers and old clients read). `GET /ps?warnings=1` replies
with what `vesta ps` prints:

```json
{
  "deployments": [],
  "gpu_lost": [],
  "gpu_unusable": "",
  "catalog_error": null, "cookbook_pull": null,
  "memory": {"kind": "dedicated", "label": "VRAM"},
  "yielded": [{"unit": "idol-demo.service", "for": "inkling", "at": "…"}],
  "kept": [{"unit": "idol-demo.service", "at": "…", "until": null, "note": "demo"}]
}
```

`gpu_lost` holds the PCI bus ids of cards that fell off the bus. `gpu_unusable` is why no card can be used while
`nvidia-smi` cannot start NVML (a driver/library version mismatch, a driver not loaded), with both versions and the fix,
and `""` while the cards work; `GET /status`, `/stream`, `/metrics` and the peers' `/v1/vesta/hello` carry it too.
`catalog_error` is
`{heads, error, at, serving}` when a Cookbook or Registry commit was refused, else `null`. `cookbook_pull` is `{diverged, error, at}` when `host.json`'s `pull_cookbook` could not bring the Cookbook's upstream in, else `null`. `memory` is how the Host
counts its card memory, which `GET /status` and `/metrics` carry too: `{"kind": "dedicated", "label": "VRAM"}`, or, on a
Mac whose card shares the RAM, `{"kind": "unified", "label": "GPU memory", "limit": <bytes>, "ram": <bytes>}`, or, on a Host with no GPU (host.json
names no card, or only CPU cards), `{"kind": "none", "label": "memory"}`: the web UI then shows no memory meter and no
Free the GPU. The `vram_*` names of samples, series and answers do not change; only the word does.

### `POST /free`

```json
{"release": false}
```

Stops everything and holds the cards, or with `release` gives them back. Replies
`{"held", "stopped": [{name, alias, state}], "already_held", "released"}`.

### `GET /keep` and `POST /keep`

`GET /keep` replies `{"units": [{unit, active, kept}], "released": false}`: the units of `host.json`'s `yield`, whether
each runs, and its Keep (`{unit, at, until, note}` or `null`).

`POST /keep` takes `{"unit", "for", "note", "release"}`. `unit` is required; `for` is a positive duration (`"4h"`);
`release: true` ends the Keep. A unit not listed in `yield` is 404, a bad duration 400. The reply is the same document
as `GET /keep`, with `released` saying whether a Keep ended.

### `GET /fit?model=NAME`

Replies `{recipe, card, fits, vram, ram, disk, source, detail, memory, others}` (`memory` is `"GPU memory"` on a Mac and absent elsewhere; `others` is the up to five largest processes outside Vesta holding card memory, `{pid, name, bytes, kind, vesta}`, which `detail` names too, and is absent when the Host cannot say): `fits` is `yes`, `no` or `unknown`; `source` is
`measured`, `registry` or `estimate`; sizes are bytes and `0` is unknown. An unknown model is 404.

## Install and prove

### `POST /install`, `GET /install`, `DELETE /install`

`POST /install` takes `{"model", "force"}` and starts an install; `GET /install?model=NAME` replies with its status;
`DELETE /install?model=NAME` cancels it (the web UI's Install button uses `POST` and `GET`; cancelling is the CLI's). The status is `{recipe, launch, out, phase, error, already, started}`; `phase`
is `none`, `fetching`, `pulling`, `building`, `preparing`, `done` or `failed`. `GET /install?model=NAME&log=1&offset=N`
adds `log` (the text from byte `offset`) and `offset` (where to ask next), which is how `vesta install` follows. `409`
means another install is running, Docker or Nix is missing, the pin does not match or the disk is short.

### `POST /prove`

```json
{"model": "inkling", "keep_running": false}
```

Runs the Registry lab's gates against the model on this Host and replies, after minutes, with
`{recipe, deployment, passed, gates, failed, tps, prefill, served, peak_vram, evidence, path, commit, push_error, note,
running}`. A failed gate is a 200 with `passed: false`; the CLI turns that into exit 1.

## Reports

### `GET /metrics`

`?since=WINDOW` (default `24h`). One document for "how is this Host doing":

```json
{
  "host": "alpaca", "now": "…", "window": "24h",
  "deployment": null, "sample": null, "claims": [], "held": false, "gpu_lost": [], "gpu_unusable": "",
  "memory": {"kind": "dedicated", "label": "VRAM"}, "aliases": ["inkling"], "speeds": {"<recipe id>": {}}, "plans": [], "catalog_error": null, "cookbook_head": "a1b2c3d…"
}
```

`cookbook_head` is the commit this Host's Cookbook is on (`""` on a Host that does not write it): after a Pool edit, comparing
it across the Hosts shows which have the change.

`vram_users` is who holds the card memory now, from `nvidia-smi`'s process table, graphics clients such as a desktop shell
included: `{others, rest, rest_count, vesta}`. `others` are the processes that are not a Deployment's engine (or a child of
one), largest first, at most eight, each `{pid, name, bytes, kind, vesta}` with `kind` `compute`, `graphics` or
`compute+graphics`; `rest` and `rest_count` sum the others past the eighth, and `vesta` is what the engines hold. It is `null`
on a Host that cannot say (no NVIDIA card, a Mac), and `GET /status` carries it too. `deployment` is the Deployment on the card, or `null`; `sample` the latest hardware reading (null when none in the last
two minutes); `speeds` is keyed by recipe id; `plans` is `GET /plans?fleet=1`'s.

### `GET /plans`

`?fleet=1` computes each Plan from the freshest reading in the Fleet, asking each peer's `GET /plans`. Replies
`{plans, readings, errors, unreachable}`. A Plan is `{name, provider, kind, quota, ceiling, effect, why}`, where `quota` and
`ceiling` carry the window's reading, `stale`, `elapsed`, `pace`, `surplus`, `reserved` (quota) or `full` (ceiling).

### `GET /pools`

`?since=WINDOW` (default `30d`), `?fleet=1` for the Fleet. Replies `{window, pools, unreachable, cookbook}`; each Pool is
`{name, members, avoidable, advice, reserve, roles, kept, clients, recent, step, proposal}` and each member `{alias, plan, host, recipe,
cannot_start, vision, ctx, decode_tps, requests, loads, calls, tokens, duration_ms, signals, now, checks, holders,
exams}`. `exams` is, for each Role of this Pool that an Exam covers, `{harness, role, exam, status, why}`: `status` is
`passed`, `failed`, `missing`, `stale` or `reference` against the Role's bar in the Exam's `bars.json`. A pool's `advice`
also carries what the Exams advise.

`signals` is what the Harnesses' steps over the window say of the member: `{steps, overrides, cancels, retries,
errors}`. `kept` has, for each Role in `roles` and in its order, `{harness, role, steps, kept, share}`: of the Role's
steps over the last 7 days (whatever `since` is), how many Vesta chose and the owner kept (not overridden, cancelled or
retried), and that over `steps`. Both are summed over the Hosts with `?fleet=1`.

`now` is where a member stands: `ready` (holds its Host's card), `loading`, `idle` (would load when asked), `kept` or
`dropped` (a Provider member, or one a Strategy drops). `checks` are what each Strategy says of it now, in the order they
apply: `{strategy, keep, why}` for `Served`, `Fits`, `Plan held`, `Ceiling`, `Quota`, `Pace`, `Surplus` and `Reserve`. A
member is dropped when one does not keep it. `holders` are the Harnesses that hold a Provider member's Plan. A Provider
member's checks and a Pool's `roles` are computed from the Plans' states, across the Fleet with `?fleet=1`.

`roles` are the Roles (as `GET /roles` shows them) of the Harnesses that point at the Pool; `clients` are
`{client, requests, last}` for who asked it over the window, the most active first; `recent` are its newest requests
(ten at most, newest first, from every Host the report reached), each `{at, host, client, member, recipe, reason,
why, outcome, status, api, request_id, prompt_tokens, effort, class, images, held}` where `member` is the Pool member it
resolved to (the recorded recipe when that left the Pool) and `reason` is `ready`, `first` or `context`. `request_id`
is the id the reply carried (`X-Request-Id`), `prompt_tokens` what the engine counted, `effort` the level applied and
`class` what the step Strategy took the request to ask (`""` without it). `images` is how many image parts the request
carried and `held` the recipe that held this Host's card when the Pool decided (`""` for none); both are `null` for a
request recorded before they were kept or served through a peer. None of it is content.

`step` is present for a Pool with the step Strategy: `{mode, min_verdicts, unknown, classes, evidence}`, where `mode` is `on` or
`shadow`, `evidence` is, per member and class, `fit`, `unfit` or `unknown`, and `classes` has, per class that saw a
request, `{class, requests, rerouted, ok, errors, cancelled, rerouted_ok, rerouted_errors, rerouted_cancelled}`.
`order` is `true` for a Pool with the order Strategy; its `avoidable` is then empty. `fleet` is `true` for one with the fleet Strategy.

`proposal` is the order of members the saved Auditions and Exams favour, when it differs from the Pool's.

`cookbook` is this Host's own Cookbook as an edit starts from it, whatever `?fleet=1` says: `{head, pools_base, pools, dirty}`. `head` is
the commit the Cookbook is on, `pools_base` the hash of each Pool's entry in `vesta/pools.json` as the file holds it (the
`base` `POST /pools/edit` wants; a Registry's Pool has none), `pools` each of those entries as it is written, in the shape
`POST /pools/edit` takes (`{members, strategies, min_verdicts, unknown, reserve}`: what the Pool's editor starts from) and `dirty`
whether that file has uncommitted changes. It is `null`
on a Host that does not write its Cookbook.

### `GET /pools/candidates`

`?pool=NAME` (required; 400 without it, 404 for a Pool this Host's Catalog does not hold, a Registry's included) lists what the
Pool's editor may add, from this Host's Catalog: an Alias is listed when a Host of the Fleet serves it, `host` being the one that
does (this Host's cards first, then each peer's, as a Pool member is routed). Replies `{aliases, models}`. Each Alias is `{alias, host, capability, vision,
ctx, can_add, why}` with `capability` `chat`, `image`, `transcribe` or `""`; each Provider model is `{plan, model, holders,
can_add, why}`, `holders` being the Harnesses that hold the Plan. `can_add` is false, and `why` says so, for a member the Pool
already lists, an Alias of another Capability than the Pool's Alias members, and a model of a Plan Vesta cannot serve (it has a
key). It changes nothing. The web UI may call it.

### `POST /pools/order`

`{pool, members, include_local_changes}`: rewrites the order of a Pool's members in this Host's Cookbook's `vesta/pools.json`
and commits it, through the same code as `POST /pools/edit` (the rules below hold, except that no `base` is checked) and with
its reply. `members` must be the Pool's own members, once each (400 otherwise); a Pool that file does not hold is a 404. A
file with changes that are not committed is a 409 `local_changes` unless `include_local_changes` is true. It is what *Apply
proposed order* in the Pools view calls.

### `POST /pools/edit`

Replaces one whole Pool in this Host's Cookbook's `vesta/pools.json`, commits that file and pushes it, then has this Host load
the Cookbook at once. It edits only this Host's own Cookbook: a Pool that file does not hold (a Registry's) is a 404, and a Host
that does not write its Cookbook answers 503. It never creates, renames or deletes a Pool.

```json
{
  "pool": "auto", "base": "sha256:9d1f…", "dry": false, "include_local_changes": false,
  "members": ["glimmer", "inkling", {"plan": "max", "model": "claude-sonnet-5-5"}],
  "strategies": ["step?"], "min_verdicts": 5, "unknown": "keep", "reserve": false
}
```

`members`, `strategies`, `min_verdicts`, `unknown` and `reserve` are the Pool as it is to be written: what is left out is
cleared, not kept. `base` is required: the hash of the Pool's entry in the file when the editor loaded it (`sha256:` and the
hash of the entry's bytes as the file holds them). Only that Pool's entry is replaced; the other entries keep their bytes and
their order, and the new entry is written on one line when the old one was, else indented like its key.

Before it writes, in this order:

- **Uncommitted changes in `vesta/pools.json`:** 409 `{error, code: "local_changes", now: {diff}}`, `diff` being git's, unless
  `include_local_changes` is true, which commits them with the edit.
- **The entry is not the one `base` hashes:** 409 `{error, code: "stale", now: {base, pool}}`, with the Pool as the file holds
  it now. An edit of another Pool does not make `base` stale.
- **The check:** the Catalog is checked as `vesta cookbook check` does with the new file, and a problem the file already had
  is not counted. Any other is a 400 `{error, problems}`, each problem `vesta cookbook check`'s own sentence.

`dry` runs all of that and writes nothing. Reply `200`:

```json
{"commit": "a1b2c3…", "push_error": "", "problems": [], "diff": "--- a/vesta/pools.json\n+++ b/vesta/pools.json\n…", "base": "sha256:77ee…"}
```

`diff` is the change to the file in unified form. `problems` is empty unless `dry` is true (a change with problems is a 400
otherwise). `base` is the hash of the Pool's entry as the file holds it after the call, to start the next edit from; after a
`dry` run it is the current one. `commit` is `""` for a `dry` run and for a change the file already held. A push that fails
(no upstream, a remote that refuses, a rebase that conflicts) leaves the commit on this Host and says why in `push_error`;
`reload_error` appears when this Host could not load what it committed (its watcher tries again). Other Hosts have the
change when their Cookbook pulls it. The web UI may call it.

### `POST /pools/explain`

The dry run of a request: where a request of a given shape would go now, member by member and check by check, and why. It
starts, stops and loads nothing, never takes the card, writes no Request, Step, event or file, sends no inference to an
engine or a peer and returns no key. Its only effects are on the read caches of the peers. A request the Pool would
refuse is still a 200: `endpoint.error` holds what a real request would get. Only a malformed explain request is a 400.
The web UI and peers may call it, and `vesta pools explain` is its command.

```json
{
  "model": "auto",
  "shape": {"prompt_tokens": 150000, "reply_tokens": 8192, "images": 0, "tools": true, "effort": "high"},
  "client": {"harness": "omp", "role": "plan"},
  "pool": null,
  "what_if": {"card_taken": false, "members": {"inkling": {"loaded": true}}},
  "fleet": true,
  "fresh": false
}
```

`model` is a Pool, or an Alias or recipe, which is then one candidate with its checks. `shape` holds the tokens the
decision reads (a real request estimates them high from its characters) and whether the request has images and tools;
`effort` is accepted and no rule reads it yet (the reply lists it in `unused`). `client` is a `harness` (`omp`,
`claude-code`, `codex`...) or a `name` of a known Client, whose Harness is used; with a `role` the reply also has the
Role's Choice, as `/v1/vesta/choose` gives it. `pool` is a Pool as edited and not saved (`members`, `strategies`,
`min_verdicts`, `unknown`, `reserve`, as in `vesta/pools.json`): it replaces the Cookbook's entry for `model` for this call.

`what_if` is state to read instead of the Host's, naming members of the Pool (`plan:model` for a Provider member):
`card_taken` says something outside Vesta holds this Host's card, so no member that is not loaded fits it; per member
`loaded` (holds its Host's card), `host_down`, `plan_over_pace` (a Provider member's Plan is ahead of Pace) and
`group_partner_loaded` (the other members of its Group are loaded with it). A member it does not name keeps the real state.
A name the Pool lacks is a 400.

`fleet` (default true) reads the peers: their Ready members (`GET /ps`) and lost cards (`GET /status`), through the same
caches a real request uses (5 s and 10 s), and asks each peer that serves a member in the order for that member's Fit and
whether it holds its card, with `scope: "local"`, in parallel and within a second. `fresh` skips the caches and reads
again; the answer is not kept. `scope: "local"` decides on this Host alone and only a peer Host may send it.

The reply is `{host, at, pool, kind, scope, needs, unused, endpoint, choice, members, peers, notes}`:

- `kind` is `pool`, `alias` or `recipe`; `scope` is `fleet` or `local`. `needs` is `{tokens, images, tools, class}`.
- `endpoint` is `{winner, order, error}`. `order` is the candidates best first, each `{member, host, reason, forward,
  load}`: `reason` is `ready`, `first` or `context` as the Request record keeps it, `forward` is true for a member on a
  peer and `load` true when the answer would load it. `winner` is `order[0]`, `null` when none can answer; `error` is
  `{status, text}` or `null`.
- `choice` is present with a Role: `{harness, role, member, model, why, skipped, class, step_dropped}`. It may be a Provider
  member, which the endpoint never answers with.
- `members` are in the Pool's order, each `{member, kind, host, recipe, group, plan, standing, dropped_by, checks}`. `kind` is `alias` or
  `provider`; `group` lists the recipes loaded with an Alias member, those of its Group (absent for a member in none); `standing` is `winner`, `next`, `standby`, `dropped` or `kept` (a Provider member its Plan keeps);
  `dropped_by` is the id of the first check that dropped it. A check is `{id, strategy, verdict, needs_request, why,
  source}`: `verdict` is `pass`, `fail`, `prefer` (the member goes first), `info` (it does not decide here) or
  `unknown` (only another Host can say); `source` names the peer that said it. Every check is evaluated, so a member
  shows what else would drop it.
- Check ids: `served`, `host`, `step`, `vision`, `context`, `fits`, `group`, `loaded`, `ready_on_peer` and `order` (only in a Pool with the
  order Strategy, and in the answer to a peer: whether a Pool's order may switch the card to the member now) for an Alias member,
  and `plan_held`, `ceiling`, `quota`, `pace`, `surplus`, `reserve`, `step` and `endpoint` for a Provider member.
- `peers` is, per peer read, `{host, asked, answered, age_ms}`: `asked` lists `ps`, `status` and `explain`, `age_ms` is
  the age of the cached state read (0 for a fresh read). `notes` say what the reply could not: a peer that did not
  answer, or that is older than explain (its member keeps `fits` unknown).

### `GET /roles`

Replies `{roles, warnings, errors, unreachable}`. A Role is `{harness, role, pool, current, member, model, why, change,
skipped, exam}`; `exam` is present when an Exam covers the Role: `{exam, reference, members, advice}`, each member
`{member, candidate, in_pool, status, why, completion}` (a candidate with a saved report that the Pool does not list has
`in_pool` false). Read-only: it changes no Harness config.

### `GET /models`

`?sort=smartest|fastest|used` (default `smartest`). The Models view: `{sort, hosts, models}`, this Host first, then each
peer, with speeds, room and install state. When no recipe of the Catalog runs on any Host's cards, `models` is empty and
`no_recipes` is `{cards, closest}`: this Host's card ids, and up to three cards that do have recipes, nearest in memory
first. A peer's part is reused for 60 s. One that could not be read has status `unreachable`, which is reused for 5 s; the log
says why, once when it starts and then once an hour.

### `GET /start`

What the web UI's Get started card shows: `{doctor, suggest, tools, alias, curl, served}`. `doctor` is `vesta doctor`'s
`{ok, blocking, to_fix, passed}` (`passed` is a count; each finding is `{level, check, message, fix}`). `suggest` is
`vesta suggest`'s first pick, `{card, pick, why, closest}`: `pick` is a recipe with `recipe`, `model`, `download` (bytes
still to fetch), `tps` and `installed`; without one, `why` and `closest` say why no recipe qualifies. `tools` is each
Harness of `vesta connect` and `other`, `{harness, found, connected, command}`: `found` when its program is on `PATH`,
`connected` when a Client holds its key. `alias` is the model a Harness asks for (`""` before any alias) and `curl` a request
that repeats it. `served` is true once the Host has answered a request, which is when the card goes away. The daemon
reads `doctor` and `suggest` again at most every 20 seconds. `503` when the daemon was built without it.

### `GET /status`, `/activity`, `/series`, `/events`, `/requests`, `/stream`

The reads the web UI polls. `GET /status` is `{host, models, claims, held, sample, units, gpu_lost, gpu_unusable, berth_down, aliases, memory,
evaluation, foreign, catalog_error}`; `foreign` is `null`, or, when card memory held by processes outside Vesta grew by 2 GiB over `window` (24 h) or kept a recipe that ran here from starting, `{held, was, grew, window, blocked, holders}`: bytes now, at the start of the window and the growth, the recipes refused for a contested card, and the three largest `{pid, name, bytes, kind, vesta}` outside Vesta's engines as `nvidia-smi` reports them; `/stream` and `GET /metrics` carry it too. `evaluation` is `true` on a CPU evaluation Host (every card in `host.json` is a CPU, as
`vesta init --cpu` writes), which the web UI labels so. `GET /series?window=1h|24h|7d` is the hardware series at 1 s, 1 min or 5 min steps. `GET /activity`
is what the web UI's charts draw: what the GPU did and who for, in at most about a hundred buckets, described below. `GET /events?window=`
lists Deployment events with the recipe's alias. `GET /requests` lists Request records (never request content): `?limit=`
(1 to 200, default 50) and `?before=` page back, or `?window=` takes a span instead. With `?from=` and `?to=` (Unix seconds, at most 8 days apart) it lists the requests an
engine was serving at any point between them, also one asked earlier that was still running, and `?client=` and `?deployment=` keep one of each. A Request has `"shared": true` when another
Deployment held the card while it ran (a [Group](/docs/guides/groups/)); `sample` in `/status` then has `"holders"` above 1 and
`"holdings"`, the card bytes each Deployment held. `GET /stream` is a server-sent-events
stream (`text/event-stream`, one `id:`/`event:`/`data:` frame per change) that carries the same state in pieces.
`berth_down` is why berthd cannot be reached, `""` while it answers (and on a Host without berthd); the web UI shows it as the
"Berth is stopped" banner.

`GET /activity` takes `?window=1h|24h|7d`, or `?from=` and `?to=` in Unix seconds, and `?client=` to count one Client's answers
in `models`. The reply has `from`, `to` and `step` (seconds) and one value per bucket start in `t`: `load`, `power_w` and `temp_c`
(means), `vram_used` and `vram_total` (all `null` where there is no sample), `sampled` (the seconds that have samples), `held` (the card bytes of each Deployment) and
`outside`, the part of `load` no request explains. `users` splits the rest, most first: `{client, deployment, requests, running,
load_s, load}`, the load of each moment split evenly over the requests an engine was serving then, the ones still in flight
included. `sampled_s`, `load_s` and `outside_s` are totals in seconds, `load_s` as seconds of full load. `models` has, per
Deployment, `answers`, `failed`, `last_tps` and the spreads `tps` (tokens/s) and `ttft` (seconds to the first token) as `{n, low, mid, high}`:
the median and the quartiles, overall and per bucket of `trend_t` (`tps_at`, `ttft_at`, `trend_step` seconds apart). `providers`
adds up the calls Harnesses reported, per model.

An entry of `users` also has `cwd`, the folder its Harness sessions run in, `""` when they did not say, and `folders` counts the
`sessions` of each `{client, cwd}`. `?cwd=` next to `?client=` keeps one folder in `models`, and in `GET /requests` with `?from=` and
`?to=`; an empty `cwd` keeps the requests whose folder is not known. A Request has `session` and `cwd` too.

### `POST /berth/start`

Starts the berthd user service and replies `{"berth_down": ""}` once it answers, or 502 with why it did not. The web UI's
Start Berth button calls it; a start from the CLI or the UI does the same on its own when berthd is down. It answers 404 on a
Host whose executor has no berthd.

## Clients, Hosts and the web UI

| Route | Body or query | Reply |
| --- | --- | --- |
| `POST /clients` | `{"name", "harness"}` | `{name, key_path}`; the token is in that file, never in the reply |
| `DELETE /clients/{name}` | | `{removed, named_in, peers}`: the files still naming its key, and, for a `web` client or a name this Host does not hold, what each peer answered to removing it (`{host, removed, error}`; empty for any other Client) |
| `POST /clients/sync` | | the list of findings after writing the Harness configs |
| `GET /clients/check` | | the list of findings, `{level, harness, message, client, host}` each (the CLI wraps them as `{ok, findings}`) |
| `POST /ui/pair` | `{"name"}` | `{name, urls, expires, loopback_only}` (`loopback_only` when no URL is one another device reaches); not available to the web UI |
| `POST /ui/handoff` | `{"name"}` | `{code, expires}`: a code for a web client of that name, valid for a minute. Peer Hosts only (a web client of another Host asks to be handed over); a name held by another Client is 409 |
| `POST /ui/revoke` | `{"name"}` | `{removed}`: removes the web client and nothing else. Peer Hosts only |
| `GET /hosts` | | `{self, hosts, version}`: this Host and its peers |
| `POST /hosts` and `/hosts/{name}/…` | the join protocol | used by `vesta host add` and `peer join` over SSH: not for hand use |
| `DELETE /hosts/{name}` | | removes a peer |

## Drafts and Auditions (web UI routes)

The Models and Roles views use these; the shapes follow the UI and are not a stable contract.
`GET /profiles` lists the engine profiles a Draft can use; `POST /drafts/preview` renders a Draft without saving;
`POST /drafts` saves one into the Cookbook (committed and pushed; `201` for a new Draft) and `DELETE /drafts?id=ID` removes
one. `GET /auditions`, `GET /auditions/next?role=&candidate=`, `POST /auditions/verdicts`, `POST /auditions/save` and
`POST /auditions/import` are the Audition pipeline behind [`vesta audition`](/docs/reference/cli/#vesta-audition).

## Exams (web UI routes)

The Exams view uses these; the shapes follow the UI and are not a stable contract. They answer `503` on a Host that does not
write its Cookbook.

| Route | Body | Reply |
| --- | --- | --- |
| `GET /exams` | | `{exams, errors}`: each Exam of the Cookbook as `{name, version, hash, built, exercises}` with, per Exercise, `{id, repo, path, kind, graded, source, heldout, title, files, lines}`; `errors` names an Exam that could not be read (an Exercise file edited after the freeze) |
| `GET /exams/calibration` | `?exam=` (default `main`), `?since=` (default `7d`), `?pass=`, `?kept=` (shares) and `?min_steps=` | `{exam, window, rule, rows}`: per saved report `{exam, role, candidate, status, passed, stale, completion_rate, steps, kept, kept_share, look, next}`; `status` is `confirmed`, `contested`, `unconfirmed`, `failed` or `stale`; `404` is an Exam not in the Cookbook |
| `GET /exams/proposals` | `?exam=` and `?since=` as above | `{exam, window, proposals}`: per omp session that struggled in a repo of the Exam `{exam, repo, session, cwd, last, signals, models}` |
| `POST /exams/reports` | an Exam report as `vesta exam report --json` prints it | `{commit, push_error}`: the report committed to the Cookbook as `vesta/exams/<exam>/reports/<role>/<model>.json`; `commit` is empty when it already held it; `400` is a report that cannot be saved, `404` an Exam not in the Cookbook, `409` a report of another version of the Exam |
| `POST /exams/exercises` | `{exam, repo, commit \| pr \| base + task, reference, task, kind, check, build, timeout}` | what `vesta exam add --json` prints: `{exam, version, hash, exercises, id, kind, source, graded, verified, note, unchanged, commit}` |

### Exam runs

The Roles view's Evidence card starts and watches Exam runs. One run goes at a time (the Attempts hold the card); a run lives
in memory, the last eight, until the daemon restarts. They answer `503` on a Host that does not run Exams.

| Route | Body | Reply |
| --- | --- | --- |
| `POST /exams/runs` | `{exam, role, candidate, reference, judge, confirm_quota, attempts, mode}`: `attempts` 1 to 10 (3 by default), `mode` `strict`, `forgiving` or `both` (default) | `202` with the run (below). `400` is a request that cannot be run: no such Exam, a judge of the candidate's family, judge-graded Exercises and no judge, a judge or candidate that spends a Plan's quota without `confirm_quota`; `409` is another run in progress |
| `GET /exams/runs` | | `{runs}`, newest first. A run is `{id, request, status, phase, error, started, finished, hash, version, modes, planned, done, probe, current, steps, report, human_check, saved}`: `status` is `running`, `done`, `failed` or `cancelled`, `phase` `probe` or `attempts` while running, `steps` one entry per finished Attempt with how it was graded, `report` the Exam report once done (a Probe that failed has no mode and no Exercise ran) |
| `DELETE /exams/runs?id=ID` | | the run; cancelling stops the Attempt on screen, and a finished run is unchanged. `404` is an unknown run |
| `GET /exams/runs/review?id=ID&n=N` | | item N (from 0) of the run's `human_check` list with the Exercise's `instructions`, the `reference_diff`, the candidate's `diff`, how it stopped and its `grade` |
| `POST /exams/runs/save` | `{id}` | `{commit, push_error}`, as `POST /exams/reports`; `409` is a run that has no report (it failed or was cancelled) |
| `GET /exams/reports` | | `{reports}`: every saved Exam report of the Cookbook, each as `vesta exam report --json` prints it with `stale` (empty when fresh, else why not) |

`POST /exams/exercises` is `vesta exam add` without the omp session entry point: `repo` is an absolute path on this Host, and
the Exercise is verified and written to the Cookbook as the Exam's next version before the reply, which can take minutes
(`timeout`, up to 3600, bounds each build or check, 600 by default). It runs `build` and `check` as shell commands on the
Host, in a copy of the repository. `400` is a request that names no Exercise (a path that is not absolute or not a repository, a
commit that does not exist, a check with no `reference`); `422` is a start that does not build; `409` is another Exercise
under the same id.

## Forwarding to another Host

`GET|POST|DELETE /forward/{host}/{route…}` runs a control route on Fleet Host `{host}`: this Host's daemon sends the call
to that peer's endpoint with its key for it, so the CLI never reads keys. This is `--host NAME`. Only routes a peer may run
go through (the web UI's routes plus `DELETE /install` and `POST /auditions/import`); anything else is 404, and a
peer's endpoint does not serve `/forward`, so a call is never forwarded twice. A name that is this Host runs locally.

## The hint on a refused start

A start that is refused carries `hint` next to `error`, so a client can offer the step that fits:

```json
{
  "error": "start big: …",
  "hint": {"kind": "no-room", "model": "big", "reason": "needs 55 GiB RAM, has 31", "next": "…", "force": true}
}
```

| `kind` | Cause | The way out |
| --- | --- | --- |
| `no-room` | the Host lacks RAM or disk | free some, or force |
| `card-contested` | the card's free memory is short | stop the holder, or force |
| `no-gpu-sample` | the card's memory cannot be read: no sample of it and no size in the card file (no GPU, or a driver that does not answer) | `vesta doctor` names the cause; or force |
| `unmeasured` | a [Group](/docs/guides/groups/) member has no peak card memory measured on this Host, so it cannot be held to a size beside the others | run it alone once (`vesta down`, `vesta up MODEL`, one request), or force |
| `oom` | the engine ran out of GPU memory | stop what shares the card, or force |
| `image` | a Registry recipe's image is not in `images.allow` | add its repository to `images.allow`, or `allow_image` |
| `held` | `vesta free` holds the cards | `vesta free --release` |
| `kept` | the card is kept for `unit` | `vesta keep --release UNIT` |
| `not-installed` | weights, engine or image missing (`host`, `recipe` say where and what) | `vesta install RECIPE` |
| `gpu-lost` | a card fell off the bus | reboot the Host |
| `gpu-unusable` | `nvidia-smi` cannot start NVML: the kernel module and the libraries are two versions, or the driver is not loaded | reboot the Host, or reload the nvidia module |
| `timeout` | the engine did not report a loaded model in time | read the log; raise `timings.ready_timeout` |
| `stuck` | the engine would not stop | stop again |
| `retry` | the Deployment ended (claim, switch, exit, stop) | start again |

`force: true` says a forced start gets past it (on `unmeasured`, by starting the member alone), `allow_image: true` that a start allowing the image does. `next` writes each command with a `{host}` marker that a client replaces
with ` --host NAME` for a peer.

## The endpoint

The endpoint on port 7700 speaks the OpenAI and Anthropic wire formats. A Client's key goes in `Authorization: Bearer KEY`
or `x-api-key: KEY`.

| Route | What |
| --- | --- |
| `GET /v1/models`, `GET /v1/models/{id}` | the models this Host serves: its aliases that resolve on its cards, and its Pools |
| `POST /v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/classify` | OpenAI-style inference |
| `POST /v1/images/generations` | an image model: the engine profile declares `capability: "image"` |
| `POST /v1/audio/transcriptions` | a speech-to-text model (`capability: "transcribe"`); the request is `multipart/form-data` and its `model` field names the model |
| `POST /v1/messages`, `/v1/messages/count_tokens` | Anthropic-style inference |
| `POST /v1/responses` | the OpenAI Responses API |

A model that declares a `capability` answers only its own route, and every other route refuses it with a 400 that names
the right one (as these two refuse a chat model). A request names a model: an alias, a Pool or a full recipe id. The endpoint starts that model if it is not running,
forwards the request to the Host that runs it, and translates reasoning effort into the engine's
[Dialect](/docs/concepts/glossary/#dialect). Every reply carries the request's id in `X-Request-Id` and `Request-Id`; an
engine's own id is kept as `X-Engine-Request-Id`. A refused start is a 409 with `x-should-retry: false`, so the OpenAI and
Anthropic SDKs do not retry it.

Peer Hosts use `/v1/vesta/*` with the key `vesta host add` made: `GET /v1/vesta/hello` (who the Host is, its version and
cards), `GET /v1/vesta/measured` (its measured speeds), `GET /v1/vesta/weights/<org>/<repo>@<revision>/<path>` (the
verified files of its weights store, served only when `host.json` sets `serve_weights`, to peers' keys, never a Client's;
the `peers` weights source reads it), `POST /v1/vesta/choose` (`{role}`, and optionally `shape: {tools, tokens}`, the step's shape, for a Pool's step Strategy) and `POST /v1/vesta/report` (omp's
extension; a report names the call's `model`, `outcome` and tokens, the `role` it was made for, the omp `session` id and `cwd` it belongs to, the `pool` and `member`
Vesta chose and, when the owner put another model in their place, `override` as `picked` or `off`), `POST /v1/vesta/session` (`{session, cwd}`: the folder one of the calling Client's sessions runs in, which its requests with that id in `X-Session-Id` are then recorded with; 204) and `/v1/vesta/control/{route}`, which serves the web UI's control routes to another Host. Every control
route there answers with `X-Vesta-Control` so a 404 from the route is told from an older `vesta` that has none.
