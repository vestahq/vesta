# Pools prefer the Deployment that holds the card

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

A Pool is a model name the Cookbook maps to an ordered list of Aliases (`vesta/pools.json`); `auto` is the one we use.
The endpoint resolves it per request on this Host: members that cannot take the request drop out (an image needs
vision; the prompt and reply budget, estimated high, must fit the context), the Deployment that holds the card answers
when it is one of the members left (the first of them in list order, when a Group keeps several loaded), and otherwise the first member left in list order loads. A Host runs one
Deployment, unless a Group ([0021](0021-groups-let-deployments-share-a-card.md)) keeps several loaded together, so a switch costs a load and every Client's prompt cache; no gain in speed or quality on one request pays
for that, and the list order keeps the answer predictable from the Cookbook alone. A Pool may opt out of this preference and
follow its own order, with limits on the switches: [0027](0027-a-pool-may-follow-its-order-over-the-loaded-member.md).

## Considered options

- Always the best member by a score of measured speed, a reasoning flag or the Artificial Analysis index (what
  f81636e shipped): it switched the card away from a 139k-token session for a 20-token request, and the score moved
  with the telemetry, so nobody could say which model a request would get.
- Switch when the score gain passes a threshold: one more number to tune, with no data yet to tune it.
- Every chat Offer of the Host as a member: every new Draft would take Pool traffic unasked, and a Pi-tuned adapter
  would answer other Harnesses.
- AutoJev with the Jev decision model as the gateway: a second local server, database and Harness config writer next
  to llamOS's, built for cloud providers, sending routing metadata to a hosted model.
- Session affinity, keyed on the session headers the Harnesses send: with the card's Deployment preferred, a session
  already stays on one model unless another Client switched the card, and then sending it back is the switch we avoid.

## Consequences

- No member has vision for an image: 400. No member seems to have the context: the one with the most, and the engine
  decides, since the estimate runs high.
- A member this Host cannot start (not installed, no room) is skipped for the next; any other start error is returned.
- Members are Aliases of one Capability; the Catalog tells only chat from the rest, so `llos cookbook check` refuses a
  Pool that mixes them, a name that is an Alias or recipe, and a member that is not an Alias. No `pools.json`, no Pools.
- Harness sections list a Pool with vision if any member has it, the largest context and every effort level of its
  members: the rules above make that true. The Default alias stays an Alias.
- The Request record keeps the Pool and why it chose (`ready`, `first`, `context`); `llos pools` reports that per member
  with advice. Tool use is not checked: the list is ours, so it holds models that use tools.
- Pools use this Host's members only. A Pool across the Fleet needs each peer's Deployment, which ADR 0008 avoids
  fetching; it is issue #2. Superseded by ADR 0012: Pools resolve across the Fleet.
