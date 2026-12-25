// The Pools view: what each Pool decides. For every Pool the Cookbook keeps: a graph of where a request goes, drawn from
// POST /pools/explain (poolgraph.js) for the scenario chosen at the top (poolscenario.js: a preset or the controls of the
// bar, and the what-if switches in each member's popover); what the newest requests
// resolved to and the reason the Pool recorded, and who sends to it (the Harnesses' Roles and the Clients that asked).
// What the Pools view knows of a member beyond the dry run (its requests, steps and Exams) is in the foot of the popover
// of its node. The data is GET /pools?fleet=1. The exported helpers at the top are pure, for jstest.
import { ApiError, get, post } from "./api.js";
import { colorVar } from "./colors.js";
import { compact, esc, num, stamp, unixSec } from "./format.js";
import { graphHTML, sentence } from "./poolgraph.js";
import { replayBody, replayKey, stripHTML, vsHTML } from "./poolreplay.js";
import { change, changedMembers, emptyWhatIf, peerNote, resetMember, scenarioHTML, scenarioOf, setSwitch, tokensAt, whatIfBody, whatIfCount, whatIfHTML, whatIfNote, winnerLine } from "./poolscenario.js";
import { examStatusText, examTone, poolReasonText, skipText } from "./reasons.js";
import { clientLabel, providerName } from "./requests.js";

const $ = (id) => document.getElementById(id);
export const POOLS_WINDOW = "7d"; // how far back the counts, the Clients and the newest requests look
const RECENT_SHOWN = 6;

// reasonCounts says how a Local member's requests were chosen: "12 already loaded · 3 first that fits".
export function reasonCounts(requests) {
  return Object.entries(requests || {})
    .filter(([, n]) => n > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([reason, n]) => `${num(n)} ${poolReasonText(reason)}`)
    .join(" · ");
}

// memberUse is what a member did over the window in words: a Local member's requests by reason, a Provider member's
// calls and tokens.
export function memberUse(m) {
  if (m.plan) {
    return m.calls ? `${num(m.calls)} call${m.calls === 1 ? "" : "s"} · ${compact(m.tokens)} tokens` : "no calls reported";
  }
  const counts = reasonCounts(m.requests);
  return counts || (m.recipe ? "no requests through the Pool" : "");
}

// PRESETS are the requests the scenario bar offers, each a shape and who asks: the dry run of POST /pools/explain
// takes them as they are. A Role is sent only to a Pool the Role points at; to another Pool the same Harness asks
// without one (explainBody).
export const PRESETS = [
  { id: "short", label: "Short chat", shape: { prompt_tokens: 8000, reply_tokens: 1024, images: 0, tools: false }, client: {} },
  { id: "long", label: "Long-context coding step", shape: { prompt_tokens: 150000, reply_tokens: 8192, images: 0, tools: true }, client: {} },
  { id: "image", label: "Image request", shape: { prompt_tokens: 6000, reply_tokens: 1024, images: 1, tools: false }, client: {} },
  { id: "omp-plan", label: "omp plan", shape: { prompt_tokens: 40000, reply_tokens: 8192, images: 0, tools: true }, client: { harness: "omp", role: "plan" } },
  { id: "claude-sonnet", label: "Claude Code sonnet", shape: { prompt_tokens: 20000, reply_tokens: 4096, images: 0, tools: true }, client: { harness: "claude-code", role: "sonnet" } },
];

// explainBody is the POST /pools/explain body that tries scenario sc (a preset, or what the bar's controls made of one: a
// shape and who asks) on pool (an entry of GET /pools). extra.whatIf is the state to read in place of the Host's and
// extra.fresh asks the peers again.
export function explainBody(pool, sc, extra = {}) {
  const { harness, role } = sc.client;
  const points = (pool.roles || []).some((r) => r.harness === harness && r.role === role);
  const body = { model: pool.name, shape: { ...sc.shape }, client: harness ? (points ? { harness, role } : { harness }) : {} };
  if (extra.whatIf) body.what_if = extra.whatIf;
  if (extra.fresh) body.fresh = true;
  return body;
}

// totalRequests is every request the Pool's members answered over the window, Local and Provider.
export function totalRequests(pool) {
  const sum = (o) => Object.values(o || {}).reduce((a, b) => a + b, 0);
  return (pool.members || []).reduce((n, m) => n + (m.plan ? m.calls || 0 : sum(m.requests)), 0);
}

// poolSummary is the line under a Pool's name.
export function poolSummary(pool) {
  const n = (pool.members || []).length;
  const total = totalRequests(pool);
  return `${n} member${n === 1 ? "" : "s"} · ${total ? `${num(total)} request${total === 1 ? "" : "s"}` : "no requests"} in 7 days`;
}

