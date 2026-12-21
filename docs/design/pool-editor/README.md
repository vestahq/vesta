# A visual editor and request tester for Pools

Design only: nothing here changes Go, UI or Cookbook code. The decision is [ADR 0022](../../adr/0022-pool-editor-and-explain.md)
(proposed). The owner wants a screen that makes Pools easy to understand and edit: see each Pool as a flow, and try
different kinds of requests to see where each would go and why.

Four parts, each useful alone and in this order: a dry-run route (`POST /pools/explain`), a generated flow diagram with
a request tester, then editing. Words are CONTEXT.md's (Pool, Alias, Strategy, Role, Plan, Surplus, Step, Group).

Mockups use demo Hosts only: `dev` (this Host), `dev-peer`, `dev-down`. Figures are illustrative.

## Mockups

Direction B (Basalt), 1440 and 390 px wide, dark and light, as [../ui-redesign](../ui-redesign/README.md). Every screen
exists as `SCREEN-{desktop,phone}-{dark,light}.png` in this folder. The source is `src/b.html` (`?screen=overview|edit|tester|conflict&theme=dark|light`),
written on the tokens and shell of `../ui-redesign/src/b.html`; `node docs/design/pool-editor/export.mjs` regenerates the PNGs.

| Screen | Desktop | Phone |
|---|---|---|
| Pools overview, a flow per Pool | ![overview](overview-desktop-dark.png) | [dark](overview-phone-dark.png), [light](overview-phone-light.png) |
| A Pool in edit mode | ![edit](edit-desktop-light.png) | [dark](edit-phone-dark.png), [light](edit-phone-light.png) |
| Tester, a result on the diagram | ![tester](tester-desktop-dark.png) | [dark](tester-phone-dark.png), [light](tester-phone-light.png) |
| Edit blocked by uncommitted changes | ![conflict](conflict-desktop-dark.png) | [dark](conflict-phone-dark.png), [light](conflict-phone-light.png) |

Other themes: change `dark` to `light` and back in a file name.

### 1. Pools overview (`overview-*`)

The Pools tab keeps its place (between Models and Roles) and its header. Each Pool, in place of the member list with
check lines, is a flow read left to right:

- **Request in**, a dashed node on the overview (any request) and a solid one in the tester (this request).
- **Members, in order**, each a row: rank, the Alias with its Host (or the Plan of a Provider member), its tags (chat,
  vision, context), a **chain of checks**, and the outcome (`Answers`, `Standby`, `Kept`, `Dropped` and the check that did it).
- **Checks** are chips, green or red with a word and a glyph (never colour alone), one per Strategy that has a say:
  kept, dropped (the checks after the first drop are dimmed: not reached), goes first (the accent: `Loaded`, `Group`),
  does not decide (`Context 256k`: what the member can take, which decides only for a request that needs more), or not
  known here (`Fits` on a peer: checked by the Host that serves it).
- The **winner** has the accent border, the accent line from the request, and `Answers`. The line above the flow says
  in a sentence where the next request goes and why, as today.

With no request, the request-dependent checks (Vision, Context, Step) show what each member can take instead of a verdict.
The `small` Pool shows why the list order is not the whole rule: glimmer is first, but coder-3d holds the card (loaded
beside inkling in Group `pair`) so it answers; glimmer is `Standby`.

Actions: **Test a request** (page-level, and per Pool, prefilled with that Pool) and **Edit** (per Pool, and **Edit pools**).
On a peer Host's view both stay, but Edit is hidden with a note (open decision 1).

### 2. A Pool in edit mode (`edit-*`)

One Pool at a time. The mode bar says nothing is saved; the same rows get a drag handle, Move up, Move down and Remove
(44 px targets; the buttons are the keyboard way to reorder), a lifted row while dragging and a drop line, and a `New`
badge with a dashed border on an added member. **Add a member** opens a picker of Aliases that can join (the same
Capability as the Pool: `flux-dev` is listed but disabled, "this Pool serves chat") and a second tab of Provider models
through Plans. The side panel, top to bottom:

- **Strategy · step**: Off, Shadow (`step?`), On (`step`); with it `unknown` (Keep or Drop the members without evidence),
  `min_verdicts`, and the Plan reserve switch. These are the fields of `pools.json` today, nothing more.
- **Change to vesta/pools.json**: the diff of what will be written.
- **Check**: `vesta cookbook check` run on the Catalog with this change, and a preview line from the dry run: with this
  order the next request still goes to inkling. A problem blocks Save and is shown in red with the check's own sentence.
- **After saving**: what happens on each Host (see Fleet, below).
- **Save to the Cookbook**, **Discard changes**.

The rows keep their checks live: moving glimmer above inkling changes nothing about the next request (the card holder
goes first), and the preview says so; the diagram does not pretend the order alone decides.

### 3. Tester (`tester-*`)

A page, `#view=pools&pool=auto&try=1`, linked from each Pool. On the left the request: presets (Short chat; Long-context
coding step; Image request; omp · plan; Claude Code · sonnet), the Pool, prompt tokens (a slider on a log scale and
a field), reply budget, images, tools, Harness, Role, reasoning effort, and "Ask the peers again now". **Explain** runs
it; the form also reruns it on a change after a short pause. On the right the result:

- the sentence (`inkling on dev, already loaded`) and why in one paragraph, with the shape the request was taken to be
  (class `tool-long`, no images, tools);
