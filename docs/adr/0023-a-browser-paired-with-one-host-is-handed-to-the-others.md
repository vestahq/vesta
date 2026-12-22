# A browser paired with one Host is handed to the others, one click each

Status: accepted

Every Host keeps its own list of web clients, and the `vesta_ui` cookie belongs to the origin that set it: a browser
paired on kelycube sends nothing to kelymaster, so kelymaster asks to pair again and the owner runs `vesta ui pair` once
per Host and browser. Hosts of a Fleet already trust each other (a peer's key opens the control routes of the other,
[0003](0003-peer-hosts-over-ssh.md)), so the pairing can ride on that trust. Decided:

- **The cookie cannot be shared, so the Hosts hand the browser over.** Another Host can accept the browser only if the
  browser sends it a credential, and a browser sends none to an origin it has not talked to. Either the Host has to be
  reached by a request that carries one, or no design works. So a Host the browser is paired with, on request, asks the
  peer for a one-minute pairing code for a web client of the browser's own name (`POST /ui/handoff`, a peer-only control
  route reached with the peer key) and sends the browser to the peer's `/ui/pair#code=…`. The peer consumes it as any code,
  sets its own cookie (a year, `HttpOnly`, `SameSite=Strict`) and holds its own web client with its own token. No token
  or key crosses between Hosts, and stealing one Host's `clients.json` opens that Host only.
- **The handoff starts from the not-paired screen.** The unpaired Host lists the Fleet's other Hosts there; a link opens
  that Host's UI at `#handoff=<this Host>`; the page, already paired there, posts `POST /ui/api/handoff {host}` (cookie and
  CSRF header, as every call), receives the link and goes to it. This is one click per Host and browser, once a year at
  most, and the browser never has to be paired by hand again. The target is looked up by name in the Fleet of the Host
  asked, never taken from the request, so the route is not an open redirect. A `SameSite=Strict` cookie is not sent on the
  navigation from the other Host, which is why the handoff is a call from the page and not a redirect.
- **A revoke applies to the whole Fleet.** `vesta clients rm NAME` on any Host removes the web client NAME there and
  tells every peer to do the same (`POST /ui/revoke`, peer-only, web clients only: a peer can never remove an omp client or
  another Host's key). The reply lists each peer's answer, and the command says which peer it could not reach and that
  `vesta clients rm NAME` must be run there. A name this Host never held is still asked of the peers, so a browser paired
  through the handoff can be removed from any Host. Revocation reaches a peer that is up at once; one that is down keeps
  the client until it is removed there.
- **Pairing from the Host itself needs no terminal.** The not-paired screen says which Host it is (name and the address
  the browser used) and shows `vesta ui pair <name>` with a name that no client holds yet. When the request comes from the
  Host itself, it also offers **Pair this browser** (`POST /ui/api/pair/local`) and **Pair another device**
  (`POST /ui/api/pair/link`, which makes the link and QR code `vesta ui pair` prints). A request is local when it comes
  from a loopback address, names the Host by a loopback name, carries no proxy header (`Forwarded`, `X-Forwarded-*`,
  `X-Real-IP`, `Via`, `Tailscale-*`, `CF-*`) and is not cross-site (`Origin`, `Sec-Fetch-Site`); the routes check it again
  and answer 403 otherwise, so a reverse proxy on the Host, a tailnet address, a LAN address of the Host itself and a page
  that rebinds a name to 127.0.0.1 never get the button.

## Considered options

- **Pairing writes the web client to every peer.** The peers would accept the token, but the cookie would still be set only
  by the Host that paired it, so the browser would still be unpaired everywhere else; the handoff would be needed anyway,
  and the tokens would be shared.
- **A peer vouches for a token it does not hold, asked on every request.** Revocation would be instant, but again the
  browser sends no cookie to the other origin, and every request would wait on a peer.
- **A signed hand-off with a Fleet-wide key.** It needs a secret every Host shares and a rotation for it; the codes the Host
  already has, issued over the peer key, need neither.
- **Redirect the unpaired browser to a peer automatically.** It would turn every first visit into a chain of navigations
  to Hosts that may be down; the owner clicks.

## Consequences

- One click per Host and browser remains. Making the cookie shared would need one origin or one registrable domain for the
  Fleet; neither is a given.
- The not-paired screen tells anyone who can reach the Host its name, the address they used and the names and UI addresses
  of its peers. They are the same names `GET /ui/api/hosts` gives a paired browser; none is a secret on a tailnet, but a
  Host reachable from the public internet shows them.
- A local pairing is open to every process of the Host that can connect to its loopback port, not only to its owner: on a
  Host with other users, any of them can pair a browser. That is the privilege of the owner's shell, which `vesta ui pair`
  already needs over the control socket (mode `0600`). A Host with other users should listen on a non-loopback address and
  pair with the command.
- Hosts of the Fleet must run this vesta: an older peer answers 404 to the handoff and the page says so.
