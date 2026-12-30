# Pools resolve across the Fleet, asking a peer's state only when they would load

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

A Pool's members are the Aliases of its list on whichever Host of the Fleet serves each. A request goes to the member
that holds this Host's card when one takes it; else to a member holding a peer's card, found by asking that peer's
`GET /ps` at that moment (1 s at most, nothing cached) and forwarded with a header that asks the peer to serve it only
if the member still holds its card, else answer 409 and load nothing; else a member loads, on this Host in list order,
or on a peer only when no member here takes the request or the one here cannot start (card held, lost or short of
room, recipe not installed). A forward costs milliseconds on the tailnet, a load 12 to 23 s and every Client's prompt
cache on the card it switches, and vicuna's Harnesses caused 59 of the 87 switches `llos pools` found avoidable in a
month on alpaca.

A Pool with the order Strategy goes by its list across the whole Fleet instead ([0027](0027-a-pool-may-follow-its-order-over-the-loaded-member.md)),
and one with the fleet Strategy goes to the first loaded member in its list, a peer's or this Host's ([0028](0028-a-pool-may-count-a-loaded-member-the-same-on-any-host.md)).

This departs from ADR 0008, where listing the Fleet's models makes no network call: listing still makes none, but
serving a Pool request may ask a peer, and only when the other way is a load.

## Considered options

- Load on this Host even when a peer holds a member: keeps each Host to itself, and leaves vicuna's switches on
  alpaca in place.
- Forward only to a peer serving nothing at that moment: needs the peer's in-flight requests, which `/ps` does not tell.
- List order across the whole Fleet for loads, or an idle card first: a request from one Host would push the other
  Host's model off its card, or land on a different model only because a card was free.
- Peer state cached a few seconds, or a live `GET /stream` per peer: a stale state forwards to a member that has left the
  card, and a stream is a connection to keep and reconnect, where one call per would-be load costs nothing next to it.
- Forward unconditionally and let the peer load: a race between the `/ps` answer and the forward would switch the peer.

## Consequences

- Every Host must run the same `llos`: an older peer ignores the "only if it holds the card" header and loads.
- A peer that refuses a forwarded request before serving it (no room, a held card, a Cookbook behind, a shutdown) marks
  the refusal with `X-Llamos-Not-Started`, and the Pool goes on to its next member; when none takes the request, the first
  refusal is the answer. An older peer lacks the header and its refusal goes to the client.
- A peer that does not answer `/ps`, or a forward that fails before any answer, is treated as holding no member and
  not asked for 30 s; the request goes on to the load rule. A stream that fails midway fails, as any forward does.
- On a peer only a Ready member counts (as built on 2026-12-04, after the first acceptance run): a member still loading
  there made alpaca's omp wait 3 min 44 s for vLLM to load qwen on vicuna, where inkling loads on alpaca in
  about 15 s. On this Host a loading member still counts, since switching away from it costs more.
- A forwarded request names the chosen Alias, never the Pool, so a peer never resolves it again. The Pool and why it
  chose travel in headers that a Host honours from peer clients only and strips from what its own clients send; the
  serving Host records them, so each request is still recorded once, where it ran.
- A Pool is offered on every Host where some member runs anywhere in the Fleet, and Harness sections show the union of
  all members: vicuna's `auto` takes images because `inkling` on alpaca does.
- `llos pools` asks each peer's `GET /pools` (a control route peers may call) and merges the members, each as the Host
  that serves it reports it.