- the same diagram, the request node filled in, every member's chain judged for this request;
- a numbered **Why**, generated from the checks that decided (Step, Context, Loaded, the Role's Choice);
- **Now, and what happened**: pick one of the Pool's recent requests (list on the left) and its shape fills the form; the
  result is set beside what happened. Same member and different reason is shown as such, with a sentence: here
  nothing held the card at 01:52 (reason `first`) and inkling holds it now (`ready`).

The footer states it is a dry run: nothing started, loaded or recorded. On a phone the form comes first and the result
under it; the diagram's rows become cards of two lines.

### 4. Edit blocked (`conflict-*`)

The amber banner of the case that must not be hidden: `vesta/pools.json` has changes in the Cookbook that are not committed.
It shows them, and Save stays disabled until the owner picks **Include them in this commit** or leaves. Other conflicts
are below.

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
  so). Images and tools are as `needsOf` reads them. `effort` is accepted and no rule reads it (open decision 5).
- `client`: `harness` and an optional `role`; with a Role, the reply also has the Role's Choice. `client.name` may stand for a
  known Client: its Harness is used. A `peer` Harness, honoured only from a peer, makes it a forwarded request.
- `pool`: a Pool as edited and not saved (`members`, `strategies`, `min_verdicts`, `unknown`, `reserve`). Explain then
  decides over a Catalog with that entry replaced, so the editor previews before it saves.
- `fleet`: read the peers (default true). `fresh`: skip the peers' cached `GET /ps` (5 s) and `GET /status` (10 s).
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
   /pools/order` re-marshals the file today and sorts its keys, which would make a one-Pool change a whole-file diff (open decision 2).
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
| This Host's view is a peer's | Edit is hidden (open decision 1). |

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
- Recording content: the tester takes a shape, never words.
- Changing the rules themselves (the order of preference, the Fit estimate, the step classes).
- Starting a model from the tester ("try it for real"); Models has Start for that.

## Open decisions for the owner

1. **Where may Pools be edited?** Recommended: only on this Host's view of its own Cookbook, hidden on a peer's view; Pools
   are created, renamed and deleted in the file for now. A save on a peer's view would write another machine's checkout
   through `/forward`, and a Role may point at a Pool, so deleting one needs the Roles view's say first.
2. **How is `pools.json` written?** Recommended: splice only the edited Pool's entry, keeping the other entries' bytes and
   order (about a day more than re-marshalling). `POST /pools/order` re-marshals and sorts the keys, so the first edit of a
   hand-ordered file would show as a whole-file diff.
3. **Does explain use the peers' cached state?** Recommended: yes by default, the same 5 s and 10 s caches a real request uses,
   with "Ask the peers again now" for a fresh read. That is what makes the test match real behaviour; a fresh read can disagree with
   what the next request will see.
4. **Record more on each Pool request?** Recommended: add `images` and the recipe that held the card when the Pool decided
   (one column each, nullable, no backfill), plus the request id, tokens, effort and class on `GET /pools`'s recent list. Without
   them "what happened" cannot restore an image request and can only guess what held the card from the reason. Nothing
   in them is content.
5. **Show reasoning effort in the tester?** Recommended: show it, labelled "no rule reads it yet", since Dialects use it and the owner
   named it. The alternative is to hide the field until a rule reads it, which keeps the form honest but makes the owner ask where it went.

## Estimate

One engineer, working days with tests and docs; each step ships on its own.

| Step | Work | Days |
|---|---|---|
| 1. Explain route | Split the decision and add the recorder (2); route, types, allowlist, peer scope (2); `vesta pools explain`, CLI and API reference, guide (1); recorded request fields (1) | 6 (5 to 7) |
| 2. Diagram and tester | Flow from a reply, a pure function with node tests (2); Pools view integration (1); tester, presets and form (2.5); now against what happened (1); dev server, `check.mjs`, recaptured screenshots, docs (1.5) | 8 (7 to 9) |
| 3. Editing | Edit core, splice, check gate, conflicts, reload, `/pools/order` on it (3.5); candidates, `cookbook` block, `cookbook_head` (1.5); editor UI, rollout strip, conflict states (4); tests, dev server, docs (1) | 10 (8 to 12) |

About 24 days (20 to 28). Step 1 alone gives `vesta pools explain` for the owner and for agents.

## Proposed cards

Not created; one issue each, in order, with the days above.

1. **Split the Pool decision from serving.** `decide` with an optional recorder, no behaviour change; table test that `resolve` gives
   the same candidates. (2)
2. **`POST /pools/explain`.** Types, route, browser and peer allowlist, peer `scope: "local"`, the never-start test and the same-answer
   test. After 1. (2)
3. **`vesta pools explain` and its docs.** Flags for each field, text and `--json`, `cli.md`, `control-api.md`, `guides/pools.md`. After 2. (1)
4. **Record the shape of a Pool request.** `images` and `held` columns, `GET /pools` recent list gains id, tokens, effort, class. (1)
5. **Generated flow diagram in the Pools view.** The overview of the mockups from `GET /pools` and explain; node tests; phone layout. After 2. (3)
6. **Request tester.** Presets, fields, result on the diagram, Why list, now against what happened. After 2, 4, 5. (3.5)
7. **`POST /pools/edit`.** Splice, `cookbook check` gate, `base` and uncommitted-work conflicts, commit, reload; `/pools/order` on the same code. (3.5)
8. **Candidates and rollout state.** `GET /pools/candidates`, the `cookbook` block of `GET /pools`, `cookbook_head` in `GET /metrics`. After 7. (1.5)
9. **Pool editor UI.** Edit mode, picker, Strategy panel, diff, save, rollout strip, conflict states. After 5, 7, 8. (4)
10. **Docs and screenshots for the editor and tester.** `web-ui.md`, `pools.md`, recaptured `shots`. Last. (1)