// signalsText is what the Harnesses' steps said of a member over the window: how many calls it answered and, only when
// there are some, the overrides that replaced it and the cancels, retries and errors among them. "" with no steps.
export function signalsText(g) {
  if (!g || !(g.steps || g.overrides)) return "";
  const part = (n, one, many) => (n ? `${num(n)} ${n === 1 ? one : many}` : "");
  return [part(g.steps, "step", "steps"), part(g.overrides, "override", "overrides"), part(g.cancels, "cancel", "cancels"),
    part(g.retries, "retry", "retries"), part(g.errors, "error", "errors")].filter(Boolean).join(" · ");
}

// keptText is a Role's headline, the share of its last 7 days' steps that Vesta chose and the owner kept, as
// [percent, detail]; null with no steps.
export function keptText(k) {
  if (!k || !k.steps) return null;
  return [`${Math.round(k.share * 100)}%`, `${num(k.kept)} of ${num(k.steps)} steps chosen by Vesta and kept in 7 days`];
}

// recentMember names the member a request resolved to in the list of newest requests: the model and, for a Provider
// member (plan:model) or a Harness's own call (provider/model), what it went through.
export function recentMember(r) {
  if (r.api === "provider" || /^[^:/]+:/.test(r.member)) {
    const p = providerName(r.member);
    return { model: p.model, via: p.via, plan: p.plan, provider: true };
  }
  return { model: r.member, via: "", plan: false, provider: false };
}

// clientShares are a Pool's Clients with who forwarded them and their share of the busiest one's requests, 0 to 1,
// for a bar.
export function clientShares(clients) {
  const top = Math.max(1, ...(clients || []).map((c) => c.requests));
  return (clients || []).map((c) => ({ ...c, ...clientLabel(c.client), share: c.requests / top }));
}

// ---- drawing ----

// examTags is a tag for each Role's Exam status of a member: "default: exam passed", the why in its title.
export function examTags(exams) {
  return (exams || [])
    .map((e) => `<span class="tag ${examTone(e.status)}" data-exam-status="${esc(e.status)}" title="${esc(`Exam ${e.exam}, Role ${e.role}: ${e.why}`)}">${esc(e.role)}: ${esc(examStatusText(e.status))}</span>`)
    .join("");
}

// memberExtraHTML is what the Pools view knows of a member beyond the dry run, for the foot of its node's popover: its
// requests over the window, speed, the Harnesses' steps and the Exams' status per Role. "" when there is none.
export function memberExtraHTML(m) {
  if (!m) return "";
  const speed = !m.plan && m.decode_tps ? ` · <span class="num">${num(m.decode_tps, 0)} tok/s</span>` : "";
  const use = memberUse(m);
  const signals = signalsText(m.signals);
  const exams = examTags(m.exams);
  return `${use || speed ? `<div class="muse fsub">${esc(use)}${speed}</div>` : ""}` +
    `${signals ? `<div class="msig fsub" title="Steps Harnesses made on this member: what they say of the choice">${esc(signals)}</div>` : ""}` +
    `${exams ? `<div class="tags mexam">${exams}</div>` : ""}`;
}

function roleHTML(c, kept = []) {
  const k = keptText(kept.find((r) => r.harness === c.harness && r.role === c.role));
  const share = k
    ? `<span class="kept" title="${esc(k[1])}"><b class="num">${esc(k[0])}</b> kept</span>`
    : `<span class="kept muted" title="No step of this Role was reported in 7 days">no steps</span>`;
  const takes = c.model ? `<b class="mono">${esc(c.model)}</b>` : `<span class="muted">none kept</span>`;
  const mark = c.change ? ` <span class="tag need">change</span>` : "";
  const skipped = (c.skipped || []).map((s) => `<span class="tag q" title="${esc(s.member)}: ${esc(s.why)}">${esc(skipText(s))}</span>`).join("");
  return `<li><div><span class="mono who">${esc(c.harness)} · ${esc(c.role)}</span> → ${takes}${mark} ${share}</div>` +
    `<div class="fsub">${c.current ? `uses ${esc(c.current)} now. ` : ""}${esc(c.why)}</div>${skipped ? `<div class="tags">${skipped}</div>` : ""}</li>`;
}

function clientsHTML(clients) {
  return clientShares(clients).slice(0, 6).map((c) =>
    `<li><span class="cname" title="${esc(c.client)}">${esc(c.name)}${c.via ? ` <span class="via">via ${esc(c.via)}</span>` : ""}</span>` +
    `<span class="cbar" aria-hidden="true"><i style="width:${Math.max(4, Math.round(c.share * 100))}%"></i></span><span class="num cn">${num(c.requests)}</span></li>`).join("");
}

