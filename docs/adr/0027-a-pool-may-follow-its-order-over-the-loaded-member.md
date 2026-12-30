# A Pool may follow its own order over the member that is loaded, and the card's Host limits how often

Status: accepted (amends [0011](0011-pools-prefer-the-deployment-that-holds-the-card.md) and
[0012](0012-pools-resolve-across-the-fleet.md) for the Pools that opt in)

A Pool prefers the member that holds a card, so its order counts only when none is loaded (0011). Two members that
cannot be loaded together, with the weaker one asked for by everything else, make a Pool that never answers with the
stronger one: `local-smart`, a slow strong model and then a quick one, always answered with the quick one. The owner
wants the strong one, at the price of a load. Decided:

- **`"order"` is a Strategy a Pool opts into** (`"strategies": ["order"]` in `vesta/pools.json`), the way
  [0022](0022-pool-editor-and-explain.md) says a new rule enters: a preference that reorders, and drops nobody. Without
  it a Pool decides as before. It goes with `step`, which still drops the members unfit for the request first.
- **The first member in the list that can take the request and can answer does**, on whichever Host serves it, loaded or
  not. A member drops out when it does not fit, is not installed, its Host is down, or a claim, a Keep or `vesta free`
  has the card. Fit counts the card as free of Vesta's own Deployments, so it is the room there is once the member being
  replaced is gone. A member already loaded stays the answer even if Fit would now refuse to start it, or a card on
  the edge would switch back and forth with the desktop's memory.
- **Any failure moves on.** While a later member can answer, a start that is refused or an engine that dies loading costs
  the Client the wait, never an error.
- **A switch never cuts off a request.** It waits up to 1 minute (or `switch_wait`, when shorter) for the requests on the
  Deployment it would stop. If they do not end it stops nothing and the later member answers. Once they end, the card
  is judged again before anything stops.
- **A switch that fails puts back what it replaced**, with cause `restore`, whether or not the Client still waits.
- **A switch whose Client leaves goes through**, asked for by order or by name, once it has begun to stop the old
  Deployment; before that it ends and changes nothing. Without the Client it waits 1 minute at most for the card.
- **A switch needs a steady reading of the card.** While an engine frees memory its own share trails the card's usage, so
  for some seconds other processes read as holding less than they do. Fit takes the least of the last 10 s, which
  forgives the opposite error while an engine loads. A start by order also needs room by their median.
- **The Host whose card it is limits the attempts**, since several Hosts may ask for the same one. A member
  takes the card by order only 10 minutes after its own last start, whoever asked for that one, and whether another
  Deployment holds the card or none does. After a failure it is not tried for 10 minutes, doubled at each failure in a row up to 2 hours; after a
  wait that ran out, 10 minutes. The memory is the process's: a restart or `vesta down MEMBER` clears it. When no later
  member can answer, the limits do not apply: the member starts as any Pool's would.
- **Across the Fleet, the peer is asked and then decides.** The Host asks the peer's explain, with scope `local`, whether the
  member is loaded, fits and may take the card (kept 5 s, as its `/ps` is), and forwards the request with
  `X-Vesta-Pool-Order`. The peer applies its limits and answers a refusal with `X-Vesta-Not-Started`. A peer whose
  explain has no `order` check is older: it would switch at every request, so its members count only while they
  are Ready there, as in 0012.

## What other Clients see

A model asked for by name, and every other Pool, take the card as they always did. If one asks for `qwen4` while
`local-smart` has loaded `flash-next`, it gets `qwen4`, and `local-smart` then answers with `qwen4` for the rest of the 10
minutes. So `flash-next` loads by order at most once in 10 minutes, and `qwen4` at most once after each of those: two loads
per 10 minutes over time, and up to three in one stretch of 10 minutes (`qwen4` just before `flash-next`'s turn, and again
after it). A failed start and its put-back count the same. A Pool whose first member is a third model costs one more each
time: its load, after which `local-smart` loads `qwen4`, which that Pool stays on if it lists it. The bound is on what
the order causes. It does not count `flash-next` asked for by name, a start because no other member can answer, nor what
follows a restart or a `vesta down`, which clear the memory.

## Tried with the real models, 2026-12-30

The first version was turned off the same day. omp asked for `qwen4` by name every minute or so and gave up after some
seconds. The request that had begun the switch took its context with it, so `flash-next` stopped, `qwen4` never started, and
the card was empty. The 10 minutes applied only while another Deployment held the card, so `flash-next` loaded again 110 s
after its last start. The Fit also read 1.06 GiB held by other processes where there were 2.88. The rules on a Client that
leaves, on an empty card and on a steady reading are from then.

## Considered options

- A setting beside `strategies` (`"prefer": "order"`): a second place for what decides among members, and one more field for the
  editor, the routes and older copies of either to drop. An older `vesta` refuses both alike.
- The limits in the endpoint, with the Pool: each Host of the Fleet would count its own attempts against one card.
- Switch only when the later member has been idle for some minutes: a busy Client on it would keep the Pool from ever
  following its order, which is the case it exists for.
- A margin on Fit for a switch: the model this was asked for fits with 0.4 GiB to spare at best, so any margin that means
  something would never let it load. A failed start is put back and backed off instead.
- Put the old model back when the Client of a switch leaves: that is a load too, of a model nobody asked for last, and a Client
  that gives up sooner than an engine loads would start the same switch at every try and never be answered. Loading what
  it asked for costs the same once, and answers the next try. It is also what happens already to a Client that leaves
  after the engine has its card.
- The median for every Fit: a start on an empty card, or by name, has nothing to lose by trying, and the least forgives a
  lease that trails while an engine loads.
- Forward the Pool's name and let the peer resolve it: 0012's reason stands, a Pool may have members on several Hosts.

## Consequences

- The request that triggers a switch waits for the load, and one that fails waits for that and for the later member's
  reload.
- An out-of-memory still has its own rule on top: the engine is not started again until other processes hold 512 MiB less
  than when it failed.
- `vesta pools` counts no avoidable switches for such a Pool, nor advises listing a faster member first.
- A `vesta` older than this refuses a Cookbook with `"order"` in it: a running one keeps the Catalog it has, and one that
  starts uses its last good one. Update every Host, then commit the Pool.
