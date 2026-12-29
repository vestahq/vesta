// Recent requests table: newest first, at most REQUEST_CAP rows, one row per id.
import { colorVar } from "./colors.js";
import { esc, num, seconds, stamp, unixSec } from "./format.js";
import { poolReasonShort, poolReasonText } from "./reasons.js";

const $ = (id) => document.getElementById(id);
export const REQUEST_CAP = 20; // table rows, and added by each press of Show more

const OUTCOME = {
  ok: '<span class="outcome">OK</span>',
  cancelled: '<span class="outcome muted">Cancelled</span>',
};

// outcomeCell says how the request ended; a failure names its HTTP status when it was an error status (a stream that broke after a 200 has none worth showing).
function outcomeCell(r) {
  if (r.outcome === "error") return `<span class="outcome bad">Error${r.status >= 400 ? ` ${r.status}` : ""}</span>`;
  return OUTCOME[r.outcome] ?? `<span>${esc(r.outcome)}</span>`;
}

// poolCell names the Pool a request asked for, a link to that Pool's page, and why it chose its member in a word or two;
// the title carries the reason in full and, for a Provider member, the Plan's state. A request that named an Alias or
// recipe has an empty cell.
function poolCell(r) {
  if (!r.pool) return "";
  const full = [r.pool_reason ? poolReasonText(r.pool_reason) : "", r.pool_why].filter(Boolean).join(": ");
  const title = ` title="${esc(full ? `${r.pool}: ${full}` : r.pool)}"`;
  const why = r.pool_reason ? `<span class="pwhy">${esc(poolReasonShort(r.pool_reason))}</span>` : "";
  return `<a class="poolref" href="#view=pools&amp;pool=${encodeURIComponent(r.pool)}"${title}>${esc(r.pool)}</a>${why}`;
}

// clientLabel splits a Client's name into who asked and, for a request a peer Host forwarded ("peer-vicuna/omp"), which
// Host forwarded it.
export function clientLabel(name) {
  const m = /^peer-([^/]+)\/(.+)$/.exec(name);
  return m ? { name: m[2], via: m[1] } : { name, via: "" };
}

// providerName reads what a Provider call's record names: a Pool member "max:claude-sonnet-5-5" is the model through the
// plan max; a Harness's own "anthropic/claude-opus-5-5" is the model of that Provider. plan says which of the two it was.
export function providerName(recipe) {
  const colon = recipe.indexOf(":");
  const slash = recipe.indexOf("/");
  if (colon > 0 && (slash < 0 || colon < slash)) return { model: recipe.slice(colon + 1), via: recipe.slice(0, colon), plan: true };
  if (slash > 0) return { model: recipe.slice(slash + 1), via: recipe.slice(0, slash), plan: false };
  return { model: recipe, via: "", plan: false };
}

// folderName is a folder short enough for a row: the home directory as ~, and of a deep path the last two names, which
// tell one worktree from another. "" is a folder that is not known.
export function folderName(cwd) {
  if (!cwd) return "folder not known";
  const path = cwd.replace(/^(\/(home|Users)\/[^/]+|\/root)(?=\/|$)/, "~");
  const parts = path.split("/");
  return parts.length <= 3 ? path : `…/${parts.slice(-2).join("/")}`;
}

// clientCell is who asked and, when its session said so, the folder it asked from.
function clientCell(r) {
  const { name, via } = clientLabel(r.client);
  const folder = r.cwd ? `<span class="folder" title="${esc(`${r.cwd}${r.session ? `\nSession ${r.session}` : ""}`)}">${esc(folderName(r.cwd))}</span>` : "";
  return `<td class="c-client${folder ? " in" : ""}" title="${esc(r.client)}">${esc(name)}${via ? ` <span class="via">via ${esc(via)}</span>` : ""}${folder}</td>`;
}

// modelCell is the model a request went to: a Local model with its colour and effort level; a Provider call with an open
// mark, the model and the plan or Provider it went through.
function modelCell(r, model, color) {
  if (r.api === "provider") {
    const p = providerName(model);
    const via = p.via ? ` <span class="chip" title="${esc(p.plan ? `through plan ${p.via}` : `Provider ${p.via}`)}">${esc(p.via)}</span>` : "";
    return `<td class="c-model"><i class="sw round hollow" title="A Provider call a Harness reported"></i>${esc(p.model)}${via}</td>`;
  }
  const effort = r.effort ? ` <span class="tag q">${esc(r.effort)}</span>` : "";
  const shared = r.shared ? ` <span class="tag q" title="Another Deployment held the card while this ran (a Group): the speed is not the model's own and stays out of its baseline">shared</span>` : "";
  return `<td class="c-model"><i class="sw round" style="background:${color}"></i>${esc(model)}${effort}${shared}</td>`;
}