function recentHTML(list) {
  return list.slice(0, RECENT_SHOWN).map((r) => {
    const m = recentMember(r);
    const via = m.via ? ` <span class="chip" title="${esc(m.plan ? `plan ${m.via}` : `Provider ${m.via}`)}">${esc(m.via)}</span>` : "";
    const why = [r.reason ? poolReasonText(r.reason) : "", r.why].filter(Boolean).join(": ");
    const outcome = r.outcome === "ok" ? "OK" : r.outcome === "error" ? `Error${r.status >= 400 ? ` ${r.status}` : ""}` : "Cancelled";
    const { name, via: from } = clientLabel(r.client);
    const swatch = m.provider ? `<i class="sw round hollow"></i>` : `<i class="sw round" style="background:${colorVar(m.model)}"></i>`;
    return `<tr><td class="c-time">${esc(stamp(unixSec(r.at), "24h"))}</td><td class="c-client">${esc(name)}${from ? ` <span class="via">via ${esc(from)}</span>` : ""}</td>` +
      `<td class="c-model">${swatch}${esc(m.model)}${via}</td><td class="c-why">${esc(why)}</td><td class="c-host"><span class="chip">${esc(r.host)}</span></td>` +
      `<td class="c-outcome"><span class="outcome${r.outcome === "error" ? " bad" : r.outcome === "cancelled" ? " muted" : ""}">${esc(outcome)}</span></td></tr>`;
  }).join("");
}

// orderHTML is the proposal of a Pool whose saved Auditions and Exams favour another order: the button, or, once asked,
// the change to write with its confirmation. "" when there is no proposal.
export function orderHTML(pool, confirming = false) {
  if (!(pool.proposal || []).length) return "";
  const now = (pool.members || []).map((m) => m.alias);
  const name = esc(pool.name);
  if (!confirming) {
    return `<p class="pool-order"><button class="btn sm" type="button" data-order-ask data-pool="${name}">Apply proposed order</button> ` +
      `<span class="fsub">Evidence favours another order of the members.</span></p>`;
  }
  return `<div class="pool-order" role="group" aria-label="Confirm the order of ${name}"><p class="fsub">Rewrites vesta/pools.json in the Cookbook and commits it.</p>` +
    `<p>Now: <b class="mono">${esc(now.join(", "))}</b></p><p>Proposed: <b class="mono">${esc(pool.proposal.join(", "))}</b></p>` +
    `<button class="btn sm primary" type="button" data-order-write data-pool="${name}">Write the order</button> ` +
    `<button class="btn sm" type="button" data-order-cancel>Cancel</button></div>`;
}

// stepHTML is what a Pool's step Strategy did: its setting, the evidence per member and class, and per class the
// requests it saw and how many it rerouted (or would have). "" for a Pool without it.
export function stepHTML(pool) {
  const st = pool.step;
  if (!st) return "";
  const classes = ["tool-short", "tool-long", "reply-short", "reply-long"];
  const head = `<tr><th scope="col">Member</th>${classes.map((c) => `<th scope="col">${esc(c)}</th>`).join("")}</tr>`;
  const rows = (pool.members || []).map((m) =>
    `<tr><th scope="row" class="mono">${esc(m.alias)}</th>${classes.map((c) => {
      const f = (st.evidence?.[m.alias] || {})[c] || "unknown";
      return `<td><span class="tag ${f === "fit" ? "ok" : f === "unfit" ? "need" : "q"}">${esc(f)}</span></td>`;
    }).join("")}</tr>`).join("");
  const seen = (st.classes || []).map((u) =>
    `<li><b class="mono">${esc(u.class)}</b>: ${num(u.requests)} requests, ${num(u.rerouted)} rerouted. ` +
    `Ended ok/error/cancelled: all ${u.ok}/${u.errors}/${u.cancelled}, rerouted ${u.rerouted_ok}/${u.rerouted_errors}/${u.rerouted_cancelled}</li>`).join("");
  const mode = st.mode === "shadow" ? "Shadow: it records what it would drop and drops nothing." : "On.";
  return `<h3 class="sub-h">Step Strategy</h3><p class="fsub">${esc(mode)} A group counts with ${st.min_verdicts} judged pairs; a member with no evidence is ${esc(st.unknown)}.</p>` +
    `<div class="table-wrap" role="region" tabindex="0" aria-label="Evidence for ${esc(pool.name)} by class"><table class="req-table pool-step"><thead>${head}</thead><tbody>${rows}</tbody></table></div>` +
    (seen ? `<ul class="plain">${seen}</ul>` : `<p class="fsub">No request carried a class in the window.</p>`);
}

