// The only module that talks to the network. Paths are relative to /ui/api and every request is same-origin, so the
// pairing cookie is sent automatically. While a peer is on screen (setHost), every call but the pairing ones and /hosts goes to
// /ui/api/hosts/<peer>/…, which the serving Host forwards.
const BASE = "/ui/api";
const SELF_ONLY = ["/pair", "/pair/local", "/pair/link", "/handoff", "/hosts"];

let host = "";

export class ApiError extends Error {
  constructor(status, message, code = "", hint = null, body = null) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code; // a peer's failure: unreachable, outdated or refused
    this.hint = hint; // a start's failure: {kind, model, host, recipe, reason}, the step the message names as a command
    this.body = body; // the reply's own body: what a Pool edit's 400 and 409 carry besides the message (problems, now)
  }
}

// hostPath is where path goes while peer is on screen ("" for this Host).
export function hostPath(peer, path) {
  if (!peer || SELF_ONLY.some((p) => path === p || path.startsWith(`${p}?`))) return path;
  return `/hosts/${encodeURIComponent(peer)}${path}`;
}

// setHost sends the calls that follow to peer, or to this Host when peer is "".
export function setHost(peer) {
  host = peer;
}

let unauthorized = () => {};

// setUnauthorizedHandler registers the callback run on every 401 reply.
export function setUnauthorizedHandler(fn) {
  unauthorized = fn;
}

// send makes one call to apiPath (already prefixed for its Host) and returns the parsed body and the response.
async function send(method, apiPath, body) {
  const headers = { Accept: "application/json" };
  const init = { method, headers, credentials: "same-origin", cache: "no-store" };
  if (method !== "GET") headers["X-Vesta-UI"] = "1";
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(BASE + apiPath, init);
  } catch {
    throw new ApiError(0, "Cannot reach vesta");
  }
  const text = await res.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = null;
    }
  }
  if (res.status === 401) {
    unauthorized();
    throw new ApiError(401, data?.error || "not paired");
  }
  if (!res.ok) throw new ApiError(res.status, data?.error || `HTTP ${res.status}`, data?.code || "", data?.hint || null, data);
  return { data, res };
}

async function request(method, path, body) {
  return (await send(method, hostPath(host, path), body)).data;
}

export const get = (path) => request("GET", path);

// describeFailure says what a failed call means for the user: status 0 is a call that got no answer; any other status
// is vesta answering with an error, whose message is kept.
export function describeFailure(err) {
  if (err instanceof ApiError && err.status > 0) return `vesta answered: ${err.message}`;
  return "Cannot reach vesta";
}

export const post = (path, body = {}) => request("POST", path, body);

// postOn posts to peer ("" for this Host), whichever Host is on screen: a button that acts later (a toast's) still
// reaches the Host whose failure it answers.
export async function postOn(peer, path, body = {}) {
  return (await send("POST", hostPath(peer, path), body)).data;
}
export const del = (path) => request("DELETE", path);

// currentHost is the peer on screen ("" for this Host), where a call made now goes.
export const currentHost = () => host;

const INSTALL_RUNNING = new Set(["fetching", "pulling", "building", "preparing"]);
const INSTALL_POLL_MS = 1000;

// installOn installs recipe on peer ("" for this Host) and resolves with the install's final status ("done" or
// "failed"), asking for its phase every second; onStatus sees each status, the first one included. A call that fails
// (the install is refused, the Host stops answering) rejects.
export async function installOn(peer, recipe, onStatus = () => {}) {
  let st = await postOn(peer, "/install", { model: recipe });
  onStatus(st);
  while (INSTALL_RUNNING.has(st.phase)) {
    await new Promise((resolve) => setTimeout(resolve, INSTALL_POLL_MS));
    st = (await send("GET", hostPath(peer, `/install?model=${encodeURIComponent(recipe)}`))).data;
    onStatus(st);
  }
  return st;
}

// clockOffset estimates how far a Host's clock is ahead of this browser's, in seconds, from the Date header of its
// reply and when the call was sent and answered (ms). Date has whole seconds, so half a second is added. No header: 0.
export function clockOffset(date, sentMs, receivedMs) {
  const at = Date.parse(date || "");
  if (Number.isNaN(at)) return 0;
  return (at + 500 - (sentMs + receivedMs) / 2) / 1000;
}

// getOn reads path from peer ("" for this Host), whichever Host is on screen, with that Host's clock offset.
export async function getOn(peer, path) {
  const sent = Date.now();
  const { data, res } = await send("GET", hostPath(peer, path));
  return { data, offset: clockOffset(res.headers.get("Date"), sent, Date.now()) };
}

// openStream subscribes to GET /ui/api/stream of the Host on screen. handlers: state, sample, event,
// request, ping (each receives the parsed JSON and the message's id, the stream's cursor), open(), error(readyState).
// after is a cursor to continue from: the stream sends the events and requests written since, instead of starting at
// the newest. EventSource itself sends Last-Event-ID only when the browser reconnects, so a new stream names it here.
export function openStream(handlers, after = "") {
  return openStreamOn(host, handlers, after);
}

// openStreamOn subscribes to peer's stream ("" for this Host), whichever Host is on screen.
export function openStreamOn(peer, handlers, after = "") {
  const es = new EventSource(BASE + hostPath(peer, `/stream${after ? `?after=${encodeURIComponent(after)}` : ""}`));
  for (const type of ["state", "sample", "event", "request", "ping"]) {
    es.addEventListener(type, (msg) => {
      let data;
      try {
        data = JSON.parse(msg.data);
      } catch {
        return;
      }
      handlers[type]?.(data, msg.lastEventId);
    });
  }
  es.onopen = () => handlers.open?.();
  es.onerror = () => handlers.error?.(es.readyState);
  return es;
}
