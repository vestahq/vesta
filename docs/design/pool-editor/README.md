# A visual editor and request tester for Pools

Implemented: the dry run, the graph, the scenario bar, replay and editing in place are built, and the user docs are `docs-site/.../guides/pools.md`. The decision is [ADR 0022](../../adr/0022-pool-editor-and-explain.md)
(accepted). The owner wants a screen that makes Pools easy to understand and edit: see each Pool as a flow, and try
different kinds of requests to see where each would go and why.

Three steps, each useful alone and in this order: a dry-run route (`POST /pools/explain`), one generated graph screen per Pool
with scenario controls and replay of recent requests, then editing in place on that graph. Words are CONTEXT.md's (Pool, Alias, Strategy, Role, Plan, Surplus, Step, Group).

Mockups use demo Hosts only: `dev` (this Host), `dev-peer`, `dev-down`. Figures are illustrative.

## Mockups

One screen, one Pool at a time, in direction B (Basalt), 1440 and 390 px wide, dark and light. The owner asked for a single, more
graphical screen that does everything, in place of an overview, an edit mode and a tester: the Pool is drawn exactly as it resolves
and the controls to try each situation are on the same screen. A second visual pass made it read as a flow graph, not a list of
cards with lines. The source is OpenDesign's: `src/b.html` (project `vesta-pool-editor`, briefs `src/briefs/pool-screen.md` and
`pool-screen-v2.md`, tokens and shell from `ref/b.html` of the UI redesign, as [../ui-redesign](../ui-redesign/README.md) was made).
It renders one state by `?screen=default|whatif|edit|replay|popover&theme=dark|light`; `node docs/design/pool-editor/export.mjs`
writes full-page `STATE-{desktop,phone}-{dark,light}.png` here (with reduced motion on, so the paths are fully drawn).

| State | Desktop | Phone |
|---|---|---|
| `default`: short chat, inkling lit | ![default](default-desktop-dark.png) | [dark](default-phone-dark.png), [light](default-phone-light.png) |
| `whatif`: a game holds dev's card, the winner changes to glimmer | ![whatif](whatif-desktop-dark.png) | [dark](whatif-phone-dark.png), [light](whatif-phone-light.png) |
| `edit`: an invalid change, flux-dev added | ![edit](edit-desktop-light.png) | [dark](edit-phone-dark.png), [light](edit-phone-light.png) |
| `replay`: the 01:52 request, then against now | ![replay](replay-desktop-dark.png) | [dark](replay-phone-dark.png), [light](replay-phone-light.png) |
| `popover`: inkling's checks and what-if switches | ![popover](popover-desktop-dark.png) | [dark](popover-phone-dark.png), [light](popover-phone-light.png) |

Other themes: change `dark` and `light` in a file name.