// graphSlotHTML is a Pool's graph for the result of its dry run: the graph, a notice when the dry run failed, or
// "Resolving…" while it has not answered. index keeps the ids of several graphs on a page apart; opts.layout is "wide" or
// "tall", opts.open the member whose popover is pinned and opts.whatIf the Pool's what-if state (poolscenario.js): its
// switches are in the popovers, a dot is on each member it changes, and a note under the graph says so. result.real is the
// reply without what-if, which says what is real.
export function graphSlotHTML(pool, index, result, opts = {}) {
  if (!result) return `<p class="fsub pg-wait" role="status">Resolving…</p>`;
  if (result.error) return `<p class="pnotice bad" role="status">Could not try this request on ${esc(pool.name)}: ${esc(result.error)}</p>`;
  const byName = new Map((pool.members || []).map((m) => [m.alias, m]));
  const state = opts.whatIf;
  const reply = result.reply;
  const real = whatIfCount(state) ? result.real : reply;
  const memberOf = (name) => reply.members.find((m) => m.member === name);
  const extra = (name) => memberExtraHTML(byName.get(name)) + (memberOf(name) ? whatIfHTML(state, memberOf(name), reply, real, pool.name) : "");
  return graphHTML(reply, { layout: opts.layout, open: opts.open, id: `pg${index}`, extra, changed: changedMembers(state, reply, real) }) +
    whatIfNote(state, pool.name);
}

// poolHTML is one Pool's section; focus is the Pool the URL names, confirm the Pool whose proposed order asks to be
// written, graph the html of its graph (graphSlotHTML).
export function poolHTML(pool, focus = "", confirm = "", graph = "", replay = "") {
  const roles = (pool.roles || []).length
    ? `<ul class="plain who-roles">${pool.roles.map((c) => roleHTML(c, pool.kept)).join("")}</ul>`
    : `<p class="fsub">No Role points at this Pool: no Harness takes a model from it for a Role.</p>`;
  const clients = (pool.clients || []).length
    ? `<ul class="plain who-clients">${clientsHTML(pool.clients)}</ul>`
    : `<p class="fsub">Nobody asked for this Pool's name in 7 days.</p>`;
  const recent = (pool.recent || []).length
    ? `<div class="table-wrap req-wrap" role="region" tabindex="0" aria-label="Newest requests to ${esc(pool.name)}"><table class="req-table pool-recent"><thead><tr><th scope="col">Time</th><th scope="col">Client</th><th scope="col">Resolved to</th><th scope="col">Why</th><th scope="col">Host</th><th scope="col">Outcome</th></tr></thead><tbody>${recentHTML(pool.recent)}</tbody></table></div>`
    : `<p class="fsub">No request named this Pool in 7 days.</p>`;
  const advice = (pool.advice || []).length ? `<ul class="plain advice">${pool.advice.map((a) => `<li>${esc(a)}</li>`).join("")}</ul>` : "";
  const reserve = pool.reserve ? `<span class="chip" title="This Pool may spend the quota a Plan keeps for the main session">reserve</span>` : "";
  const id = esc(pool.name);
  return `<section class="card panel pool${focus === pool.name ? " focus" : ""}" id="pool-${id}" data-pool="${id}" aria-labelledby="pool-h-${id}">` +
    `<div class="panel-head"><h2 id="pool-h-${id}" tabindex="-1" class="mono">${id}</h2>${reserve}<span class="fsub psum">${esc(poolSummary(pool))}</span></div>` +
    `<div class="pg-slot" data-pool="${id}">${graph}</div>${replay}` +
    `<div class="pool-grid"><div class="pool-who"><h3 class="sub-h">Sent by</h3>${roles}</div><div class="pool-who"><h3 class="sub-h">Clients, last 7 days</h3>${clients}</div></div>` +
    `${stepHTML(pool)}<h3 class="sub-h">Newest requests</h3>${recent}${advice}${orderHTML(pool, confirm === pool.name)}</section>`;
}

// ---- the view ----

const TALL_MEDIA = "(max-width: 760px)"; // the graph is drawn tall, down a spine, at or under this width
const view = { visible: false, data: null, seq: 0, focus: "", confirm: "", scenario: scenarioOf(PRESETS[0]), whatIf: {}, sheet: false, graphs: {}, runs: {}, open: null, replay: null };
const RERUN_AFTER = 150; // ms a change waits for the next one before the dry run is asked again
let notify = () => {};
let fail = () => {};

