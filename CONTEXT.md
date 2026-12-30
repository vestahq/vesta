# Vesta

A personal control plane for running local AI models on one's own machines: it knows the machines, the inference
engines and the recipes that work on them, and owns the record of what ran and how it behaved. Recipe vocabulary
follows [local-ai-registry](https://github.com/sybil-solutions/local-ai-registry) so recipes move between the two
without translation.

## Language

### Catalog

**Registry**:
A public catalog of cards, engine profiles, launches and proven recipes in local-ai-registry's format. Vesta only reads
it and writes to it only when a person publishes a proven recipe. Two are public: the Vesta Registry and Sybil's,
[local-ai-registry](https://github.com/sybil-solutions/local-ai-registry), the broad one. A Host may name several, in
order, each with a name (the Source of its recipes) and a role: `upstream`, someone else's, whose launches are untrusted
until the image allowlist passes, or `own`, the owner's, which is trusted like the Cookbook. The first to hold an id
keeps it.
_Avoid_: hub, upstream catalog

**Vesta Registry**:
The small Registry the Vesta project keeps (`vestahq/recipes`): one tested first model per Machine class, with the card
files, engine profiles and launches it needs, in Sybil's format so a recipe moves either way unchanged. A Host reads it
after the Cookbook and before Sybil's Registry, and ADR 0025 says what qualifies a recipe for it. `vesta init` fetches it beside
Sybil's and lists it first; a second run adds it to a `host.json` whose `registry` is still the one directory init wrote.
_Avoid_: official catalog, starter pack, the recipes repo

**Machine class**:
A vendor and a memory size (Apple Silicon with 24 GB, NVIDIA with 16 GB), or a CPU, for which the Vesta Registry keeps
one first model. It reaches a Host through the Host's card: the recipe is proven on the class's reference card, its
slowest common one, and copied onto each other card of the class.
_Avoid_: tier, hardware profile

**Cookbook**:
The git repo of one owner (a person or a team), in the Registry's layout, holding what that owner's Hosts share: cards,
engine profiles, recipes, drafts, launches, aliases, Pools and Plans, including what the Registry's schema cannot hold.
It is private by default; `vesta cookbook init` creates one. It wins over every Registry when ids clash.
_Avoid_: recipes repo, config repo

**Card**:
A GPU model with its memory and how a program recognizes it (an RTX 5090 32 GB), not one physical board in one machine.
Every Apple Silicon Mac is a Card by its chip and memory (`apple-m6-24gb`), whether a card file names it or not, and it
takes the recipes of its chip with less memory (an M6 with 24 GB those of the M6 with 16 GB), Fit saying whether they fit.
_Avoid_: GPU model, SKU

**GPU memory**:
What a Host calls the memory of its card when that memory is the RAM too (a Mac; a Card of vendor `apple` or on the
`metal` backend); every other Host says VRAM. On a Mac it is a policy, not a size: the **limit** macOS lets the GPU take
(`gpu.memory_limit`, else `sysctl iogpu.wired_limit_mb`, else two thirds of the RAM up to 32 GB and three quarters
above), and the rest of the RAM is not GPU-addressable. A recipe's GPU memory is its weights and the KV cache of its
context, which can be as large as the weights. GPU memory and RAM are one pool, so Fit also sums a recipe's GPU and
host-RAM needs against the RAM less the **reserve** (`gpu.reserve`). Storage and wire names stay `vram_*`.
_Avoid_: VRAM (for a Mac), shared memory

**Engine profile**:
A template for starting one inference engine: how it is launched, its arguments, environment, port and the defaults a
recipe may change; either a pinned container image or a native launch on the machine itself.
_Avoid_: backend, server preset, engine config

**Native engine profile**:
An engine profile that runs directly on a Host rather than in a container, pinned by the digest of its launch, which
includes the engine binary's hash. Basalt, the author's self-built llama.cpp, is one. Its command may hold `${setting}`
placeholders like a container template's arguments; that form is Vesta's, not yet the Registry's.
_Avoid_: host profile (the registry's word, which clashes with Host)

**Recipe**:
Weights pinned to a commit, an engine profile, the settings that differ from its defaults, the card it targets, and its
proofs. A recipe with a passing proof is proven; only proven recipes are published.
_Avoid_: template, preset, formula, config

**Draft**:
A recipe with no passing proof yet: written or imported by hand, deployable, never published.
_Avoid_: unproven recipe, WIP recipe

**Adapter**:
A LoRA adapter a recipe applies over its weights: other weights pinned to a commit and the file or directory in them
to load. Only a container engine profile that says how to load one (its adapter arguments) runs it; Vesta's own
extension of the recipe.
_Avoid_: LoRA recipe, fine-tune (a fine-tune is its own weights)

**Proof**:
The record of one validation run of a recipe: when, on what, which gates it passed, and its measured speed.
_Avoid_: benchmark, test result

**Audition**:
A blind comparison of a candidate model with the model a Role uses now, on that Role's own past requests or, for a Role
that works as an agent, on tasks with checks; it records how often the candidate ties or wins, its speed, and the
subscription quota it would save. Unlike a Proof, it says whether a model is good enough for a kind of work.
_Avoid_: eval, benchmark, trial, tasting

**Audition Sample**:
One step a Role's model took in an omp session, kept with the conversation before it, so that a candidate can be
asked for the same step and a judge can compare the two answers. Not a Hardware sample; the Go type is `audition.Sample`.
_Avoid_: Sample on its own, case, example, test item

**Audition verdict**:
The judge's call on one pair of answers to an Audition Sample, the candidate's and the reference's, seen blind as A and
B: the candidate wins, the reference wins or they tie. The last one on a pair counts. Not a Fit verdict; the Go type is
`telemetry.Verdict`.
_Avoid_: Verdict on its own, rating, score, vote

**Exam**:
The main evidence for a model joining a Role's Pool: a Probe, then Exercises built from the owner's merged commits or
added by hand, each run in the Role's Harness as three Attempts and graded by the Exercise's tests or by a judge of
another family. Its Exam report gives completion, tool-call accuracy, silent stops, time and cost per solved task
(GPU-seconds for a local model). Online, `vesta exam calibrate` marks a passed report `contested` when its member's Steps
are mostly overridden, cancelled or retried, and `vesta exam propose` lists failed sessions that could become Exercises.
Unlike an Audition it judges whole tasks, not single steps. An Exam is frozen by a content hash; adding or removing an
Exercise makes its next version, and reports compare only within one. Go package `internal/exam`.
Status: the Probe, the builder of Exercises, adding your own, the Attempt runner, grading, the saved and staleness-checked
report with its status in `vesta roles` and `vesta pools` against the Role's Bar, calibrate, propose and the web UI's run
all exist. An Exam advises and warns; it never edits a Pool.
_Avoid_: eval, benchmark, trial, tasting

**Exercise**:
One task of an Exam: a repo at a parent commit, the instructions (a merged PR's title and body, or what the owner wrote)
and a check, which is the tests the merge added, or the command the owner gave, or else a judge against the reference
diff. Found in the history by `vesta exam build`, or added by the owner from a commit, a pull request, an omp session or
a task written by hand (`vesta exam add`).
_Avoid_: case, test item

**Attempt**:
One run of one model on one Exercise in a clean checkout, in a jail that shows it none of the owner's files (Linux,
bubblewrap; ADR 0024).
_Avoid_: try, run

**Grade**:
The verdict on one Attempt: solved (1), partial (0.5, a judge's word) or failed. It comes from the Exercise's check run
on the Attempt's diff with the merge's test files, or, where there is none, from a judge of another family than the
candidate (`accept`, `partial`, `fail`, one sentence). `vesta exam grade` also lists the Attempts a human should check: a
failed check the judge would accept, an ungraded Attempt (the judge's answer was invalid twice) and 3 random
judge-graded ones.
_Avoid_: score

**Bar**:
What a candidate's Exam report must show to be evidence for a Role's Pool: its Probe passed, its silent-stop rate at
most one limit and its completion rate at least a share of the reference's (the model the Role uses now), kept in the
Exam's `bars.json`. Cost per solved task orders the members that pass; it never excludes one. A failed Bar only warns.
_Avoid_: threshold, gate

**Probe**:
The one-minute tool-call check that gates an Exam: 20 scripted single turns with tools, strict pass or fail on tool-call accuracy (at least 90 %) and silent stops (none: a turn that ends with neither text nor a call); `vesta exam probe`. Not a Proof.
_Avoid_: smoke test

**Launch**:
A start frozen exactly as it was validated: the fully rendered command, image or binary, inputs and environment.
_Avoid_: command, run script

### Running

**Host**:
One machine Vesta manages (alpaca, vicuna, guanaco in the examples), with its cards, RAM, disks and installed engines.
Every machine that runs `vesta serve` is a Host. "This machine" is fine where the sentence is about the hardware itself.
_Avoid_: node, server, box, machine (for the Host as Vesta sees it)

**Evaluation Host**:
A Linux Host whose only card is its CPU (`vesta init --cpu`): it runs small models slowly, to try Vesta or to test it in
CI, and every surface labels it "CPU evaluation" (ADR 0019).
_Avoid_: CPU mode, demo Host

**Fleet**:
The Hosts registered with each other; each serves every Host's models through its own endpoint, forwarding a request to
the Host whose card the recipe targets.
_Avoid_: cluster, swarm

**Deployment**:
One model in one engine process that Vesta runs on one Host through the Executor, with its state and its telemetry: a
recipe, or a launch with no recipe behind it. An image or transcription model is a Deployment like any other: a Host runs one at a time, unless a Group keeps several loaded.
_Avoid_: instance, running model, service

**Engine key**:
The random key Vesta makes at every start of a Deployment whose engine profile names an `api_key`, tells the engine to
require, and sends it itself (readiness probe, forwarded requests). It is not a Client's key: Clients never see it, and an
engine that enforces it refuses every other caller on loopback.
_Avoid_: engine password, backend token

**Client**:
A named consumer of a Host's inference endpoint (Claude Code, OpenWebUI, a script) or of its web UI (a paired browser,
harness `web`), known by the key it alone uses. A `web` Client can use only the UI, and every other Client only the
inference endpoint.
_Avoid_: user, consumer, app

**Harness**:
An agent or chat program installed on a Host that uses the inference endpoints (omp, Pi, OpenCode, Codex, Claude Code);
each installation is a Client with its own key, and Vesta owns only its own provider section in that program's config
and the Roles the Cookbook claims.
_Avoid_: agent, tool, frontend

**Role**:
A kind of work a Harness asks a model for under its own name (omp's `smol`, `task`, `plan`; Claude Code's haiku, sonnet
and opus defaults); it points at a Pool, an Alias or a model of one of the Harness's own Plans. A Role the Cookbook
claims points at the Pool of its name unless the Cookbook names another.
_Avoid_: model slot, tier, task

**Choice**:
One claimed Role of one Harness, decided: the model the Harness uses now, the member of the Role's Pool that is
recommended instead (with the members dropped on the way and why), and whether they differ. `vesta roles` shows it and
`POST /v1/vesta/choose` answers it to omp's extension.
_Avoid_: recommendation, selection, decision

**Step**:
One model call a Harness made for one of its Roles and reported to `POST /v1/vesta/report`, never its content: the
Role, the Pool member the Choice named, the model the call went to and how it ended. A Step is what tells whether Vesta's
Choice was right: the owner **overrode** it when the call went to a model they put in place of the Choice (omp's `/model`
or `--model`, or `/vesta off`), and `vesta pools` counts overrides, cancels, retries and errors per member, and for each
Role the share of its Steps that Vesta chose and the owner kept. Not a Request: a call to a Vesta model is both.
_Avoid_: call, turn, message

**Dialect**:
How an engine expects reasoning effort, thinking on and off, and token limits to be asked for; the endpoint translates one
convention into each engine's dialect so Harnesses never carry per-model quirks. The Cookbook names one per launch
(`vesta/dialects.json`); a launch without an entry gets its engine's built-in default, else `passthrough`, which sends the
request to the engine as it came.
_Avoid_: compat, wire format, quirks

**Alias**:
A short model name kept in the Cookbook that points at one recipe and means the same on every Host (`inkling`,
`coder-3d`); endpoints answer to both the alias and the full recipe id, and telemetry always records the recipe.
_Avoid_: model name, nickname

**Default alias**:
The alias the Cookbook names (`vesta/default.json`) as the model a client asks for when it is not told which: Claude
Code's model and Codex's `vesta` profile.
_Avoid_: primary model, default model

**Offer**:
One model as a Host's cards serve it: the recipe its name resolves to there, with that recipe's launch and Dialect. A
Host's offers are its aliases that resolve on its cards; the endpoint's model list is those offers and its Pools, the
web UI's models are those offers and nothing else, and every Harness section is those of them that chat and its Pools.
_Avoid_: available model, served model, model entry

**Pool**:
A model name Vesta resolves at each request to one of an ordered list of members of one Capability that the Cookbook
keeps for it, among those its Strategies keep; a member is an Alias, served by any Host of the Fleet, or a Provider's
model through one Plan. The endpoint serves the Local members; a Provider member is called by a Harness that holds its Plan,
which Vesta tells which model to use. `auto` is
the default Pool. Unlike an Alias it names no recipe, so telemetry records the member the Pool resolved to.
_Avoid_: router, route (forwarding to another Host), dynamic alias, auto model, role

**Strategy**:
A test that keeps only the members fit to answer, or a preference among them. Roles applies the Plan-held, ceiling and Pace tests
(`internal/roles`) when it recommends a model per Harness. The *step* Strategy, which a Pool opts into in `pools.json`,
classifies each request by its shape (tools offered, context size) into a Class that is an Audition group, and drops the
members a saved Audition says are unfit for it (a passing Exam makes a member fit for every class); with `step?` it only
records what it would drop. The endpoint applies it to each request and `/v1/vesta/choose` to a step's shape. The *order*
Strategy, a preference, drops nobody: the first member in the list that can answer does, even when a later one
holds the card, which the endpoint would otherwise prefer (ADR 0027). The *fleet* Strategy, the other preference, makes a loaded
member count the same on any Host: the first loaded one in the list answers, where the endpoint would otherwise prefer
the one loaded on the Host that got the request (ADR 0028). Not built:
a decision model's classification, and the Local test below. A Pool may have several; the member that answers is
chosen among those all of them keep.
_Avoid_: criterion, selector, filter, rule

**Local**:
Of a model: served by a Host of the Fleet, as opposed to a Provider. A Pool's local Strategy (not built) would keep
only local members, wherever in the Fleet they run.
_Avoid_: on-prem, self-hosted, this Host

**Provider**:
A company that serves models from its own cloud (Anthropic, OpenAI, Z.ai, Alibaba, OpenRouter). The Fleet is not one:
its models are Local.
_Avoid_: vendor, source, backend, cloud

**Plan**:
How one pays a Provider for its models: a subscription whose quota renews each window (Claude Max, Codex Plus), a
Coding Plan with a key, or an API key paid per token. One Provider may have several Plans; a model's cost, quota and
who may call it depend on the Plan it is called through, not on the model.
_Avoid_: subscription (one kind of Plan), account, tier, billing

**Pace**:
Of a subscription Plan: how far the share of its quota already used is ahead of or behind the share of its window
that has passed. Ahead, its models give way to others; behind, they go first, since quota left at the reset is lost.
_Avoid_: burn rate, budget, usage

**Surplus**:
The quota of a subscription Plan that its Pace says will be left unused at the reset. A Pool member kept only on
surplus (a stronger model than the Role needs) answers only while its Plan has one.
_Avoid_: leftover, spare quota, excess

**Capability**:
A kind of work a Deployment serves: chat, embeddings, rerank, classification, image, speech-to-text or text-to-speech.
A launch or engine profile declares `image` or `transcribe` (`capability`) and its model is served only on that route;
a chat model is told by its Dialect and the rest are not classified. Recipes and proofs exist for chat, embeddings and
rerank only; text-to-speech is not served.
_Avoid_: modality, model type

**Executor**:
The per-Host component that starts and stops Deployments and decides which of them holds a card at any moment, including
giving the cards up to a game; Vesta reaches it only through its own interface, Berth being the first.
_Avoid_: runner, broker, scheduler

**Group**:
Deployments the Cookbook lists together in `vesta/groups.json` (with a headroom in MiB) that may stay loaded on one card
at once: starting a member keeps the live members and loads beside them if their needs fit, else stops the longest idle;
starting anything else drains all. Each member needs a peak measured on this Host, plus the headroom, as the need Berth
holds it to. Requests that ran while more than one Deployment held the card are `shared` and stay out of solo baselines.
_Avoid_: pool (that picks a model per request), bundle, co-location

**Yield**:
A systemd user unit (on a Mac, a launchd job by label) of a Host that gives up the card to a Deployment: host.json lists
it, and a start whose card is contested stops it when it is active. Vesta never starts it again.
_Avoid_: preempt, kill, evict

**Keep**:
The card reserved for a Yield unit that is in use: while it lasts Vesta neither stops the unit nor starts a Deployment (a
start gets a 409 that names the unit), and a Pool moves on to its next member. It ends when released or at the time given
with it, and survives a restart; `vesta keep` and the button under "Outside vesta" in the web UI make and end it. The
button is labelled "Pin", the one place that word is right; everywhere else it is a Keep.
_Avoid_: pin (except as the button's label), lock, reservation, hold (that is `vesta free`)

**Fit**:
Whether a recipe can run on a Host and with what: installed there (its weights in the Store or adopted, its native
engine built as its launch pins, its container image pulled), and the card memory, RAM and disk it needs, stated with
their source: measured on our own Hosts, taken from the registry's proofs, or estimated, in that order of trust.
Installed is a fact of the Host, with no source. A start, the Models view and `vesta install` all ask the Host's Fit.
_Avoid_: requirements check, VRAM estimate, readiness (Ready is a Deployment state)

**Fit verdict**:
A recipe's Fit on one Host, read once: which of its weights or its engine are not installed there, why the Host lacks the
RAM or disk it needs, and why the card cannot host it. A start, the Models view and `vesta install` each read it. Not an
Audition verdict; the Go type is `fit.Verdict`.
_Avoid_: Verdict on its own, check result, readiness

### Telemetry

**Event**:
A change in a Deployment's life (requested, ready, drained, stopped, failed) with its cause and the resources it held.
_Avoid_: log line, status change

**Request record**:
The measurements of one inference request (tokens, time to first token, prefill and decode speed, draft acceptance,
client, outcome, the Pool it asked for with why the Pool chose its model, and the Harness session and Folder it came from
when they are known), never its content.
_Avoid_: request log, trace

**Folder**:
The directory a Harness session runs in, as the Harness itself told its Host: what says which project a request was for. Not
known for a request whose session said none, and never worked out from another. It stays on the owner's Hosts (ADR 0026).
_Avoid_: project, workspace, repo, cwd in text

**Hardware sample**:
One reading of a Host's hardware (card memory used and total, the active Deployment's share, load, power, temperature,
RAM used and total) taken while a Deployment is active. Not an Audition Sample; the Go type is `telemetry.Sample`.
_Avoid_: Sample on its own, metric, datapoint

**Transcript**:
The full content of a request and its response, kept only for a Deployment that has it switched on.
Status: not built. Vesta keeps no request or response bodies.
_Avoid_: conversation log, request body log

### Storage

**Store**:
The one directory on a Host where Vesta keeps weights it fetched, each under its repo at a commit.
_Avoid_: model dir, cache, library

**Adopted weights**:
Weights Vesta knows and uses where they already were, outside the Store, until they are moved into it.
_Avoid_: external models, legacy models

**Hugging Face (`hf`)**:
The default source of weights: Vesta fetches each file of a pinned commit from it and checks the file against the hashes it
lists. `sources` in `host.json` adds others (`http`, `peers`, `torrent`), and the weights lock covers them.
_Avoid_: hub (the Registry's old nickname), the hub