// detailRow is the row under a request that is opened: what the table has no column for.
function detailRow(r, cols) {
  const num0 = (n) => num(n);
  const pool = r.pool ? [r.pool, r.pool_reason ? poolReasonText(r.pool_reason) : "", r.pool_why].filter(Boolean).join(" · ") : "none (asked for a model by name)";
  const { name, via } = clientLabel(r.client);
  const speeds = r.api === "provider"
    ? `not reported by a Provider call${r.ttft_ms > 0 ? `, TTFT ${seconds(r.ttft_ms / 1000, 2)}` : ""}${r.duration_ms > 0 ? `, ${seconds(r.duration_ms / 1000, 1)} in all` : ""}`
    : [r.prefill_tps > 0 ? `prefill ${num(r.prefill_tps, 0)} tok/s` : "", r.decode_tps > 0 ? `decode ${num(r.decode_tps, 1)} tok/s` : "",
      r.ttft_ms > 0 ? `TTFT ${seconds(r.ttft_ms / 1000, 2)}` : "", r.duration_ms > 0 ? `${seconds(r.duration_ms / 1000, 1)} in all` : ""].filter(Boolean).join(" · ") || "not measured";
  const item = (k, v, cls = "") => `<div><dt>${k}</dt><dd${cls ? ` class="${cls}"` : ""}>${v}</dd></div>`;
  return `<tr class="req-detail"><td colspan="${cols}"><dl>` +
    item("Request ID", esc(r.request_id || "not recorded"), "mono sel") +
    item("Client", `${esc(name)}${via ? ` via ${esc(via)}` : ""}`) +
    (r.cwd ? item("Folder", esc(r.cwd), "mono sel") : "") +
    (r.session ? item("Session", esc(r.session), "mono sel") : "") +
    item("Pool", esc(pool)) +
    item("Tokens", `${num0(r.prompt_tokens)} in · ${num0(r.cached_tokens)} cached · ${num0(r.output_tokens)} out`) +
    item("Speed", esc(speeds)) +
    (r.shared ? item("Card", "shared with another Deployment while this ran; counted apart from the model's solo speed") : "") +
    item("Call", esc(`${r.api || "chat"}${r.status ? `, status ${r.status}` : ""}${r.effort ? `, effort ${r.effort}` : ""}`)) +
    `</dl></td></tr>`;
}

// markPoolColumn hides a table's Pool column while no row of list names a Pool: it would be an empty column.
export function markPoolColumn(tbody, list) {
  tbody.closest("table").classList.toggle("no-pool", !list.some((r) => r.pool));
}

let rows = []; // StoredRequest objects, newest first
let failure = ""; // why GET /requests failed; "" when it did not

// capRequests sorts newest first, keeps the first record for each id and caps the list.
export function capRequests(list) {
  const seen = new Set();
  const out = [];
  for (const r of [...list].sort((a, b) => b.id - a.id)) {
    if (seen.has(r.id)) continue;
    seen.add(r.id);
    out.push(r);
    if (out.length === REQUEST_CAP) break;
  }
  return out;
}

// idCell holds the request id the endpoint answered with (X-Request-Id), for matching an error a Harness shows to this
// row. A table hides it, the row's title shows it; a phone's layout writes it as the last line, selectable in one tap.
// Rows made before ids existed have none and the cell stays empty.
function idCell(r) {
  return `<td class="c-rid">${esc(r.request_id || "")}</td>`;
}

// requestRow renders one table row. Client and model text are escaped. A zero tokens/s or TTFT means no
// measurement, shown as an em dash. The cell classes drive the compact layout of a phone; nm marks a missing measurement, which the phone hides.
// The Fleet view's table passes opts: host adds a Host cell after Time, time is the request's time in page seconds (a
// Host's clock corrected), model is the alias to show and color the series colour that marks it, and key makes the time a
// button that opens the row (open says it is) with what the columns leave out.
export function requestRow(r, aliases = new Map(), opts = {}) {
  const model = opts.model ?? (aliases.get(r.deployment) || r.deployment || r.recipe);
  const tps = r.decode_tps > 0 ? num(r.decode_tps, 1) : "—";
  const ttft = r.ttft_ms > 0 ? seconds(r.ttft_ms / 1000, 2) : "—";
  const host = opts.host === undefined ? "" : `<td class="c-host"><span class="chip">${esc(opts.host)}</span></td>`;
  const title = r.request_id ? ` title="${esc(`Request ID ${r.request_id}`)}"` : "";
  const when = esc(stamp(Math.round(opts.time ?? unixSec(r.at)), "24h"));
  const time = opts.key === undefined ? when
    : `<button type="button" class="rowbtn" data-open="${esc(opts.key)}" aria-expanded="${opts.open ? "true" : "false"}" aria-label="Details of the request at ${when}">${when}</button>`;
  const provider = r.api === "provider";
  const tpsTitle = provider ? ` title="A Provider call has no decode speed: Vesta does not see its tokens flow"` : "";
  const row =
    `<tr data-id="${r.id}"${opts.key === undefined ? "" : ` data-key="${esc(opts.key)}"`}${opts.open ? ' class="open"' : ""}${title}>` +
    `<td class="c-time">${time}</td>` +
    host +
    clientCell(r) +
    modelCell(r, model, opts.color ?? colorVar(model)) +
    `<td class="c-pool">${poolCell(r)}</td>` +
    `<td class="c-tokens r">${num(r.prompt_tokens)} / ${num(r.cached_tokens)} / ${num(r.output_tokens)}</td>` +
    `<td class="c-tps r${r.decode_tps > 0 ? "" : " nm"}"${tpsTitle}>${tps}</td>` +
    `<td class="c-ttft r${r.ttft_ms > 0 ? "" : " nm"}">${ttft}</td>` +
    `<td class="c-outcome">${outcomeCell(r)}</td>` +
    idCell(r) +
    `</tr>`;
  return opts.open ? row + detailRow(r, host ? 10 : 9) : row;
}