const layoutNow = () => (typeof matchMedia === "function" && matchMedia(TALL_MEDIA).matches ? "tall" : "wide");
const poolsOf = () => view.data?.data?.pools || [];

// graphOf is a Pool's graph as the view holds it now.
function graphOf(pool, i) {
  return graphSlotHTML(pool, i, view.graphs[pool.name], { layout: layoutNow(), open: view.open?.pool === pool.name ? view.open.member : "", whatIf: view.whatIf[pool.name] });
}

// barHTML is the scenario bar for what the view holds now: the winner sentence under the presets is the answer of the Pool
// the URL names, else of the first, and the note says how old the peers' state is.
function barHTML() {
  const pools = poolsOf();
  const pool = pools.find((p) => p.name === view.focus) ?? pools[0];
  const reply = view.graphs[pool?.name]?.reply;
  const replies = pools.map((p) => view.graphs[p.name]?.reply);
  return scenarioHTML(view.scenario, { pools, presets: PRESETS, open: view.sheet, win: reply ? winnerLine(pool.name, sentence(reply).text) : "", peers: peerNote(replies.filter(Boolean)) });
}

// replayOf is the recorded request replayed on pool, or null.
const replayOf = (pool) => (view.replay?.pool === pool.name ? (pool.recent || []).find((r) => replayKey(r) === view.replay.key) ?? null : null);

// replayHTML is a Pool's strip of recent requests and the Then vs now of the one replayed.
function replayHTML(pool) {
  const strip = stripHTML(pool, replayOf(pool) ? view.replay.key : "");
  return strip && `${strip}<div class="pg-vs" data-pool="${esc(pool.name)}" aria-live="polite">${vsOf(pool)}</div>`;
}

// vsOf is the Then vs now of a Pool; a reply that answers another request than the replayed one is not shown.
function vsOf(pool) {
  const r = replayOf(pool);
  const res = view.graphs[pool.name];
  return vsHTML(pool, r, res?.reply && res.key === view.replay?.key ? res.reply : null);
}

// paintVs draws one Pool's Then vs now again, in place.
function paintVs(name) {
  const pool = poolsOf().find((p) => p.name === name);
  const vs = [...$("pools-body").querySelectorAll(".pg-vs")].find((el) => el.dataset.pool === name);
  if (pool && vs) vs.innerHTML = vsOf(pool);
}

// setReplay replays the request keyed key on pool ("" for none): the strips show which is pressed, no preset is pressed
// while one is replayed, and the Pool is tried again. The other Pools keep the scenario.
function setReplay(pool, key) {
  const was = view.replay?.pool;
  view.replay = key ? { pool, key } : null;
  const body = $("pools-body");
  for (const b of body.querySelectorAll(".pg-req")) b.setAttribute("aria-pressed", String(Boolean(key) && b.dataset.pool === pool && b.dataset.replay === key));
  for (const b of body.querySelectorAll("[data-preset]")) b.setAttribute("aria-pressed", String(!view.replay && b.dataset.preset === view.scenario.preset));
  for (const p of poolsOf()) {
    if (p.name !== pool && p.name !== was) continue;
    paintVs(p.name);
    void explainOne(p);
  }
}

function render() {
  const el = $("pools-body");
  const d = view.data;
  if (!d) {
    el.innerHTML = `<p class="empty"><span class="empty-p">Loading…</span></p>`;
    return;
  }
  if (d.error) {
    el.innerHTML = `<p class="pnotice bad" role="status">Could not load Pools: ${esc(d.error)}</p>`;
    return;
  }
  const pools = poolsOf();
  const lost = d.data.unreachable || [];
  const notes = lost.length
    ? `<p class="pnotice" role="status">No answer from ${lost.map((p) => esc(p.reason ? `${p.name} (${p.reason})` : p.name)).join(", ")}: their members and requests are left out.</p>`
    : "";
  el.innerHTML = notes + (pools.length
    ? barHTML() + pools.map((p, i) => poolHTML(p, view.focus, view.confirm, graphOf(p, i), replayHTML(p))).join("")
    : `<p class="empty"><span class="empty-h">No Pools</span><span class="empty-p">The Cookbook's vesta/pools.json lists each Pool and its members in order: Aliases, and a Provider's models through a Plan.</span></p>`);
}

