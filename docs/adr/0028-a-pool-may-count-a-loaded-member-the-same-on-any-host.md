# A Pool may count a loaded member the same on any Host, so the first loaded one in its list answers

Status: accepted (amends [0012](0012-pools-resolve-across-the-fleet.md) for the Pools that opt in)

A Pool asks its peers only when it would otherwise load (0012), so a member loaded on the Host that got the request always
answers, wherever the list has it. The owner's `auto` has `qwen4`, on the Host with the larger card, first, and `qwen`, on the
other Host, last: asked on that other Host it went to `qwen` even with `qwen4` loaded. Over 30 days `qwen` wrote 69 tokens a second and took 50 s to begin on a prompt with 20
to 80 thousand new tokens; `qwen4` wrote 464 and took 2 s. Decided:

- **`"fleet"` is a Strategy a Pool opts into** (`"strategies": ["fleet"]` in `vesta/pools.json`), a preference that drops nobody.
  Among the members that can take the request and are loaded, on this Host or Ready on a peer, the first in the list answers.
  Without it a Pool decides as before. It goes with `step`; `vesta cookbook check` refuses it beside `order`
  ([0027](0027-a-pool-may-follow-its-order-over-the-loaded-member.md)), which already goes by the list everywhere, loaded or not.
- **It never loads anything a Pool without it would not.** It only moves members Ready on a peer ahead of the one loaded
  here. The request is forwarded with `X-Vesta-If-Active`, as in 0012, so a member that has gone since costs a 409. With
  nothing of the Pool loaded anywhere, 0012 decides.
- **A loaded member counts even when it could not be started now**, as in 0027: Fit is about a start, and on a card on the edge
  `qwen4` would lose its requests each time the desktop took some memory.
- **A peer is asked only when it could change the answer:** when the list has a member of its before the one loaded here.
- **The one loaded here is always next, and soon.** 0012 let a request wait 1 s for a peer, since the other way was a load. Here
  the other way is an answer, so it waits 300 ms at most for the peer's `/ps` and `/status` together, once per 5 s for a
  peer that does not answer (30 s for one that cannot be reached). A peer that goes silent after it took the request, on a
  connection kept from before, is asked its `/ps` every 3 s until it begins to answer; two silences in a row and the member
  here takes the request, 8 s at worst. A peer that is only reading a long prompt answers its `/ps` and keeps the request.
- **How busy a member is does not count.** With 3 to 7 other requests running, `qwen4` still wrote 174 tokens a second to each,
  and began on a long prompt in under 3 s (3 prompts): more than twice as fast as an idle `qwen`. An engine that serves many at once slows down gently, and one
  that serves few queues; the owner knows which is which and orders the list.

## Why it is not the default

0012 gives one reason for the member loaded here to go first, that nothing is saved by asking. Three more come with it, which
other Pools may count on: a request that this Host can answer needs no other Host to be up, its text stays on this Host, and a
list written for loading (what to load first) is not read as a ranking of what is loaded. A Fleet of two equal Hosts would send
all its requests to one of them after an update.

## Considered options

- The default for every Pool: above.
- Count the requests a peer has running and prefer an idle member here past some number: `/ps` is 5 s old when read, so several
  Hosts would move to and fro together; the number would differ per engine; and the case it helps was 44 of 14059 requests
  (more than 2 others running).
- Prefer the faster by measured speed: 0011 left a score out, since nobody could then say which model a request gets.
- Ask the peers in the background all the time, to never wait: a call per peer every few seconds from every Host, to save
  a few milliseconds on a tailnet.

## Consequences

- A session on such a Pool may move between Hosts when a member is loaded or replaced on a peer, and its prompt is then read
  again from the start.
- What needs a load is unchanged: with `qwen4` not loaded, a prompt over the context of the `qwen` loaded here, or an image it
  cannot take, still loads another member by 0012's rule.
- A stream that breaks once it has begun fails, as any forward does.
- A `vesta` older than this refuses a Cookbook with `"fleet"` in it: a running one keeps the Catalog it has, and one that
  starts uses its last good one. Update every Host, then commit the Pool. A peer need not know the Strategy to answer.