The graph and the scenario bar of step 2 are built (`internal/ui/assets/poolgraph.js`, `poolscenario.js`, `pools.js`); `built/` has their
captures from the dev server, which `scripts/uicheck.sh` writes as `pools-graph-*.png` and `pools-sheet-*.png`: `short-*` the default
request, `long-*` one that drops members, `whatif-*` a game that holds dev's card (the answer moves to glimmer), at 1440 and 390,
dark and light, and `sheet-collapsed-phone-*` and `sheet-open-phone-*` the phone's bottom sheet.
It fixes what the mockup got wrong: a drop label sits on the flat run of its own edge and no other edge runs under it; the
popover opens on the side away from the answer's path (on a phone, a sheet fixed to the bottom of the screen) and keeps
the answer and the lit path visible with the what-if switches in it; a Pool of four members is 400 px tall and the scenario bar
and a Pool of three members fit one 1440 x 900 screen; the scenario sheet of a phone is fixed to the bottom of the viewport, not in
the page flow after Recent requests. A game that holds the card also unloads what Vesta had loaded on that Host in the Pool, since the dry run
lets a loaded member keep fitting; a Group partner that really is loaded cannot be switched off, and the switch is for a member in a Group
(the reply's `group`). Replay is the step that follows.

Editing in place is built (`internal/ui/assets/pooledit.js`, `pools.js`; step 3): `built/pools-edit-{valid,invalid,conflict}-{desktop,phone}-{dark,light}.png`
are its captures, which `scripts/uicheck.sh` writes. It fixes what the mockup got wrong: the picker opens below the graph, so the answer and
the lit path stay in view; five members, the save bar and the validation line fit one 1440 x 900 screen (the check measures 680 px with
the Pool's heading at the top); and on a phone the controls are a sheet fixed to the bottom of the viewport, collapsed to the validation line,
Save and Discard, the winner sentence and the requests to try, and opened by its handle to every control. What the code settled that this page
left open:

- The editor starts from `GET /pools`' `cookbook.pools`, each entry as the file writes it (so a Provider member keeps its `surplus`); a
  Pool that block does not hold (a Registry's, or another Host's) is read-only with a sentence, and a peer's view never edits.
- Validation is `POST /pools/edit` with `dry` after every change, which takes the file's uncommitted changes as they are: only the save refuses them.
  A problem is drawn on the member it names; for a mix of Capabilities (`mixes chat models (a) with image models (b)`) on the members
  of the smaller group. The picker disables an Alias of another Capability, so such a Pool is invalid only when it already mixed, or when
  the Catalog changed under the editor.
- Reordering is a drag with the handle (a lifted node and a dashed insert line, Escape puts it back) or the Move up and down buttons, which
  keep the keyboard on the member that moved and say where it went to a screen reader.
- The strip after a save asks each Host's `GET /metrics` (`cookbook_head`, `catalog_error`, `cookbook_pull`) every 3 s for two minutes, or until
  every Host is on the commit.

### The screen

- **Compact nodes.** Each member is a small node: its rank, Host (or Plan), name and one status pill (Answers, Standby, Dropped,
  Harness only, Invalid). Its checks are a row of icon glyphs (pass, fail, goes first, info, unknown), and a Group shows as a
  linked badge ("inkling <-> coder-3d, Group pair"). The whole of each check, with its verdict and why, is in the node's popover
  (hover, focus or click).
- **Real connectors.** SVG curves fan from the request node to every member, with the order as a numbered circle at the start of each
  edge. The path the request takes (request, winner, answer) is thick, persimmon and glowing, with a slow pulse travelling along it.
  A dropped branch is thin, dashed and grey, carries the check that dropped it as a pill on the edge ("x Context 148k over 131k",
  "x Fits: a game holds dev's card"), and ends in a crossed terminal. A standby branch is dotted and labelled `standby`. A Provider
  member's edge is dashed and says "harness only": the endpoint never answers with it.
- **Layout.** Left to right: Request, members stacked, Answer. A Pool of three or four members fits one 1440 x 900 screen with
  the scenario bar; in edit mode, with an added member, the save bar and the validation line, the page is about 1200 px tall
  and the graph itself still fits.
- **The scenario bar**: presets (Short chat, Long-context coding step, Image request, omp plan, Claude Code sonnet) as a segmented
  row, a prompt slider with ticks, Tools and Images switches, Harness, Role and Effort selects, and a note that it is a dry run and
  nothing is started.
- **What-if switches in a popover on each node**: Loaded, Host down, Over pace (a Plan), Game holds the card, Group partner loaded,
  and Reset to real state. A node whose state differs from the real one shows a small accent dot. A switch changes only the state
  the dry run reads, never the Host.
- **Editing in place.** Edit auto gives the nodes a reorder handle and a remove; the dragged node is lifted with a dashed insert line
  (the buttons are the keyboard way); Add a member opens a picker of Aliases that fit (one that cannot join is disabled with its
  reason) and Provider models through Plans; the step Strategy is Off, Shadow or On. The lit path follows the unsaved Pool, because
  the dry run takes the Pool as edited. Validation is on the graph: an image model in a chat Pool turns that node red with the
  check's own sentence below, and Save stays disabled; a valid change shows `vesta cookbook check` clean and a one-line diff.
- **Recent requests** strip under the graph. Clicking one replays it: its shape fills the scenario, the graph lights the path it
  would take now, and *Then vs now* says what happened (01:52, omp plan, 148k, inkling, first that fits, loaded in 14 s) against
  what happens now (inkling, already loaded) and why the reason differs. The recorded request holds no image flag and not what held
  the card then (decision 4).
- **On a phone** the graph is vertical: the request on top, members stacked, the answer at the bottom, edges as curves down a
  left spine with the lit segment, drop labels beside the nodes. The controls are a bottom sheet with a handle: collapsed it shows
  the presets and the winner sentence, open it shows every control (`whatif` renders it open). In the mockup the sheet sits in
  the page flow after Recent requests so a full-page capture shows it; in the product it is fixed to the bottom of the viewport.

### Animation

When any control changes, the dry run re-runs and the graph redraws: each path is drawn from the request toward its member over
400 ms (a stroke reveal), the lit path last stays on screen, and a faint pulse then travels along it every 2 s, so the eye
follows the new route. Under
`prefers-reduced-motion` every path is drawn at once and nothing pulses.

Keyboard and touch: reorder and remove have buttons as well as drag; controls are 44 px; colour never stands alone (every state has a word or a glyph).

## The dry run: `POST /pools/explain`

### What it reuses

`internal/endpoint/pool.go`'s `resolve` reads the request's body into `needs`, finds the Pool's Alias members across the
Fleet (`fleet.PoolMembers`), applies the step Strategy (`stepFilter`), then `choose` → `rank` → `order`: vision, context,
Fit (`RecipeFit`), the member that holds the card (`loadedMember`, with Groups), a peer's Ready members (`peerActive`),
peers with lost cards (`dropDownPeers`). Provider members are not in it: they are judged by `roles.Checks` and
`roles.DecideStep` for a Harness's Role. Explain keeps both and joins them in one reply.

Change to the code, before the route: `resolve` becomes `needsOf(body)` followed by `decide(ctx, in, rec)`, where `in` is
(client, model, needs, shape) and `rec` is an optional recorder that `rank`, `order` and `stepFilter` write one check to
for every member and test they apply; serving passes `nil` and its output must be identical (a table test over the
existing cases). `RecipeFit` returns the reason with the bool, which is also what `GET /pools` says as `cannot_start`. Explain
calls `decide` with a recorder and nothing else; the Manager it is given has no way to start anything (the narrow
interface of what `decide` reads: `Loaded`, `Active`).

### Request

```json
{
  "model": "auto",
  "shape": {"prompt_tokens": 150000, "reply_tokens": 8192, "images": 0, "tools": true, "effort": "high"},
  "client": {"harness": "omp", "role": "plan"},
  "pool": null,
  "fleet": true,
  "fresh": false
}
```

- `model`: a Pool name, or an Alias or recipe (then one candidate, with its checks).
- `shape`: tokens are `needs.tokens` directly (a real request estimates them high from its characters: the reply says
  so). Images and tools are as `needsOf` reads them. `effort` is accepted and no rule reads it (decision 5).
- `client`: `harness` and an optional `role`; with a Role, the reply also has the Role's Choice. `client.name` may stand for a
  known Client: its Harness is used. A `peer` Harness, honoured only from a peer, makes it a forwarded request.
- `pool`: a Pool as edited and not saved (`members`, `strategies`, `min_verdicts`, `unknown`, `reserve`). Explain then
  decides over a Catalog with that entry replaced, so the editor previews before it saves.
- `fleet`: read the peers (default true). `fresh`: skip the peers' cached `GET /ps` (5 s) and `GET /status` (10 s).
- `what_if`: state to read instead of the Host's, for the scenario's toggles: per member `loaded`, `host_down`; `plan_over_pace`; `card_taken`
  (a game or another app holds the card); the Group partner `loaded`. The decision reads a state view the request overrides; it
  changes nothing on the Host.
- `scope: "local"`: only a peer may send it; see Fleet.

### Reply

```json
{
  "host": "dev", "at": "2026-12-22T01:58:03Z", "pool": "auto", "kind": "pool", "scope": "fleet",
  "needs": {"tokens": 158192, "images": false, "tools": true, "class": "tool-long"},
  "unused": ["effort"],
  "endpoint": {
    "winner": {"member": "inkling", "host": "dev", "reason": "ready", "forward": false, "load": false},
    "order": [{"member": "inkling", "host": "dev", "reason": "ready"}],
    "error": null
  },
  "choice": {"harness": "omp", "role": "plan", "member": "inkling", "model": "vesta/inkling",
             "skipped": [{"member": "claude-sonnet-5-5", "why": "plan max: ahead of Pace by 14 points"}]},
  "members": [
    {"member": "inkling", "kind": "alias", "host": "dev", "recipe": "inkling-2-mini-256k", "standing": "winner",
     "checks": [
       {"id": "served",  "strategy": "Served",  "verdict": "pass",   "needs_request": false, "why": "served by dev"},
       {"id": "step",    "strategy": "Step",    "verdict": "info",   "needs_request": true,  "why": "class tool-long; the Pool is in shadow, it drops nothing"},
       {"id": "vision",  "strategy": "Vision",  "verdict": "info",   "needs_request": true,  "why": "the request has no image"},
       {"id": "context", "strategy": "Context", "verdict": "pass",   "needs_request": true,  "why": "158k tokens of 256k"},
       {"id": "fits",    "strategy": "Fits",    "verdict": "pass",   "needs_request": false, "why": "fits on dev"},
       {"id": "loaded",  "strategy": "Loaded",  "verdict": "prefer", "needs_request": false, "why": "holds dev's card"}]},
    {"member": "glimmer", "kind": "alias", "host": "dev-peer", "standing": "dropped", "dropped_by": "context",
     "checks": [
       {"id": "context", "strategy": "Context", "verdict": "fail",    "needs_request": true,  "why": "158k tokens over its 131k"},
       {"id": "fits",    "strategy": "Fits",    "verdict": "unknown", "needs_request": false, "why": "dev-peer decides when it arrives", "source": "dev-peer"}]},
    {"member": "claude-sonnet-5-5", "kind": "provider", "plan": "max", "standing": "dropped", "dropped_by": "pace",
     "checks": [
       {"id": "plan_held", "strategy": "Plan held", "verdict": "pass", "needs_request": false, "why": "held by omp"},
       {"id": "pace",      "strategy": "Pace",      "verdict": "fail", "needs_request": false, "why": "plan max: ahead of Pace by 14 points"},
       {"id": "endpoint",  "strategy": "Endpoint",  "verdict": "info", "needs_request": false, "why": "a Provider model is called by the Harness, never by the endpoint"}]}
  ],
  "peers": [{"host": "dev-peer", "asked": ["ps", "status"], "answered": true, "age_ms": 400}],
  "notes": []
}
```

(`glimmer` and `claude-sonnet-5-5` show a subset of their checks.) Rules of the reply:

- `endpoint` is what a request naming the Pool gets. `order` is `choose`'s candidates, best first, the order the endpoint
  tries them in; `winner.reason` is `ready`, `first` or `context` as the Request record keeps it, `forward` is true for a
  member on a peer, `load` true when the answer would load it. `error` is what a real request would get when none can answer
  (`{"status": 400, "text": "pool \"auto\": no member takes images"}`): explain itself answers 200 for it, and 400 only for a
  malformed explain request.
- `choice` is present with a Role: `roles.DecideStep`'s Choice, which may be a Provider member. When it and `endpoint`
  differ, the diagram follows the Choice and a line under the sentence gives the endpoint's answer.
- `members` are in the Pool's order. `standing` is `winner`, `next` (the first fallback), `standby`, `dropped` or `kept` (a
  Provider member its Plan keeps). `dropped_by` is the id of the check that dropped it. Checks are in the order they apply
  and are all evaluated, so the diagram can show what would also drop a member.
- `verdict` is `pass`, `fail`, `prefer` (the member goes first: `loaded`, `group`, `ready_on_peer`), `info` (it does not decide
  here) or `unknown` (only another Host can say). `needs_request` tells the overview which checks to show as what the
  member can take.
- `unused` lists inputs no rule reads. `notes` are sentences for what the reply could not say (a peer that did not answer).

Check ids today: `served`, `host`, `step`, `vision`, `context`, `fits`, `group`, `loaded`, `ready_on_peer` (Alias members, from the
endpoint's decision) and `plan_held`, `ceiling`, `quota`, `pace`, `surplus`, `reserve`, `step` (Provider members, from `roles`,
with their labels as `roles.Strategy*` has them). `served` and `fits` exist as `roles.Check` already; `host`, `vision`,
`context`, `group`, `loaded` are new Checks in the endpoint's decision, named after what it does today.

When no member has the context the request needs, the members with the most stand in (`reason` `context`): their `context`
check is `fail` with `why` saying the engine decides, and they stay in `order`.

### Fleet

Explain runs on the Host the browser is on. It reads the peers as a real request would: `GET /ps` (a peer's Ready members) and
`GET /status` (lost cards), through the same caches, a peer that cannot be dialed left out and not asked again for 30 s.
For a member on a peer that `order` can reach, it sends that peer `POST /control/pools/explain` with the Alias, the same shape
and `scope: "local"`, in parallel and within the 1 s a peer's state gets, and merges the peer's `fits` and `loaded` checks
into the member (`source` names the peer). A peer that answers 404 is older than explain, and its member keeps `fits` unknown
with a note. The route is on the browser allowlist and, so the peer call passes, on `PeerRoute`; `scope: "local"` is honoured
from a peer client only, as the Pool headers are.

### What it must never do

Never start, stop or load a Deployment; never ask Berth for the card or reserve it; never write a Request, a Step, an event or a file;
never send an inference request to an engine or a peer, nor `If-Active`; never return a key. Its only effects are the ones a
request has on the read caches of peers (a fresher `GET /ps`, a peer marked down after a dial that failed). A test with a
recording Manager, Executor and Store fails on any other call; a second one compares `order` and `winner` with `resolve`'s over the
same table of states and requests.

## Editing

### Routes

- `GET /pools` gains a `cookbook` block: `{head, pools_base, dirty}`: the Cookbook's HEAD, the hash of the entry of each
  Pool as the file holds it, and whether `vesta/pools.json` has uncommitted changes.
- `GET /pools/candidates?pool=auto` lists what can join: Aliases `{alias, host, capability, vision, ctx, can_add, why}` (a member of
  another Capability, or already listed, cannot, and says why) and Provider models `{plan, model, holders, can_add, why}`.
- `POST /pools/edit`:

```json
{
  "pool": "auto", "base": "sha256:9d1f…", "dry": false, "include_local_changes": false,
  "members": ["glimmer", "inkling", "coder-3d", {"plan": "max", "model": "claude-sonnet-5-5"}],
  "strategies": ["step?"], "min_verdicts": 5, "unknown": "keep", "reserve": false
}
```

  Reply `200 {commit, push_error, problems, diff, base}`; with `dry`, no commit, the diff and `problems` only. `400
  {error, problems}` when the change fails the check, each problem `vesta cookbook check`'s own sentence (for example `pool "auto"
  (vesta/pools.json) mixes chat models (inkling) with image models (flux-dev)`). `409 {code: "stale" | "local_changes", now}`;
  `404` for a Pool this Host's `pools.json` does not hold (a Registry's: the editor shows it read-only); `503` on a Host that
  does not write its Cookbook. `POST /pools/order` stays and calls the same code.

### Writing

1. Read `vesta/pools.json`; refuse if `git status` says it has uncommitted changes and `include_local_changes` is not set.
2. Refuse if the entry of `pool` is not the one `base` hashes (someone changed that Pool: another tab, a pull). A change to
   another Pool does not conflict.
3. Replace the one entry. The other entries' bytes and order are kept (a splice, as the dialects splice a request body); `POST
   /pools/order` re-marshals the file today and sorts its keys, which would make a one-Pool change a whole-file diff (decision 2).
4. Check: load the Catalog with the new file and run `Catalog.Check()`; report the problems that were not there before the edit
   (`GET /metrics` already shows a Cookbook the Host refuses). A Catalog the Host would refuse is not committed.
5. `Drafts.Commit("vesta/pools.json", …, "Pool auto: members glimmer, inkling, …")`: commit that one path, push, rebase
   once on a rejected push. Then `Reload()`, so this Host serves the change and its explain at once (`POST /pools/order` does not
   reload today; it waits for the watcher).

### Reaching every Host

The Cookbook is one git repo, so a Pool changes on the Fleet when the commit does. The Host that saved has it at once. A peer
that sets `pull_cookbook` runs `git pull --ff-only` about every minute and its watcher swaps in the Catalog, or refuses it and
keeps the old one (the Catalog error `GET /metrics` shows). A peer without it needs a pull by hand. The side panel lists this per Host,
and after a save the same list is live: each Host's `GET /metrics` gains `cookbook_head`, so the strip says `dev: a1b2c3d`, `dev-peer:
waiting, on 77ee0f1`, `dev-down: not answering`, or the peer's Catalog error.

### Conflicts

| Case | What happens |
|---|---|
| Uncommitted changes in `pools.json` | 409 `local_changes`; the diff is shown; Include them in this commit, or leave. |
| That Pool changed since the editor loaded (another tab, a pull) | 409 `stale`; reload the Pool, show the newer list, redo the edit. Edits to other Pools do not conflict. |
| The edit fails `cookbook check` | 400 with the problems; Save is disabled while the live check says so. |
| Push rejected and the rebase conflicts, or no upstream | The commit stays on this Host: `Saved on dev, not pushed: <why>`; the strip shows the other Hosts without it. |
| A peer refuses the new Catalog | The strip shows its error; fix the Cookbook, the peer swaps in the next commit. |
| The Pool comes from a Registry | Read-only with a sentence: copy it into the Cookbook's `pools.json` to edit it. |
| This Host's view is a peer's | Edit is hidden (decision 1). |

## How a new rule enters

The diagram is a function of a member's list of checks, so it has no list of Strategies to extend. A rule is one of two kinds:
a **filter** (the check is `fail` and the member drops: vision, context, step, the Plan checks) or a **preference** (`prefer`: it
reorders: loaded, group, ready on a peer). Take "a request with images goes to X". It enters the Pool model first, not the drawing:

1. The Cookbook gets a typed Strategy for it, say an entry of `strategies` that names the member and the condition, and `vesta
   cookbook check` refuses one that names a non-member or a condition the endpoint cannot read.
2. The endpoint's decision implements it as a preference or filter and emits a Check (`id`, label, verdict, why) for each member.
   Explain, serving and `/v1/vesta/choose` all get it because they share the decision.
3. The editor's Strategy panel adds a row for it, from the same schema.

Then it appears in the diagram as one more chip on the members it touches, with no drawing change. A condition the model cannot
express is not drawn, and nothing in the editor invites drawing one.

## Out of scope

- A free-form node graph, conditional edges, and anything the endpoint cannot run.
- Creating, renaming or deleting a Pool; editing Plans, Roles, Groups or Aliases; moving a Pool between Cookbook and Registry.
- Editing from a peer's view, or one save that writes several Hosts' Cookbooks.
- Forecasting: explain says what a request does now, not what the load will do over a day.
- Recording content: the scenario takes a shape, never words.
- Changing the rules themselves (the order of preference, the Fit estimate, the step classes).
- Starting a model from the scenario bar ("try it for real"); Models has Start for that.

## Decisions

The owner accepted the recommended answer to each of the five.

1. **Where may Pools be edited?** Accepted: only on this Host's view of its own Cookbook, hidden on a peer's view; Pools
   are created, renamed and deleted in the file for now. A save on a peer's view would write another machine's checkout
   through `/forward`, and a Role may point at a Pool, so deleting one needs the Roles view's say first.
2. **How is `pools.json` written?** Accepted: splice only the edited Pool's entry, keeping the other entries' bytes and
   order (about a day more than re-marshalling). `POST /pools/order` re-marshals and sorts the keys, so the first edit of a
   hand-ordered file would show as a whole-file diff.
3. **Does explain use the peers' cached state?** Accepted: yes by default, the same 5 s and 10 s caches a real request uses,
   with "Ask the peers again now" for a fresh read. That is what makes the test match real behaviour; a fresh read can disagree with
   what the next request will see.
4. **Record more on each Pool request?** Accepted: add `images` and the recipe that held the card when the Pool decided
   (one column each, nullable, no backfill), plus the request id, tokens, effort and class on `GET /pools`'s recent list. Without
   them "what happened" cannot restore an image request and can only guess what held the card from the reason. Nothing
   in them is content.
5. **Show reasoning effort in the scenario bar?** Accepted: show it, labelled "no rule reads it yet", since Dialects use it and the owner
   named it. The alternative is to hide the field until a rule reads it, which keeps the form honest but makes the owner ask where it went.

## Estimate

One engineer, working days with tests and docs; each step ships on its own. The single graph screen needs the what-if state in
the dry run and a graph component, so steps 1 and 2 grow against the earlier three-view design.

| Step | Work | Days |
|---|---|---|
| 1. Explain route | Split the decision and add the recorder (2); route, types, allowlist, peer scope (2); `what_if` state override and `pool` override (1.5); `vesta pools explain`, CLI and API reference, guide (1); recorded request fields (1) | 7.5 (6 to 9) |
| 2. Graph, scenario bar, replay | Graph component: nodes, connectors, lit path, edge labels, vertical phone layout, node tests (4); scenario bar, presets, what-if toggles, live re-run, phone bottom sheet (3); recent strip and Then vs now (1.5); dev server, `check.mjs`, recaptured screenshots, docs (1.5) | 10 (8 to 12) |
| 3. Editing in place | Edit core, splice, check gate, conflicts, reload, `/pools/order` on it (3.5); candidates, `cookbook` block, `cookbook_head` (1.5); drag, add, remove, Strategy, validation on the graph, save bar, rollout strip (5); tests, dev server, docs (1) | 11 (9 to 13) |

About 28 days (23 to 34). Step 1 alone gives `vesta pools explain` for the owner and for agents.

## Proposed cards

Not created; one issue each, in order, with the days above.

1. **Split the Pool decision from serving.** `decide` with an optional recorder, no behaviour change; table test that `resolve` gives the same candidates. (2)
2. **`POST /pools/explain`.** Types, route, browser and peer allowlist, peer `scope: "local"`, `pool` and `what_if` overrides, the never-start test and the same-answer test. After 1. (3.5)
3. **`vesta pools explain` and its docs.** Flags for each field, text and `--json`, `cli.md`, `control-api.md`, `guides/pools.md`. After 2. (1)
4. **Record the shape of a Pool request.** `images` and `held` columns, `GET /pools` recent list gains id, tokens, effort, class. (1)
5. **Pool graph.** Nodes, connectors, lit path and edge labels from an explain reply, phone layout, node tests. After 2. (4)
6. **Scenario bar and what-if.** Presets, fields, per-member toggles, live re-run, bottom sheet. After 5. (3)
7. **Recent strip and Then vs now.** After 4, 5. (1.5)
8. **`POST /pools/edit`.** Splice, `cookbook check` gate, `base` and uncommitted-work conflicts, commit, reload; `/pools/order` on the same code. (3.5)
9. **Candidates and rollout state.** `GET /pools/candidates`, the `cookbook` block of `GET /pools`, `cookbook_head` in `GET /metrics`. After 8. (1.5)
10. **Edit in place on the graph.** Drag, add, remove, Strategy, validation on nodes, save bar, rollout strip, conflict states. After 5, 8, 9. (5)
11. **Docs and screenshots.** `web-ui.md`, `pools.md`, recaptured `shots`. Last. (1.5)