// paintGraph draws one Pool's graph again, in place: the rest of the view, and a popover the reader has open, stay.
function paintGraph(name) {
  const i = poolsOf().findIndex((p) => p.name === name);
  const slot = [...$("pools-body").querySelectorAll(".pg-slot")].find((el) => el.dataset.pool === name);
  if (i < 0 || !slot) return;
  // A switch of a what-if keeps the keyboard where it was: the graph is drawn again under it.
  const was = document.activeElement;
  const key = was?.dataset?.whatif && slot.contains(was) ? [was.dataset.member, was.dataset.whatif] : null;
  slot.innerHTML = graphOf(poolsOf()[i], i);
  if (key) [...slot.querySelectorAll("[data-whatif]")].find((el) => el.dataset.member === key[0] && el.dataset.whatif === key[1])?.focus({ preventScroll: true });
  paintVs(name);
  paintStatus();
}

// paintStatus writes the winner sentence and the peers' note of the scenario bar again, in place.
function paintStatus() {
  const bar = $("pools-body").querySelector(".pg-scenario");
  if (!bar) return;
  const html = document.createElement("div");
  html.innerHTML = barHTML();
  for (const q of [".pg-sc-win", ".pg-peers"]) {
    const next = html.querySelector(q);
    const now = bar.querySelector(q);
    if (next && now && now.textContent !== next.textContent) now.textContent = next.textContent;
  }
}

// paintBar draws the whole scenario bar again, for a change of its own options (a Preset, the Harness, the sheet); the
// control that has the keyboard keeps it, and the sheet and the row of presets stay where they were scrolled.
function paintBar() {
  const body = $("pools-body");
  const bar = body.querySelector(".pg-scenario");
  if (!bar) return;
  const id = document.activeElement?.id || (document.activeElement?.dataset?.preset ? `preset:${document.activeElement.dataset.preset}` : "");
  const seg = bar.querySelector(".seg")?.scrollLeft ?? 0;
  const top = bar.scrollTop;
  bar.outerHTML = barHTML();
  const fresh = body.querySelector(".pg-scenario");
  fresh.scrollTop = top;
  const row = fresh.querySelector(".seg");
  if (row) row.scrollLeft = seg;
  const next = id.startsWith("preset:") ? body.querySelector(`[data-preset="${id.slice(7)}"]`) : id ? document.getElementById(id) : null;
  next?.focus({ preventScroll: true });
}

// explainOne tries the scenario on a Pool, with its what-if state; with a what-if it also asks without, which is what the
// switches and the dots compare with. A Pool's answer to a scenario the reader has since replaced is dropped. fresh asks
// the peers again, not from their cached state.
async function explainOne(p, fresh = false) {
  const run = (view.runs[p.name] = (view.runs[p.name] || 0) + 1);
  const what = whatIfBody(view.whatIf[p.name]);
  const rec = replayOf(p);
  const key = rec ? view.replay.key : "";
  const body = rec ? { ...replayBody(p, rec), ...(what ? { what_if: what } : {}), ...(fresh ? { fresh: true } : {}) } : explainBody(p, view.scenario, { whatIf: what, fresh });
  let result;
  try {
    const [reply, real] = await Promise.all([
      post("/pools/explain", body),
      what ? post("/pools/explain", rec ? replayBody(p, rec) : explainBody(p, view.scenario)).catch(() => undefined) : undefined,
    ]);
    result = { key, reply, real };
  } catch (err) {
    result = { key, error: err.message };
  }
  if (run !== view.runs[p.name]) return;
  view.graphs[p.name] = result;
  paintGraph(p.name);
}

// explainAll tries the scenario on every Pool at once; each graph is drawn when its own answer arrives.
async function explainAll(fresh = false) {
  await Promise.all(poolsOf().map((p) => explainOne(p, fresh)));
}

// rerun asks the dry run again after the reader has stopped changing things for a moment: for the named Pools, or all.
let rerunTimer = 0;
const rerunPools = new Set();
let rerunFresh = false;
function rerun(names = null, fresh = false) {
  for (const n of names ?? poolsOf().map((p) => p.name)) rerunPools.add(n);
  rerunFresh ||= fresh;
  clearTimeout(rerunTimer);
  rerunTimer = setTimeout(() => {
    const names = [...rerunPools];
    const again = rerunFresh;
    rerunPools.clear();
    rerunFresh = false;
    for (const p of poolsOf()) if (names.includes(p.name)) void explainOne(p, again);
  }, RERUN_AFTER);
}

// stopRerun drops the dry runs waiting for a quiet moment.
function stopRerun() {
  clearTimeout(rerunTimer);
  rerunPools.clear();
  rerunFresh = false;
}

// pruneWhatIf drops what-if state of members a Pool no longer has: the dry run refuses a member that is none.
function pruneWhatIf() {
  for (const p of poolsOf()) {
    const state = view.whatIf[p.name];
    if (!state) continue;
    const names = new Set((p.members || []).map((m) => m.alias));
    for (const k of Object.keys(state.members)) if (!names.has(k)) delete state.members[k];
  }
}