let aliases = new Map(); // deployment name (recipe Short) -> alias, from the status models

// setRequestAliases takes the status models so rows show "inkling" instead of the long deployment name.
export function setRequestAliases(models) {
  aliases = new Map((models || []).map((m) => [m.name, m.alias]));
  paint();
}

let emptyHead = "No requests yet";
let emptyBody = "";

let drill = null; // what was picked on the charts (activity.js onDrill), or null for the newest requests
let shown = REQUEST_CAP;

// drillHTML says which requests a table lists after a pick on the charts, and how to get the newest back.
export function drillHTML(d) {
  const n = d.rows.length;
  const count = d.loading ? "Reading…" : d.error ? `Could not read them: ${d.error}` : `${d.more ? `the newest ${n}` : n} request${n === 1 ? "" : "s"}`;
  return `<span><b>${esc(d.title)}</b> <span class="num">${esc(count)}</span></span><button type="button" class="link-btn" data-undrill>Back to the newest</button>`;
}

function paint() {
  const all = drill ? drill.rows : rows;
  const list = all.slice(0, shown);
  $("req-h").textContent = drill ? "Requests behind the charts" : "Recent requests";
  $("req-drill").hidden = !drill;
  if (drill) $("req-drill").innerHTML = drillHTML(drill);
  $("req-rows").innerHTML = list.map((r) => requestRow(r, aliases)).join("");
  markPoolColumn($("req-rows"), list);
  const empty = $("req-empty");
  empty.hidden = list.length > 0 || Boolean(drill?.loading);
  empty.querySelector(".empty-h").textContent = drill ? "No request ran then" : failure ? "Could not load requests" : emptyHead;
  empty.querySelector(".empty-p").textContent = drill ? "Load without a request came from outside Vesta, or from a request still running." : failure || emptyBody;
  $("req-count").textContent = list.length ? `${list.length}${drill ? ` of ${all.length}` : ""} shown` : "";
  $("req-more").hidden = all.length <= list.length;
  $("req-foot").hidden = Boolean(drill);
}

// setRequestDrill lists the requests behind a pick on the charts, newest first, or the newest again (null).
export function setRequestDrill(d) {
  if (d?.title !== drill?.title) shown = REQUEST_CAP;
  drill = d && { ...d, rows: d.rows.map(({ r }) => r).sort((a, b) => b.id - a.id) };
  paint();
}

// initRequests writes the static footer. Rows come from renderRequests, prependRequest and setRequestDrill; undrill is
// called to go back from the last.
export function initRequests({ undrill }) {
  $("req-drill").addEventListener("click", (event) => {
    if (event.target.closest("[data-undrill]")) undrill();
  });
  $("req-more").addEventListener("click", () => {
    shown += REQUEST_CAP;
    paint();
  });
  const empty = $("req-empty");
  emptyHead = empty.querySelector(".empty-h").textContent;
  emptyBody = empty.querySelector(".empty-p").textContent;
  $("req-foot").textContent = `Shows up to ${REQUEST_CAP} recent requests.`;
}

// renderRequests replaces the table with a list from GET /requests.
export function renderRequests(list) {
  failure = "";
  rows = capRequests(list);
  paint();
}

// renderRequestsFailure empties the table and says why GET /requests failed.
export function renderRequestsFailure(message) {
  failure = message || "unknown error";
  rows = [];
  paint();
}

// prependRequest adds one finished request at the top. A repeated id is ignored.
export function prependRequest(req) {
  if (rows.some((r) => r.id === req.id)) return;
  failure = "";
  rows = capRequests([req, ...rows]);
  paint();
}
