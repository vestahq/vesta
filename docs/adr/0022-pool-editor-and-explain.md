# Pools are edited and tried from the web UI, through a dry run of the endpoint's own decision

Status: proposed

A Pool is an ordered list the endpoint resolves at every request ([0011](0011-pools-prefer-the-deployment-that-holds-the-card.md),
[0012](0012-pools-resolve-across-the-fleet.md)), and a Role's Choice walks the same list for a Harness
([0013](0013-pools-choose-subscription-models-harnesses-call-them.md)). The Pools view says where the next request goes
and what each Strategy says of each member, but not where a request of another kind would go, and the only edit is
`POST /pools/order`, which moves members of a file the owner otherwise keeps by hand. Decided, for a visual editor and a
request tester:

- **A dry run is a route that calls the endpoint's own decision.** `POST /pools/explain` takes a made-up request (a
  Pool or model name; prompt and reply tokens, images, tools, reasoning effort; the Client's Harness and Role), optional what-if
  state for the decision to read in place of the Host's, and optionally a Pool as edited and not saved and returns,
  member by member, every check with its verdict and why, the order the endpoint would try the members in, and the
  winner. The decision in `internal/endpoint/pool.go` (`resolve`, `choose`, `rank`, `order`) is split from what its
  callers do with it, so serving a request and explaining one run the same function; explain passes a recorder for the
  checks and serving passes none. A Provider member is judged by `roles` (`Checks`, `DecideStep`) for the given Harness and
  Role, as `/v1/vesta/choose` does, and is never the endpoint's winner. The route never starts, stops or loads a
  Deployment, never asks Berth for the card, never writes a Request, Step or file, and never sends an inference request
  to an engine or a peer.
- **One screen per Pool, a generated graph, and the Pool model stays a list.** The owner asked for a single screen: the Pool is
  drawn as nodes and connectors from `pools.json` and the explain reply (the request, the members in order, a chain of checks per
  member, the answer), the path the request takes is lit and a dropped branch carries the check that dropped it. Scenario controls
  (a request's shape, and what-if state per member: loaded, host down, over pace, card taken, Group partner) re-run the dry run
  live, editing happens on the same graph against the Pool as edited, and a strip of recent requests replays one against now. The drawing names no check: it draws whatever list of checks the reply carries. A rule the
  endpoint cannot run is not drawable, because there is no free-form graph to draw it in. A new rule, such as "a request
  with images goes to X", enters in three steps in this order: a typed Strategy in the Cookbook's schema that `vesta
  cookbook check` validates; an implementation that emits Checks in the endpoint's decision (a filter that drops, or a
  preference that reorders); then the editor's Strategy panel gains its row from the same schema. Only then does it appear in the diagram, as one more check.
- **Editing writes the whole entry of one Pool.** `POST /pools/edit` replaces a Pool's members, Strategies,
  `min_verdicts`, `unknown` and `reserve` in this Host's Cookbook's `vesta/pools.json`, after the Catalog `vesta cookbook
  check` reads has been checked with the change (a problem the Cookbook already had does not block it), and commits and
  pushes it as `POST /pools/order` does. `dry` runs the check and returns the diff and an explain of the unsaved Pool,
  so the editor previews before it saves. A save names the hash of the file it started from: a different file is 409,
  and so is uncommitted work in `pools.json`, which the owner must choose to include. `POST /pools/order` stays and
  uses the same code. Creating, renaming and deleting a Pool, and Plans, Roles and Groups, stay in the Cookbook's files.
- **The Fleet is one Cookbook.** Explain runs on the Host the browser is on and reads the peers as a request would (`GET /ps`,
  `GET /status`, cached as there); for a member on a peer whose Fit only the peer can judge, it asks that peer's explain
  for this Host's members alone, as a forwarded request is resolved. A save reaches other Hosts through git: the
  Host that saved pushes, and each peer pulls it (`pull_cookbook`, or by hand) and swaps its Catalog, or refuses it, as
  for any Cookbook commit. The UI shows each Host's Cookbook head so a peer still on the old list is visible.

## Considered options

- A free-form node editor, with routing rules as edges: it lets the owner draw flows Vesta cannot run, so the diagram would
  stop meaning what the endpoint does, and every shape would need its own validation.
- A dry-run flag on the inference endpoint (a header that makes `/v1/chat/completions` stop before the start): one
  `if dry` in the hot path, one place a mistake starts a model. A separate route whose dependencies hold no way to start
  anything is checked by what it can reach.
- Explaining in the browser from `GET /pools`: it would copy the rules into JavaScript, and the two would drift; the
  peers' state and the Fit are only known to the Hosts.
- Saving as a pull request to the Cookbook's remote: the Cookbook is the owner's own repo and Drafts, Auditions and
  `POST /pools/order` already commit to it directly; a review step would be a second way to change a Pool.
- Letting the editor overwrite `pools.json` from its own copy: it would commit the owner's uncommitted edits under the
  editor's message, or lose them.

## Consequences

- The decision's code is refactored before anything is built on it; a table of requests and states must give the same
  order from `resolve` as before, and a test with a recording Manager must see no call that starts, stops or reserves.
- `RecipeFit` says only whether a member can start, so it gains a reason; Requests keep no record of images, so a
  recorded request cannot restore them in the tester (the owner sets them), and `PoolRequest` gains the request id, its
  tokens, effort and class.
- Reasoning effort is accepted and no rule reads it; the reply lists it as unused rather than pretend.
- A peer older than this change has no explain: the Host says that peer's checks are unknown, and every Host must run the
  same `vesta` ([0012](0012-pools-resolve-across-the-fleet.md)) for the editor's rollout strip to be complete.
- The explain request holds a shape, never words, so it adds nothing private to a peer's logs.
- A Catalog the Cookbook accepts and a peer refuses (an older `vesta` that cannot read it) leaves the Fleet on two
  lists until the peer is updated; the Cookbook head shown per Host is how that is seen.
