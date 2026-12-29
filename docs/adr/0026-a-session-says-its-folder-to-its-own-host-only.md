# A Harness session tells its folder to its own Host, never in a model request

Status: accepted (2026-12-29, asked for by the maintainer)

Telemetry named the Client behind a card's load, and on most days that is "omp" for nearly all of it, from many sessions at
once. "Who is using the 3090?" needs the project. The project is the folder a session runs in, and a folder's path is
private: it names clients and unpublished work. Decided:

- **The folder travels apart from the request.** omp already sends the id of its session in `X-Session-Id` with every
  request to an OpenAI-compatible server, its side calls included. Vesta's extension tells the Host, once per
  session, which folder that id runs in (`POST /v1/vesta/session`), and the endpoint puts the two together as it records
  the request. So no model request ever holds a path, whichever Provider omp sends it to.
- **Only what a session said about itself.** A request counts for the folder its own session declared, looked up by Client
  and session id. A request with no id, or with one nobody declared (omp uses a new id to name a conversation, and probes a
  model with none), is recorded as not known and shown so. Rows from before stay not known: nothing is filled in later or worked out
  from the time or the Client.
- **Between the owner's Hosts it goes in Vesta's own headers.** A Host that forwards a request adds `X-Vesta-Session` and
  `X-Vesta-Cwd`. Both are honoured only from a peer's key, removed from what any other Client sends, and never
  passed on to an engine.
- **It stays in telemetry.** The paths are in `telemetry.db` (the columns `session` and `cwd` of `requests`, and the table
  `sessions`) and on the pages of the owner's paired browsers. Speeds, proofs, Exam reports and what `vesta publish` sends are
  made from none of them.
- **The columns only add.** Each has a default, so the version before them still reads and writes the database.

## Considered options

- **The folder in the request's body or a header**, set by the extension's `before_provider_request` hook. One place
  less to look things up, but that hook sees every request of omp's, so one wrong check sends a path to a Provider; and omp does
  not run it for its side calls, which are most of what a small local model serves.
- **A header fixed in omp's `models.yml`.** It goes only to Vesta, but it is one value for every session of the machine.
- **The Steps omp reports.** They hold session and folder already, but only of calls to Providers, after the fact and
  without the id of a request to join them by. They do declare their session too, so an omp that was open before the
  update is placed from its next Provider call on.

## Consequences

- Only omp is placed. Claude Code, OpenCode, Pi and Codex stay named by Client until they send a session id and
  something on the Host says its folder; a script may do both itself.
- A Host on an older vesta records no folder, and passes the two headers on to its own engine as it does any it does not
  know. The path still stays on that Host.
