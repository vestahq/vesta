---
title: "Pools"
description: "A model name that stands for an ordered list of members, resolved at each request."
sidebar:
  order: 5
editUrl: false
---
A Pool is a model name that stands for an ordered list of members: Aliases, or a Provider's models through a Plan (see
[Plans](/docs/guides/plans-and-roles/#plans)). The Cookbook keeps it in `vesta/pools.json`, e.g. `{"auto": ["inkling", "caveling", "qwen"]}`; ADRs [0011](/docs/adr/0011-pools-prefer-the-deployment-that-holds-the-card/)
and [0012](/docs/adr/0012-pools-resolve-across-the-fleet/) have the why. A request to a Pool goes to one of its
members, on whichever Host of the Fleet serves it:

- Members that cannot take the request drop out: a request with an image needs vision, and its prompt and reply budget,
  estimated high from the body, must fit the member's context.
- If the Deployment that holds this Host's card, Ready or still loading, is one of the members left, it answers (unless the Pool
  [counts the other Hosts' too](#going-to-a-member-loaded-on-another-host)). When a
  [Group](/docs/guides/groups/) keeps several members loaded, the first of them in list order answers. A Pool can opt out
  of this and [follow its list order](#following-the-list-order) instead.
- Otherwise, if one of them is Ready on a peer, the request goes there; one still loading on a peer does not count,
  since vLLM may take minutes where a load here takes seconds. The Host asks the peer's `GET /ps` at that moment (1 s
  at most), and the peer serves it only if the member still holds its card, else answers 409 and loads nothing. A peer
  that does not answer is not asked again for 30 s.
- Otherwise the first member left in list order loads on this Host, or on a peer when no member here takes the
  request. A member a Host cannot start (not installed, no room) is skipped for the next.
- An image with no member that has vision is a 400. A prompt no member's context seems to fit goes to the members with
  the most context, chosen among them by the rules above, and the engine decides.

A Pool is offered on every Host where some member runs on some Host of the Fleet, and Harness sections list it with
vision if any member has it, the largest context and every effort level of its members. `vesta cookbook check` refuses a
Pool named like an Alias or recipe, a string member that is not an Alias, and chat models mixed with others. An older
`vesta` on a peer would ignore the "only if it holds the card" header and load the member.

A member may also be a Provider's model through a Plan (see [Plans](/docs/guides/plans-and-roles/#plans)), written as an object; such members are for
the Roles of the Harnesses that hold the Plan, never served by the endpoint, so a Pool of only those is not offered:

```json
{
  "default": [{"plan": "max", "model": "claude-opus-5-5", "surplus": true}, {"plan": "max", "model": "claude-sonnet-5-5"}],
  "plan": {"members": [{"plan": "max", "model": "claude-opus-5-5"}], "reserve": true}
}
```

`surplus` keeps a member only while its Plan has a Surplus, and `reserve` lets the Pool spend the last 10 % of a Plan's
week, which every other Pool leaves to it until the last day. A Provider member whose Plan has a key is refused for
now: Vesta serves no keyed Plan yet. A Cookbook with Provider members needs this `vesta` on every Host, since an older
one cannot read them.

### Choosing by what the step asks

A Pool may carry the *step* Strategy, which keeps the members fit for what each request asks. The endpoint classifies a
request by its shape, never its words: `tool` when it offers tools, else `reply`, and `short` below 100,000 tokens
of context, else `long`: `tool-short`, `tool-long`, `reply-short`, `reply-long`, the groups an Audition samples. A member is
*unfit* for a class when its saved Audition has at least `min_verdicts` judged pairs in that group and tied or won
under 70 % of them; *fit* when it tied or won at least 70 %, or when a passing Exam covers it (an Exam judges whole tasks,
so it fits every class). With less evidence a member is *unknown*. The Strategy drops only unfit members, and unknown
ones too when `unknown` is `"drop"`. The Pool's own order still decides among those left, and a Pool never ends up
empty: if every member would be dropped, all stay and the request's record says `none-fit`.

```json
{
  "auto": {"members": ["inkling", "coder-3d"], "strategies": ["step"], "min_verdicts": 5, "unknown": "keep"}
}
```

`strategies` is `["step"]`, or `["step?"]` for *shadow*: it classifies and records what it would drop, and drops
nothing. Start in shadow, read `vesta pools`, then switch it on. `min_verdicts` defaults to 5 and `unknown` to `"keep"`. The
omp extension asks `POST /v1/vesta/choose` with the step's shape too, so a Role's Choice (Provider members included)
goes through the same test. Each request's record keeps its class and the members dropped (`?` before them in
shadow), and `vesta pools` and the Pools view show, per member and class, what the evidence says, and per class
the requests seen, those rerouted and how both ended (ok, error, cancelled).

### Going to a member loaded on another Host

A Pool goes to the member loaded on the Host that got the request, and looks at the other Hosts only when none is. So a small
model on your laptop answers there even while the big one is loaded on the workstation. With the *fleet* Strategy a loaded
member counts the same on any Host, and the first loaded one in the list answers.

```json
{
  "auto": {"members": ["inkling", "coder-3d", "caveling"], "strategies": ["fleet"]}
}
```

In the web UI it is *Goes first: First loaded in the Fleet* on the Pool's [editor](#edit-a-pool-in-the-web-ui). Off unless you
add it, since the text of such a request goes to the other Host.

- It loads nothing that the Pool would not load without it: it only chooses among the members that are loaded.
- When the other Host is off, slow to answer or no longer has the member loaded, the one loaded here answers. Learning that takes
  300 ms at most, or up to 8 s when the other Host goes silent just after it took the request.
- How busy the other Host is does not count. List a member first only if you would rather wait for it than use the next.
- It goes with `step`, and not with `order`, which goes by the list whether or not a member is loaded.
- Every Host needs a `vesta` that knows it before you commit the Pool: an older one refuses the whole commit.

### Following the list order

A Pool goes to the member that is already loaded, so a Pool of two models that cannot be loaded together keeps answering with
whichever one everything else uses. With the *order* Strategy the list decides instead: the first member that can take the
request and can answer does, even if that means switching the card from a later one.

```json
{
  "local-smart": {"members": ["inkling", "caveling"], "strategies": ["order"]}
}
```

In the web UI it is *Goes first: First in the list* on the Pool's [editor](#edit-a-pool-in-the-web-ui). It goes with
`step` (`["step", "order"]`): that one drops the unfit members, then the order picks among the rest. Off unless you add it.

**When the first member cannot answer, the next does, and the Client sees no error.** That is when it does not fit, is not
installed or its Host is down; when a game's claim, a [Keep](/docs/guides/run-models/) or `vesta free` has the card; and
when its engine fails to load. If the card has no member that may start, as with `vesta free` and every member on that
Host, the request gets the 409 any Pool gives.

**What a switch does, and how often:**

- Fit judges the room there is once the loaded model is gone, not what is free now, and the room must have been there on most of
  the readings of the last 10 seconds. A member that is loaded keeps answering
  even if other programs have since taken memory it would need to start.
- It waits for the requests running on the loaded model, for up to 1 minute (or `timings.switch_wait`, when that is shorter),
  and never cuts one off. If they do not end, nothing is stopped and the loaded model answers.
- If the new model fails to load, the one it replaced is loaded again at once. The next try waits 10 minutes, then 20, 40
  and so on up to 2 hours while it keeps failing. After an out-of-memory it also waits until other programs hold
  512 MiB less than they did.
- If the Client leaves once the old model is being stopped, the switch goes on and the new model loads.
- A member takes the card this way at most once every 10 minutes, counted from its last start, even when the card is empty. So
  a Client that keeps asking for the later member by name gets it, the Pool answers with it too for the rest of those 10
  minutes, and the two do not trade the card at every request. The same goes for a request that only the later member can
  take, such as an image or a long prompt: it switches the card, and the first member has it back after those minutes.
  With two members that is at most one load of each per 10 minutes over time, though three can fall within one stretch of 10
  minutes.

Each Host keeps these limits for its own card, whichever Host was asked. `vesta pools explain` says when one applies and until
when, on the member's *Order* check, and `vesta down MEMBER` (or a restart of `vesta serve`) forgets them. The request that
causes a switch waits for the load.

**Update every Host before you add it.** A `vesta` that does not know the Strategy refuses the whole Cookbook commit and
stays on the one it had. A peer on an older `vesta` is never asked to switch: its members count only while they are loaded.

When the saved Auditions and Exams favour another order of a Pool's members (those fit for the most classes first, ties
in your order), `vesta pools` adds an advice line and the Pools view offers *Apply proposed order*, which shows the
change and, once confirmed, rewrites `vesta/pools.json` in the Cookbook and commits it. [Edit a Pool](#edit-a-pool-in-the-web-ui) changes anything else.

The Pools view (`#view=pools`, and `&pool=NAME` for one Pool, which the Pool tag of a request in Recent requests links to)
shows what each Pool decides, over the last 7 days and across the Fleet. All of it is what Vesta already records or
computes from the Cookbook, the Plans' readings and the Fit; `GET /pools` carries it. Per Pool it shows:

- a graph of where a request goes, drawn from the dry run of [`POST /pools/explain`](/docs/reference/control-api/): the
  request on the left, a small node for each member in the Pool's order, the answer on the right. A numbered curve runs
  from the request to every member. The path the request takes is thick and orange and pulses; a member the Pool drops
  hangs on a thin dashed grey curve with the check that dropped it as a pill on that curve ("✕ Context: ...") and a crossed
  end; a member that waits is dotted (*standby*); a Provider member is *harness only*, because the endpoint never calls a
  subscription. A node shows its rank, where it runs (the Host, or the Plan), one status (*Answers*, *Next*, *Standby*,
  *Dropped*, *Harness only*) and a glyph for each check: ✓ passes, ✕ fails, ↑ goes first, i does not decide here, ? only
  another Host can say. A Group links its members in a badge. Hover, focus or click a node to read every check with its
  reason, and what the node answered over 7 days; the popover opens on the side away from the answer's path. On a phone
  the graph runs down a spine and a tap opens the checks in a sheet at the bottom of the screen;
- the request it tries, in a bar above the Pools: a preset (*Short chat*, *Long-context coding step*, *Image request*,
  *omp plan* or *Claude Code sonnet*) or the controls it sets: a prompt-size slider from 1k to 256k tokens, *Tools* and
  *Images* switches, the Harness and Role that ask (a Role is asked only of a Pool it points at, and *Endpoint* asks with
  none) and the reasoning effort, which is labelled *no rule reads it yet* because the endpoint ignores it. Any change
  asks every Pool again, once you pause, and the new path is drawn over the old. *Ask the peers again now* skips the
  cached state of the other Hosts for that run. It is a dry run on this Host: nothing is started, loaded or recorded. On a
  phone the bar is a sheet fixed to the bottom of the screen: collapsed it shows the presets and the sentence that says
  what answers, and its handle opens every control;
- what-if switches in each node's popover, to see what the Pool would do in a situation the Host is not in: *Loaded*,
  *Host down*, *Over pace* (a Provider member whose Plan is ahead of Pace), *Game holds the card* (something outside Vesta
  holds this Host's card, so what it had loaded is gone) and *Group partner loaded*. A node whose state you set away from
  the real one has a dot, the Pool says its graph is a what-if, and *Reset to real state* (on the node, or under the
  graph for the whole Pool) puts it back. A switch changes only what the dry run reads, never the Host, and nothing is kept
  when you leave the page;
- a strip of the Pool's recent requests under its graph. Choose one to replay it: its recorded size, effort and image count
  are tried on the Pool now, the graph lights the path it would take, and *Then vs now* sets the member and reason the Pool
  recorded (and what held the card then, when that was kept) against the member the dry run answers with, in one sentence
  on why they differ. *Back to now*, or any change to the request above, clears the replay;
- what every check says of each member, in the node's popover, in the order they apply: *Served* (some Host of the Fleet
  serves the Alias), *Fits* (the Fit verdict on that Host), and for a Provider member *Plan held* (which Harnesses hold
  the Plan), *Ceiling*, *Quota*, *Pace*, *Surplus* and *Reserve*;
- how many requests each member answered, and why (`ready`, `first`, `context`), in the popover;
- who sends to the Pool: each claimed Role that points at it, with the member the Strategies keep for that Harness and the
  share of its steps over 7 days that Vesta chose and you kept, and the Clients that asked, with the Host that
  forwarded them;
- what the Harnesses' steps said of each member (see below), in the popover;
- its newest requests, with the reason recorded.


<figure class="vesta-shot"><a href="/docs/shots/pools.png"><img class="shot" src="/docs/shots/pools.png" width="1070" height="1107" alt="The Pools view: the scenario bar with its presets and controls, and the auto Pool drawn as a graph from the request to the answer, the path the request takes lit and the members it drops hanging on dashed curves with the check that dropped each, then who sends to it and its newest requests" loading="lazy" decoding="async"></a></figure>

A replayed request: the strip of recent requests, the graph lit for the path it takes now and *Then vs now* beside what the Pool recorded.

<figure class="vesta-shot"><a href="/docs/shots/pools-replay.png"><img class="shot" src="/docs/shots/pools-replay.png" width="1084" height="1176" alt="The auto Pool with a recent request replayed: the graph lights the path that request would take now, and Then vs now sets the member and reason recorded against the member that answers today and says why they differ" loading="lazy" decoding="async"></a></figure>

`vesta pools` shows each Pool across the Fleet over the last 30 days (`--since 7d` or `--since 12h` for another
window), asking each peer: its members in order with the Host that serves each, their speed, how many of the Pool's
requests each answered and why (`ready` without a switch, `first` or `context` with a load), how many times each
loaded on its Host whoever asked, the switches the Pool would have avoided per client (requests that named a member's
Alias and switched a card away from another member that takes what they needed), advice such as a later member on the
same Host that is faster and takes everything the first does, and the peers it could not reach. A Pool that follows its
order says so, and has neither avoided switches nor that advice.

## Edit a Pool in the web UI

The Pools view edits a Pool where it is drawn. **Edit NAME** on a Pool gives its nodes a handle, a remove button and Move up
and Move down; one Pool is edited at a time. It appears only on a Host's own view and only for a Pool that Host's
`vesta/pools.json` holds. A Pool that comes from a Registry is read-only, with a sentence that says to copy it into the
Cookbook's `pools.json`, and a peer's view never edits.

- **Reorder** by dragging a node by its handle (it lifts, and a dashed line shows where it lands; Escape puts it back), or
  with Move up and Move down, which keep the keyboard on the member that moved and say where it went.
- **Add a member** opens a list below the graph: the Aliases some Host of the Fleet serves, with the Host and Capability,
  and the Provider models of the Plans. One that cannot join is disabled with its reason: it is already a member, it is
  of another Capability than the Pool's, or its Plan has a key.
- **Goes first** is *The loaded one*, *First loaded in the Fleet*, the fleet Strategy ([Going to a member loaded on another
  Host](#going-to-a-member-loaded-on-another-host)), or *First in the list*, the order Strategy ([Following the list
  order](#following-the-list-order)).
- **Step Strategy** is *Off*, *Shadow* or *On*; Shadow and On also show what a member with no evidence does (*Keep* or
  *Drop*) and how many judged pairs a group needs ([Choosing by what the step asks](#choosing-by-what-the-step-asks)).
- **The graph follows the change.** The path lit is the one the Pool as edited takes, so you see where a request goes
  before you save anything, and the scenario bar and the what-if switches still work on it.
- **The check is on the graph.** After each change the Pool is checked as `vesta cookbook check` would check it. A problem is
  written under the graph, in the check's own sentence, and drawn on the member it names (an image model in a chat Pool turns
  that node red). Save stays off while there is one. A clean change says so, with how many lines of `vesta/pools.json` it
  changes, and *Show the diff* opens that change. *Discard* drops it. On a phone the controls are a sheet fixed to the
  bottom of the screen: collapsed it keeps the check, Save and Discard and the winner sentence, and its handle opens the rest.

<figure class="vesta-shot"><a href="/docs/shots/pools-edit.png"><img class="shot" src="/docs/shots/pools-edit.png" width="1084" height="1360" alt="The auto Pool being edited: its nodes with handles and Move and remove buttons, glimmer moved to first place, Goes first on The loaded one and the step Strategy On, the line that vesta cookbook check is clean with one line changed, Save and Discard, and the diff of vesta/pools.json" loading="lazy" decoding="async"></a></figure>

**Save** replaces that Pool's entry in the Cookbook's `vesta/pools.json` and leaves every other entry as it was, commits the
file, pushes it and loads the Cookbook on this Host at once, so this Host serves the new Pool and its dry runs answer for
it from then on. It is `POST /pools/edit` ([control API](/docs/reference/control-api/#post-poolsedit)), the one `vesta`
code that *Apply proposed order* uses. Two cases stop it before it writes, and the screen says which:

- **`vesta/pools.json` has changes that are not committed** (you edited it by hand). The screen shows git's diff and offers
  *Include them in this commit* or *Leave them, keep editing*.
- **The Pool changed since you opened it** (another tab, or a pull). The screen shows the Pool as it is now; *Reload* it and
  redo the change. A change to another Pool does not count.

A push that fails (no upstream, a remote that refuses, a rebase that conflicts) leaves the commit on this Host, and the
screen says `Saved on this Host, not pushed` with the reason.

### What happens on every Host

The Cookbook is one git repo, so a Pool changes on the Fleet when its commit arrives, not when you press Save. The Host
that saved has it at once. A peer whose `host.json` sets [`pull_cookbook`](/docs/reference/settings/) pulls about every
minute and swaps in the new Catalog, or refuses it and keeps the old one; a peer without it has the commit when you pull in
its Cookbook. After a save, a strip under the graph asks each Host's `vesta metrics` every 3 seconds for two minutes, or until
every Host is on the commit, and says for each one:

- `dev: 7a4489a`, the Host is on the commit;
- `dev-peer: waiting, on 1b808a4`, it still has the old one (with why its pull failed, when it did);
- `dev-peer: refuses the new Cookbook: ...`, its Catalog error, which you fix in the Cookbook and the next commit replaces;
- `dev-down: not answering`, or `dev-old: older vesta, cannot say`, a Host whose `vesta` predates the report.

<figure class="vesta-shot"><a href="/docs/shots/pools-saved.png"><img class="shot" src="/docs/shots/pools-saved.png" width="1084" height="1256" alt="The auto Pool after Save: a strip under the graph says Saved with the commit, that dev is on it, dev-peer is waiting on the old commit, dev-old is an older vesta that cannot say and dev-down is not answering" loading="lazy" decoding="async"></a></figure>

## Where would a request go?

`vesta pools explain` is a dry run: it asks where a request of a given shape would go right now, and shows every check
behind the answer. It runs the endpoint's own decision over the state the Fleet is in, so it says what the next such request
would do, and it starts, stops and loads nothing. You give the Pool (or an Alias or recipe) and the shape of the request, never
its words:

```
$ vesta pools explain auto --prompt-tokens 150000 --reply-tokens 8192 --tools --harness omp --role plan
auto, a Pool, on dev at 2026-12-22 22:40, reading the Fleet
request: 158k tokens, tools, no image, step class tool-long

answer: inkling on dev (first: the first in order that fits; it would load)
choice: omp Role plan uses vesta/inkling: a Fleet model
  skipped max:claude-opus-5-5: plan max: ahead of Pace by 14 points
  skipped codex:gpt-5-codex: omp does not hold plan codex

members, in the Pool's order
 1  inkling [winner] on dev, recipe inkling-2-mini.256k
      pass    Served    served by dev
      info    Loaded    does not hold this Host's card
      pass    Context   about 158192 tokens of its 262144
      pass    Fits      fits on this Host
 2  glimmer [dropped by context] on dev-peer, recipe glimmer-9b.128k
      pass    Served    served by dev-peer
      fail    Context   about 158192 tokens, over its 131072
 3  max:claude-sonnet-5-5 [dropped by pace] Provider model through plan max
      pass    Plan held held by omp
      fail    Pace      plan max: ahead of Pace by 14 points
      info    Endpoint  a Provider model is called by the Harness, never by the endpoint
```

(The example leaves out most checks: the command lists every check of every member, then the peers it read and what the verdicts mean.)

Read it from the top. The **answer** is the member a request that names the Pool gets: where it runs, the reason the
Request record would keep (`ready`, `first` or `context`, as in the table of `vesta pools`), whether the request is
forwarded to a peer and whether the answer would load the model; the lines after it are the fallbacks, in the order the
endpoint tries them. With `--harness` and `--role` the **choice** is what that Harness's Role would use, which may be a
Provider model the endpoint never answers with; it names the members it passed over and why. Below, each member in the
Pool's order is `winner`, `next`, `standby`, `dropped by CHECK` or `kept` (a Provider member its Plan keeps), with every check
made of it (a Pool that follows its order has one more, *Order*): `pass`, `fail` (it drops out), `prefer` (it goes first), `info` (the check does not decide here) or `unknown`
(only another Host can say, as with the Fit of a member on a peer, which that peer judges when the request arrives). All
checks are made for every member, so a dropped member also shows what else would have dropped it. A request the Pool would
refuse, such as an image with no member that has vision, prints the status and text a real request would get.

Try a situation the Host is not in with the what-if flags, which change only what the dry run reads:

```
vesta pools explain auto --prompt-tokens 1000 --card-taken            # a game holds this Host's card
vesta pools explain auto --prompt-tokens 1000 --loaded glimmer        # glimmer holds its card
vesta pools explain auto --host-down glimmer --images 1               # its Host cannot take an engine
vesta pools explain auto --over-pace max:claude-sonnet-5-5 --harness omp --role plan
vesta pools explain auto --pool-file edited.json                      # a Pool as edited and not saved
```

By default it reads the peers as a real request would, from the state they reported up to 5 seconds ago (what runs) and
10 seconds ago (lost cards), so its answer matches the next request; `--fresh` asks them again now, and `--local` reads this Host
alone. `--json` prints the reply of [`POST /pools/explain`](/docs/reference/control-api/#post-poolsexplain), for a script or an
agent. `--effort` is accepted, and the output says that no rule reads it yet.

## Was Vesta's choice right?

Vesta's purpose is that you stop choosing models by hand, so it measures how often its choice stood. omp's
extension reports every call as a **Step** (never its content): the Role it was made for, the Pool member Vesta chose for
it and what happened. `vesta pools` (and `GET /pools`, with `--json`) show, per Pool member over the window:

- `STEPS`: the calls the member answered;
- `OVERRIDES`: steps where you put another model in its place (omp's `/model`, `--model`, or `/vesta off`; the call
  is then no use of the member, and counts only here);
- `CANCELS` and `ERRORS`: of its steps, those that ended cancelled or failed;
- `RETRIES`: of its steps, those cancelled or failed that the same Client tried again, for the same Role, within a
  minute (a step that began before the first ended, a parallel subagent's, is not a retry).

Per Role that points at the Pool, `kept` is the headline: of the Role's steps over the last 7 days (whatever the
window), the share that Vesta chose and you kept, that is not overridden, cancelled or retried. Steps Vesta made no
choice for (it did not answer) count in the total and not as kept. The Pools view shows the same beside each Role and
under each member. Only calls an omp session reports are steps, so a Client that just sends to a Pool (Claude Code,
OpenWebUI) has none; the Fleet's numbers are the Hosts' summed.