async function refresh() {
  const seq = ++view.seq;
  let result;
  try {
    result = { data: await get(`/pools?fleet=1&since=${POOLS_WINDOW}`) };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    result = { error: err.message };
  }
  if (seq !== view.seq) return;
  view.data = result;
  pruneWhatIf();
  render();
  focusPool();
  if (!result.error) await explainAll();
}

// focusPool brings the Pool the URL names into view and puts the keyboard on its heading.
function focusPool() {
  if (!view.focus || !view.visible) return;
  const h = document.getElementById(`pool-h-${view.focus}`);
  if (!h) return;
  h.closest(".pool")?.scrollIntoView({ block: "start" });
  h.focus({ preventScroll: true });
}

// showPools loads and draws the view.
export async function showPools() {
  view.visible = true;
  view.graphs = {};
  view.open = null;
  $("pools-body").removeAttribute("data-sheet");
  render();
  await refresh();
}

export function hidePools() {
  view.visible = false;
}

// poolsNav is what the URL says about the view: the Pool on screen.
export function poolsNav() {
  return { pool: view.focus };
}

// setPoolsNav applies the Pool a URL names ("" for none) without loading.
export function setPoolsNav({ pool }) {
  view.focus = pool || "";
}

// setPoolsHost drops what was loaded for the Host before, so a switch never shows one Host's Pools as another's.
export function setPoolsHost() {
  view.seq++;
  view.runs = {};
  view.replay = null;
  view.whatIf = {};
  stopRerun();
  view.data = null;
  view.graphs = {};
  view.open = null;
  $("pools-body").removeAttribute("data-sheet");
  render();
}

async function writeOrder(name) {
  const pool = poolsOf().find((p) => p.name === name);
  if (!pool?.proposal) return;
  view.confirm = "";
  try {
    const reply = await post("/pools/order", { pool: name, members: pool.proposal });
    if (reply?.push_error) fail("Order written and committed, but not pushed");
    else notify(`Order of ${name} written to the Cookbook`);
  } catch (err) {
    fail(`Could not write the order: ${err.message}`);
  }
  await refresh();
}

// pin opens the popover of node (a .pg-node), or closes it when it is the one open; no node closes the open one. The
// popovers also open on hover and focus, by CSS; this is the one a click keeps.
function pin(node) {
  const body = $("pools-body");
  const same = node && view.open && view.open.pool === node.closest(".pool")?.dataset.pool && view.open.member === node.dataset.member;
  for (const n of body.querySelectorAll(".pg-node[data-open]")) {
    n.removeAttribute("data-open");
    n.querySelector(".pg-name")?.setAttribute("aria-expanded", "false");
  }
  view.open = null;
  body.toggleAttribute("data-sheet", Boolean(node) && !same && Boolean(node.closest(".pg-tall")));
  if (!node || same) return;
  view.open = { pool: node.closest(".pool").dataset.pool, member: node.dataset.member };
  node.setAttribute("data-open", "1");
  node.querySelector(".pg-name")?.setAttribute("aria-expanded", "true");
  if (node.closest(".pg-tall")) node.scrollIntoView({ block: "start" });
}

// setScenario changes one field of the scenario: no preset is pressed then, the prompt size says what it is, and every Pool
// is tried again.
function setScenario(field, value) {
  view.scenario = change(view.scenario, field, value);
  clearReplay();
  const body = $("pools-body");
  for (const x of body.querySelectorAll("[data-preset]")) x.setAttribute("aria-pressed", "false");
  if (field === "tokens") {
    const out = body.querySelector("#pg-tokens-out");
    if (out) out.textContent = `${compact(value)} tokens`;
    body.querySelector("#pg-tokens")?.setAttribute("aria-valuetext", `${compact(value)} tokens`);
  }
  rerun();
}

// clearReplay ends the replay of a scenario change: the strips show none pressed and Then vs now goes.
function clearReplay() {
  if (!view.replay) return;
  const pool = view.replay.pool;
  view.replay = null;
  for (const b of $("pools-body").querySelectorAll(".pg-req")) b.setAttribute("aria-pressed", "false");
  paintVs(pool);
}

// setWhatIf applies a switch of a member's popover to its Pool's state. The popover stays open under the pointer and the
// keyboard while the graph is drawn again.
function setWhatIf(input) {
  const { pool, member } = input.dataset;
  const reply = view.graphs[pool]?.reply;
  if (!reply) return;
  view.whatIf[pool] = setSwitch(view.whatIf[pool] ?? emptyWhatIf(), member, input.dataset.whatif, input.checked, reply);
  const node = input.closest(".pg-node");
  if (node && !node.hasAttribute("data-open")) pin(node);
  rerun([pool]);
}

// resetWhatIf takes a member's what-if state, or the whole Pool's, back to the real one.
function resetWhatIf(button) {
  const { pool, member } = button.dataset;
  const reply = view.graphs[pool]?.reply;
  if (!reply || !view.whatIf[pool]) return;
  view.whatIf[pool] = member ? resetMember(view.whatIf[pool], member, reply) : emptyWhatIf();
  rerun([pool]);
}

// initPools wires the view's buttons. deps.notify and deps.fail show messages.
export function initPools(deps) {
  notify = deps.notify;
  fail = deps.fail;
  const body = $("pools-body");
  body.addEventListener("click", (e) => {
    if (e.target.closest?.(".pg-close")) return void pin(null);
    const reset = e.target.closest?.("[data-whatif-reset],[data-whatif-reset-all]");
    if (reset) return void resetWhatIf(reset);
    const node = e.target.closest?.(".pg-node");
    if (node || view.open) {
      if (!e.target.closest?.(".pg-pop")) pin(node);
      if (node) return;
    }
    const b = e.target.closest?.("button");
    if (!b) return;
    if (b.hasAttribute("data-preset")) {
      view.scenario = scenarioOf(PRESETS.find((p) => p.id === b.dataset.preset) ?? PRESETS[0]);
      clearReplay();
      paintBar();
      return void rerun();
    }
    if (b.hasAttribute("data-replay")) {
      const on = view.replay?.pool === b.dataset.pool && view.replay.key === b.dataset.replay;
      return void setReplay(b.dataset.pool, on ? "" : b.dataset.replay);
    }
    if (b.hasAttribute("data-replay-back")) {
      const pool = view.replay?.pool;
      setReplay(pool, "");
      return void body.querySelector(`.pg-req[data-pool="${pool}"]`)?.focus();
    }
    if (b.hasAttribute("data-sheet")) {
      view.sheet = !view.sheet;
      return void paintBar();
    }
    if (b.hasAttribute("data-sc-fresh")) return void rerun(null, true);
    if (b.hasAttribute("data-order-ask")) view.confirm = b.dataset.pool;
    else if (b.hasAttribute("data-order-cancel")) view.confirm = "";
    else if (b.hasAttribute("data-order-write")) return void writeOrder(b.dataset.pool);
    else return;
    render();
  });
  // A control of the scenario bar changes the request, a switch of a popover the what-if state of its Pool: either way the
  // dry run is asked again, for the Pools it concerns, once the reader pauses.
  body.addEventListener("input", (e) => {
    if (e.target.dataset?.sc === "tokens") setScenario("tokens", tokensAt(Number(e.target.value)));
  });
  body.addEventListener("change", (e) => {
    const el = e.target;
    if (el.dataset?.whatif) return void setWhatIf(el);
    const field = el.dataset?.sc;
    if (!field || field === "tokens") return;
    setScenario(field, el.type === "checkbox" ? el.checked : el.value);
    if (field === "harness") paintBar();
  });
  // A popover that opens on keyboard focus is gone the instant the focus leaves the name to enter it, so Tab from a name that
  // has what-if switches pins the popover first; the focus moving to another part of the page lets go of it again.
  body.addEventListener("keydown", (e) => {
    const name = e.key === "Tab" && !e.shiftKey && e.target.matches?.(".pg-name") ? e.target.closest(".pg-node") : null;
    if (name?.querySelector("[data-whatif]") && !name.hasAttribute("data-open")) pin(name);
  });
  body.addEventListener("focusin", (e) => {
    if (!view.open || !e.target.matches?.(":focus-visible")) return;
    const node = e.target.closest?.(".pg-node");
    if (!node || node.dataset.member !== view.open.member || node.closest(".pool").dataset.pool !== view.open.pool) pin(null);
  });
  body.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && view.sheet && e.target.closest?.(".pg-scenario")) {
      view.sheet = false;
      paintBar();
      body.querySelector(".pg-handle")?.focus();
      return;
    }
    if (e.key !== "Escape" || !view.open) return;
    const name = body.querySelector(".pg-node[data-open] .pg-name");
    pin(null);
    name?.focus();
  });
  if (typeof matchMedia === "function") {
    matchMedia(TALL_MEDIA).addEventListener("change", () => {
      pin(null);
      if (view.visible && view.data && !view.data.error) for (const p of poolsOf()) paintGraph(p.name);
    });
  }
}
