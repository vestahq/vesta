// The Pools view: what each Pool decides. For every Pool the Cookbook keeps: a graph of where a request goes, drawn from
// POST /pools/explain (poolgraph.js) for the scenario chosen at the top (poolscenario.js: a preset or the controls of the
// bar, and the what-if switches in each member's popover); what the newest requests
// resolved to and the reason the Pool recorded, and who sends to it (the Harnesses' Roles and the Clients that asked).
// What the Pools view knows of a member beyond the dry run (its requests, steps and Exams) is in the foot of the popover
// of its node. The data is GET /pools?fleet=1. A Pool this Host's Cookbook holds can be edited on its graph (pooledit.js has
// the pure part): the nodes get their controls, the lit path follows the Pool as edited (the explain route's `pool`), the
// dry run of POST /pools/edit is the validation, and a save leaves a strip of where each Host is on the Cookbook. The
// exported helpers at the top are pure, for jstest.
import { ApiError, currentHost, get, getOn, post } from "./api.js";
import { colorVar } from "./colors.js";
import { compact, esc, num, stamp, unixSec } from "./format.js";
import { graphHTML, sentence } from "./poolgraph.js";
import { replayBody, replayKey, stripHTML, vsHTML } from "./poolreplay.js";
import { change, changedMembers, emptyWhatIf, peerNote, resetMember, scenarioHTML, scenarioOf, setSwitch, tokensAt, whatIfBody, whatIfCount, whatIfHTML, whatIfNote, winnerLine } from "./poolscenario.js";
import {
  addMember, canSave, memberKey, draftOf, editBarHTML, editBody, moveMember, poolOf, problemNodes, removeMember, rolloutDone, rolloutEntry, rolloutHTML,
  sameDraft, withMinVerdicts, withOrderMode, withStepMode, withUnknown,
} from "./pooledit.js";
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
// shape and who asks) on pool (an entry of GET /pools). extra.whatIf is the state to read in place of the Host's,
// extra.fresh asks the peers again, and extra.draft is a Pool as edited and not saved (pooledit.js): the request is
// decided over that Pool in place of the Cookbook's.
export function explainBody(pool, sc, extra = {}) {
  const { harness, role } = sc.client;
  const points = (pool.roles || []).some((r) => r.harness === harness && r.role === role);
  const body = { model: pool.name, shape: { ...sc.shape }, client: harness ? (points ? { harness, role } : { harness }) : {} };
  if (extra.whatIf) body.what_if = extra.whatIf;
  if (extra.fresh) body.fresh = true;
  if (extra.draft) body.pool = poolOf(extra.draft);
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
// "tall", opts.open the member whose popover is pinned, opts.whatIf the Pool's what-if state (poolscenario.js): its
// switches are in the popovers, a dot is on each member it changes, and a note under the graph says so, and opts.edit
// {invalid} that the Pool is being edited. result.real is the reply without what-if, which says what is real.
export function graphSlotHTML(pool, index, result, opts = {}) {
  if (!result) return `<p class="fsub pg-wait" role="status">Resolving…</p>`;
  if (result.error) return `<p class="pnotice bad" role="status">Could not try this request on ${esc(pool.name)}: ${esc(result.error)}</p>`;
  const byName = new Map((pool.members || []).map((m) => [m.alias, m]));
  const state = opts.whatIf;
  const reply = result.reply;
  const real = whatIfCount(state) ? result.real : reply;
  const memberOf = (name) => reply.members.find((m) => m.member === name);
  const extra = (name) => memberExtraHTML(byName.get(name)) + (memberOf(name) ? whatIfHTML(state, memberOf(name), reply, real, pool.name) : "");
  return graphHTML(reply, { layout: opts.layout, open: opts.open, id: `pg${index}`, extra, changed: changedMembers(state, reply, real), edit: opts.edit }) +
    whatIfNote(state, pool.name);
}

// poolHTML is one Pool's section; focus is the Pool the URL names, confirm the Pool whose proposed order asks to be
// written, graph the html of its graph (graphSlotHTML), replay the html of its strip of recent requests. edit says what the Pool's editing looks like: {can} when it may be
// edited (its button), {why} the sentence for a Pool that may not, {editing} while it is, and {slot} the html under the
// graph: the edit bar, or the strip of Hosts after a save.
export function poolHTML(pool, focus = "", confirm = "", graph = "", replay = "", edit = {}) {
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
  const order = pool.order ? `<span class="chip" title="The first member that can answer does, even when a later one is loaded">in list order</span>`
    : pool.fleet ? `<span class="chip" title="The first loaded member in the list answers, on whichever Host it is">loaded on any Host</span>` : "";
  const id = esc(pool.name);
  const tool = edit.editing ? `<span class="chip pe-chip" data-editing-chip>Editing</span>`
    : edit.can ? `<button type="button" class="btn sm pe-start" data-edit-start data-pool="${id}"${edit.busy ? ` disabled title="Finish editing ${esc(edit.busy)} first"` : ""}>Edit ${id}</button>`
    : edit.why ? `<span class="fsub pe-note" data-edit-why>${esc(edit.why)}</span>` : "";
  return `<section class="card panel pool${focus === pool.name ? " focus" : ""}" id="pool-${id}" data-pool="${id}"${edit.editing ? ` data-editing="1"` : ""} aria-labelledby="pool-h-${id}">` +
    `<div class="panel-head"><h2 id="pool-h-${id}" tabindex="-1" class="mono">${id}</h2>${order}${reserve}${tool}<span class="fsub psum">${esc(poolSummary(pool))}</span></div>` +
    `<div class="pg-slot" data-pool="${id}">${graph}</div>${replay}<div class="pe-slot" data-pool="${id}">${edit.slot || ""}</div>` +
    `<div class="pool-grid"><div class="pool-who"><h3 class="sub-h">Sent by</h3>${roles}</div><div class="pool-who"><h3 class="sub-h">Clients, last 7 days</h3>${clients}</div></div>` +
    `${stepHTML(pool)}<h3 class="sub-h">Newest requests</h3>${recent}${advice}${edit.editing ? "" : orderHTML(pool, confirm === pool.name)}</section>`;
}

// presetsHTML is the segmented row of requests to try, one pressed.
export function presetsHTML(selected) {
  return `<div class="seg" role="group" aria-label="Request to try on every Pool">` +
    PRESETS.map((p) => `<button type="button" data-preset="${p.id}" aria-pressed="${p.id === selected}">${esc(p.label)}</button>`).join("") + `</div>`;
}

// ---- the view ----

const TALL_MEDIA = "(max-width: 760px)"; // the graph is drawn tall, down a spine, at or under this width
const RERUN_AFTER = 150; // ms a change waits for the next one before the dry run is asked again
const ROLLOUT_EVERY_MS = 3000; // how often the strip asks the Hosts again while one still waits
const ROLLOUT_POLLS = 40; // and how many times: two minutes
const view = {
  visible: false, data: null, seq: 0, focus: "", confirm: "", scenario: scenarioOf(PRESETS[0]), whatIf: {}, sheet: false, graphs: {}, runs: {}, open: null, replay: null,
  edit: null, // the Pool being edited, one at a time: see startEdit
  rollout: null, // after a save: {pool, commit, pushError, entries, pending}
  refocus: null, // where the keyboard goes once the graph is drawn again
};
let notify = () => {};
let fail = () => {};

const layoutNow = () => (typeof matchMedia === "function" && matchMedia(TALL_MEDIA).matches ? "tall" : "wide");
const poolsOf = () => view.data?.data?.pools || [];
const cookbookOf = () => view.data?.data?.cookbook || null;
const editOf = (name) => (view.edit?.pool === name ? view.edit : null);

// editAccess says whether a Pool may be edited here: only this Host's view of its own Cookbook, and only a Pool its
// pools.json holds. {can}, {why} (a sentence for a Pool that may not), or {} when this view never edits.
function editAccess(name) {
  const cb = cookbookOf();
  if (currentHost() !== "" || !cb) return {};
  if (cb.pools_base?.[name] && cb.pools?.[name]) return { can: true };
  return { why: "Not in this Host's vesta/pools.json: it comes from a Registry or another Host. Copy it into the Cookbook's pools.json to edit it." };
}

// editOpts is what the graph needs of an edit: the members the check refuses.
function editOpts(e) {
  if (!e) return undefined;
  return { invalid: e.check.state === "invalid" ? problemNodes(e.check.problems, e.draft.members) : new Map() };
}

// graphOf is a Pool's graph as the view holds it now.
function graphOf(pool, i) {
  return graphSlotHTML(pool, i, view.graphs[pool.name], { layout: layoutNow(), open: view.open?.pool === pool.name ? view.open.member : "", whatIf: view.whatIf[pool.name], edit: editOpts(editOf(pool.name)) });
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

// sentenceOf is what the Pool's graph says answers, for the phone's sheet.
function sentenceOf(name) {
  const reply = view.graphs[name]?.reply;
  return reply ? sentence(reply).text : "";
}

// slotOf is the html under a Pool's graph: the edit bar while it is edited, else the strip of Hosts after its save.
function slotOf(name) {
  const e = editOf(name);
  if (e) return editBarHTML(e, { sentence: sentenceOf(name), presets: presetsHTML(view.replay ? "" : view.scenario.preset) });
  return view.rollout?.pool === name ? rolloutHTML(view.rollout) : "";
}

function editFor(pool) {
  const e = editOf(pool.name);
  return { ...editAccess(pool.name), editing: Boolean(e), busy: view.edit && !e ? view.edit.pool : "", slot: slotOf(pool.name) };
}

function render() {
  const el = $("pools-body");
  const d = view.data;
  el.toggleAttribute("data-editing", Boolean(view.edit));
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
    ? barHTML() + pools.map((p, i) => poolHTML(p, view.focus, view.confirm, graphOf(p, i), replayHTML(p), editFor(p))).join("")
    : NO_POOLS);
}

const POOLS_EXAMPLE = `{
  "coder": {"members": ["qwen3-coder", "devstral"]}
}`;

// NO_POOLS is the first-run state: what a Pool is, the file that declares one with an example to copy, and the guide.
const NO_POOLS = `<div class="empty lead"><span class="empty-h">No Pools yet</span>` +
  `<span class="empty-p">A Pool is one model name for a list of members, tried in order: Aliases, and a Provider's models through a Plan. ` +
  `Declare it in the Cookbook's <code>vesta/pools.json</code>:</span>` +
  `<div class="empty-snip"><pre class="mono">${esc(POOLS_EXAMPLE)}</pre>` +
  `<button class="btn sm quiet" type="button" data-copy-pools aria-label="Copy the example pools.json">Copy</button></div>` +
  `<div class="empty-acts"><a class="btn sm" href="https://getvesta.app/docs/guides/pools/" target="_blank" rel="noopener">Read the Pools guide</a></div></div>`;

const slotEl = (cls, name) => [...$("pools-body").querySelectorAll(cls)].find((el) => el.dataset.pool === name);

// editControl names the editing control of a node that has the keyboard, so it can be found again once the graph is drawn.
function editControl(el) {
  const node = el?.closest?.(".pg-node");
  if (!node?.closest(".pg-slot")) return null;
  const sel = el.hasAttribute("data-grip") ? "[data-grip]" : el.hasAttribute("data-remove") ? "[data-remove]" : el.hasAttribute("data-move") ? `[data-move="${el.dataset.move}"]` : "";
  return sel ? { member: node.dataset.member, sel } : null;
}

// focusNode puts the keyboard on control `sel` of the node of `member`, or on its handle when that control is off (the first
// node cannot move up), or on Add a member when the node is gone.
function focusNode(slot, pool, member, sel) {
  const node = member ? [...slot.querySelectorAll(".pg-node")].find((n) => n.dataset.member === member) : null;
  const to = node?.querySelector(sel);
  if (to && !to.disabled) to.focus();
  else (node?.querySelector("[data-grip]") ?? slotEl(".pe-slot", pool)?.querySelector("[data-edit-add]"))?.focus();
}

// paintGraph draws one Pool's graph again, in place: the rest of the view, and a popover the reader has open, stay, and so
// does the keyboard on a what-if switch or an editing control. When the dry run answered (`answered`) the keyboard goes where
// view.refocus says (a member removed, or one moved): the graph just drawn is the one it is for.
function paintGraph(name, answered = false) {
  const i = poolsOf().findIndex((p) => p.name === name);
  const slot = slotEl(".pg-slot", name);
  if (i < 0 || !slot) return;
  const was = document.activeElement;
  const key = was?.dataset?.whatif && slot.contains(was) ? [was.dataset.member, was.dataset.whatif] : null;
  const had = editControl(was);
  slot.innerHTML = graphOf(poolsOf()[i], i);
  if (key) [...slot.querySelectorAll("[data-whatif]")].find((el) => el.dataset.member === key[0] && el.dataset.whatif === key[1])?.focus({ preventScroll: true });
  paintVs(name);
  const bar = slotEl(".pe-slot", name)?.querySelector(".pe-sentence");
  if (bar) bar.textContent = sentenceOf(name);
  if (had) focusNode(slot, name, had.member, had.sel);
  const go = view.refocus;
  if (answered && go && go.pool === name) {
    view.refocus = null;
    focusNode(slot, name, go.member, go.sel);
  }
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

// onlyMembers is a Pool's what-if state without the members the Pool as edited no longer has: the dry run refuses one that is none.
function onlyMembers(state, names) {
  if (!state) return state;
  return { ...state, members: Object.fromEntries(Object.entries(state.members).filter(([k]) => names.includes(k))) };
}

// explainOne tries the scenario on a Pool, with its what-if state; with a what-if it also asks without, which is what the
// switches and the dots compare with. While the Pool is edited both are decided over the Pool as edited, not saved. A Pool's
// answer to a scenario the reader has since replaced is dropped. fresh asks the peers again, not from their cached state.
async function explainOne(p, fresh = false) {
  const run = (view.runs[p.name] = (view.runs[p.name] || 0) + 1);
  const draft = editOf(p.name)?.draft ?? null;
  const what = whatIfBody(draft ? onlyMembers(view.whatIf[p.name], draft.members.map(memberKey)) : view.whatIf[p.name]);
  const rec = replayOf(p);
  const key = rec ? view.replay.key : "";
  const over = (b) => (draft ? { ...b, pool: poolOf(draft) } : b);
  const body = rec ? { ...replayBody(p, rec), ...(what ? { what_if: what } : {}), ...(fresh ? { fresh: true } : {}) } : explainBody(p, view.scenario, { whatIf: what, fresh });
  let result;
  try {
    const [reply, real] = await Promise.all([
      post("/pools/explain", over(body)),
      what ? post("/pools/explain", over(rec ? replayBody(p, rec) : explainBody(p, view.scenario))).catch(() => undefined) : undefined,
    ]);
    result = { key, reply, real };
  } catch (err) {
    result = { key, error: err.message };
  }
  if (run !== view.runs[p.name]) return;
  view.graphs[p.name] = result;
  paintGraph(p.name, true);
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

// focusKey names the control that has the keyboard inside the edit bar, so it can be found again once the bar is drawn.
function focusKey(el) {
  if (!el?.closest?.(".pe")) return "";
  const attr = [...el.attributes].find((a) => a.name.startsWith("data-"));
  return attr ? `${el.tagName.toLowerCase()}[${attr.name}${attr.value ? `="${attr.value}"` : ""}]` : "";
}

// paintEdit draws a Pool's slot again (its edit bar, or the strip of Hosts), keeping the keyboard where it was.
function paintEdit(name) {
  const slot = slotEl(".pe-slot", name);
  if (!slot) return;
  const key = focusKey(document.activeElement);
  slot.innerHTML = slotOf(name);
  if (key) slot.querySelector(key)?.focus();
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
  if (!view.rollout?.pending) view.rollout = null;
  render();
  await refresh();
  if (view.rollout?.pending) void pollRollout(view.rollout);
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
  view.edit = null;
  view.rollout = null;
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

// ---- editing ----

// startEdit opens a Pool for editing: the draft is the Pool as the Cookbook's file holds it, and `base` the hash of that
// entry, which the save names so that a change made meanwhile (another tab, a pull) is refused.
function startEdit(name) {
  const cb = cookbookOf();
  if (view.edit || !cb?.pools?.[name]) return;
  const spec = draftOf(cb.pools[name]);
  view.edit = { pool: name, base: cb.pools_base[name], spec, draft: draftOf(cb.pools[name]), candidates: null, picker: false, sheet: false, saving: false,
    check: { state: "idle", problems: [], diff: "", message: "" }, conflict: null, live: "", seq: 0 };
  if (view.rollout?.pool === name) view.rollout = null;
  render();
  const phone = layoutNow() === "tall";
  if (phone) slotEl(".pool", name)?.scrollIntoView({ block: "start" });
  slotEl(".pe-slot", name)?.querySelector("[data-edit-add]")?.focus({ preventScroll: phone });
}

// stopEdit closes the editing of the Pool, with its draft; the graph goes back to the Pool as saved.
function stopEdit(name, then = "") {
  view.edit = null;
  render();
  void explainOne(poolsOf().find((p) => p.name === name) ?? { name });
  if (then) notify(then);
  slotEl(".pool", name)?.querySelector("[data-edit-start]")?.focus();
}

// changeDraft applies a change of the draft: the graph is tried again over the new Pool and the check runs again.
function changeDraft(e, draft, live) {
  e.draft = draft;
  e.conflict = null;
  e.live = live;
  e.check = { state: "checking", problems: [], diff: "", message: "" };
  paintEdit(e.pool);
  paintGraph(e.pool);
  const pool = poolsOf().find((p) => p.name === e.pool);
  if (pool) void explainOne(pool);
  void dryRun(e);
}

// dryRun is the validation: POST /pools/edit with dry, what `vesta cookbook check` says of the Pool as edited and the
// change it would make. An answer to a draft the reader has since changed is dropped.
async function dryRun(e) {
  const seq = ++e.seq;
  let check;
  try {
    const r = await post("/pools/edit", editBody(e.pool, e.base, e.draft, { dry: true }));
    check = (r.problems || []).length ? { state: "invalid", problems: r.problems, diff: r.diff || "", message: "" } : { state: "valid", problems: [], diff: r.diff || "", message: "" };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    check = refusal(e, err);
  }
  if (seq !== e.seq || view.edit !== e) return;
  e.check = check;
  paintEdit(e.pool);
  paintGraph(e.pool);
  slotEl(".pe-slot", e.pool)?.querySelector(".pe-conflict")?.scrollIntoView({ block: "nearest" });
}

// refusal files a failed edit call: a Pool that changed meanwhile, a check that failed, or any other failure.
function refusal(e, err) {
  const now = err.body?.now;
  if (err.status === 409 && err.code === "stale") {
    e.conflict = { code: "stale", pool: now?.pool, base: now?.base };
    e.sheet = true;
    return { state: "stale", problems: [], diff: "", message: `${e.pool} is out of date: Save is off until you reload it.` };
  }
  if (err.status === 400 && Array.isArray(err.body?.problems) && err.body.problems.length) return { state: "invalid", problems: err.body.problems, diff: "", message: "" };
  return { state: "error", problems: [], diff: "", message: `Could not check the change: ${err.message}` };
}

// save writes the Pool as edited to the Cookbook. A file with uncommitted changes is not written over: the panel shows them.
async function save(e, include = false) {
  if (e.saving || (!include && !canSave(e))) return;
  e.saving = true;
  e.conflict = null;
  paintEdit(e.pool);
  let reply;
  try {
    reply = await post("/pools/edit", editBody(e.pool, e.base, e.draft, { include }));
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    e.saving = false;
    if (view.edit !== e) return;
    if (err.status === 409 && err.code === "local_changes") {
      e.conflict = { code: "local_changes", diff: err.body?.now?.diff || "" };
      e.sheet = true;
    } else e.check = refusal(e, err);
    paintEdit(e.pool);
    paintGraph(e.pool);
    slotEl(".pe-slot", e.pool)?.querySelector(".pe-conflict")?.scrollIntoView({ block: "nearest" });
    return;
  }
  if (view.edit !== e) return;
  const name = e.pool;
  view.rollout = { pool: name, commit: reply.commit || "", pushError: reply.push_error || "", entries: [], pending: Boolean(reply.commit) };
  if (reply.push_error) fail(`Saved on this Host, not pushed: ${reply.push_error}`);
  else if (reply.reload_error) fail(`Saved, but this Host could not load it yet: ${reply.reload_error}`);
  view.edit = null;
  const ro = view.rollout;
  await refresh();
  if (!reply.push_error && !reply.reload_error) notify(reply.commit ? `${name} saved to the Cookbook` : `${name} already held this change`);
  slotEl(".pool", name)?.querySelector("[data-edit-start]")?.focus();
  if (ro.pending) void pollRollout(ro);
  else paintEdit(name);
}

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// pollRollout asks every Host where it is on the Cookbook (GET /metrics: its head, its Catalog error) until each is on the
// commit that was saved, or for two minutes; the strip under the Pool is drawn each time.
async function pollRollout(ro) {
  let hosts;
  try {
    hosts = await get("/hosts");
  } catch {
    hosts = [];
  }
  if (!hosts.length) hosts = [{ name: view.data?.data?.host || "this Host", self: true }];
  for (let i = 0; i < ROLLOUT_POLLS && view.rollout === ro && view.visible; i++) {
    ro.entries = await Promise.all(hosts.map(async (h) => {
      try {
        const { data } = await getOn(h.self ? "" : h.name, "/metrics");
        return rolloutEntry(h.name, data, null, ro.commit);
      } catch (err) {
        return rolloutEntry(h.name, null, err, ro.commit);
      }
    }));
    if (view.rollout !== ro) return;
    ro.pending = !rolloutDone(ro.entries);
    paintEdit(ro.pool);
    if (!ro.pending) return;
    await wait(ROLLOUT_EVERY_MS);
  }
  if (view.rollout === ro) {
    ro.pending = false;
    paintEdit(ro.pool);
  }
}

// loadCandidates reads what may join the Pool being edited, for the picker.
async function loadCandidates(e) {
  e.candidates = null;
  try {
    e.candidates = await get(`/pools/candidates?pool=${encodeURIComponent(e.pool)}`);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    e.candidates = { error: err.message };
  }
  if (view.edit !== e || !e.picker) return;
  paintEdit(e.pool);
  const slot = slotEl(".pe-slot", e.pool);
  slot?.querySelector(".pe-cand:not([disabled])")?.focus({ preventScroll: true });
  slot?.querySelector(".pe-picker")?.scrollIntoView({ block: "nearest" });
}

function openPicker(e) {
  e.picker = !e.picker;
  paintEdit(e.pool);
  if (e.picker) void loadCandidates(e);
}

function closePicker(e, focus = false) {
  if (!e.picker) return;
  e.picker = false;
  paintEdit(e.pool);
  if (focus) slotEl(".pe-slot", e.pool)?.querySelector("[data-edit-add]")?.focus();
}

// memberAt is the index in the draft of the member a node shows.
const memberAt = (e, key) => e.draft.members.findIndex((m) => (typeof m === "string" ? m : `${m.plan}:${m.model}`) === key);

// move puts the member of node `key` at place `to`; it names the move for a screen reader.
function move(e, key, to, sel) {
  const from = memberAt(e, key);
  const next = moveMember(e.draft, from, to);
  if (next === e.draft) return;
  view.refocus = { pool: e.pool, member: key, sel };
  changeDraft(e, next, `${key.split(":").pop()} moved to position ${to + 1} of ${next.members.length}.`);
}

// editClick runs a click on an editing control and says whether it was one.
function editClick(e, ev) {
  const t = ev.target;
  const start = t.closest?.("[data-edit-start]");
  if (start) {
    startEdit(start.dataset.pool);
    return true;
  }
  const ed = view.edit;
  if (!ed) return false;
  if (ed.picker && !t.closest?.(".pe-add")) closePicker(ed);
  const node = t.closest?.(".pg-node");
  const key = node?.dataset.member;
  const mv = t.closest?.("[data-move]");
  if (mv && key !== undefined) {
    const from = memberAt(ed, key);
    move(ed, key, from + Number(mv.dataset.move), mv.dataset.move === "1" ? "[data-move='1']" : "[data-move='-1']");
    return true;
  }
  if (t.closest?.("[data-remove]") && key !== undefined) {
    const i = memberAt(ed, key);
    const next = removeMember(ed.draft, i);
    const after = next.members[Math.min(i, next.members.length - 1)];
    view.refocus = { pool: ed.pool, member: after ? (typeof after === "string" ? after : `${after.plan}:${after.model}`) : "", sel: "[data-remove]" };
    changeDraft(ed, next, `${key} removed from ${ed.pool}.`);
    return true;
  }
  if (t.closest?.("[data-grip]")) return true;
  const b = t.closest?.(".pe button");
  if (!b) return false;
  if (b.hasAttribute("data-edit-add")) openPicker(ed);
  else if (b.hasAttribute("data-edit-add-close")) closePicker(ed, true);
  else if (b.hasAttribute("data-add-alias") || b.hasAttribute("data-add-plan")) {
    const next = addMember(ed.draft, b.hasAttribute("data-add-alias") ? { alias: b.dataset.addAlias } : { plan: b.dataset.addPlan, model: b.dataset.addModel });
    ed.picker = false;
    changeDraft(ed, next, `${b.hasAttribute("data-add-alias") ? b.dataset.addAlias : b.dataset.addModel} added to ${ed.pool} as member ${next.members.length}.`);
    slotEl(".pe-slot", ed.pool)?.querySelector("[data-edit-add]")?.focus();
  } else if (b.hasAttribute("data-edit-step")) changeDraft(ed, withStepMode(ed.draft, b.dataset.editStep), `Step Strategy: ${b.textContent}.`);
  else if (b.hasAttribute("data-edit-order")) {
    const said = { order: "The first member that can answer goes first.", fleet: "The first member loaded on any Host goes first.", loaded: "The member loaded on the Host that gets the request goes first." };
    changeDraft(ed, withOrderMode(ed.draft, b.dataset.editOrder), said[b.dataset.editOrder]);
  } else if (b.hasAttribute("data-edit-unknown")) changeDraft(ed, withUnknown(ed.draft, b.dataset.editUnknown), `A member with no evidence is ${b.dataset.editUnknown === "drop" ? "dropped" : "kept"}.`);
  else if (b.hasAttribute("data-edit-save")) void save(ed);
  else if (b.hasAttribute("data-edit-discard")) stopEdit(ed.pool, sameDraft(ed.draft, ed.spec) ? "" : `Discarded the changes to ${ed.pool}`);
  else if (b.hasAttribute("data-edit-sheet")) {
    ed.sheet = !ed.sheet;
    paintEdit(ed.pool);
  } else if (b.hasAttribute("data-conflict-include")) void save(ed, true);
  else if (b.hasAttribute("data-conflict-leave")) {
    ed.conflict = null;
    paintEdit(ed.pool);
  } else if (b.hasAttribute("data-conflict-reload")) reloadEdit(ed);
  else return false;
  return true;
}

// reloadEdit takes the Pool as the file holds it now: its newest entry replaces the draft, and the change is redone from there.
async function reloadEdit(e) {
  await refresh();
  const cb = cookbookOf();
  if (view.edit !== e || !cb?.pools?.[e.pool]) return;
  e.base = cb.pools_base[e.pool];
  e.spec = draftOf(cb.pools[e.pool]);
  changeDraft(e, draftOf(cb.pools[e.pool]), `${e.pool} reloaded.`);
}

// ---- dragging a member ----

// A drag lifts the node with its handle: it follows the pointer, a dashed line shows where it will land, and letting go
// there moves the member. Escape or a cancelled pointer puts it back. The buttons are the keyboard's way.
let drag = null;

function dragStart(ev) {
  const grip = ev.target.closest?.("[data-grip]");
  const e = view.edit;
  if (!grip || !e || (ev.button ?? 0) !== 0) return;
  const node = grip.closest(".pg-node");
  const graph = node.closest(".pg");
  const nodes = [...graph.querySelectorAll(".pg-node")];
  const rects = nodes.map((n) => n.getBoundingClientRect());
  const from = nodes.indexOf(node);
  const line = document.createElement("div");
  line.className = "pg-insert";
  line.hidden = true;
  graph.append(line);
  drag = { e, key: node.dataset.member, node, graph, nodes, rects, from, to: from, y0: ev.clientY, line, id: ev.pointerId, grip };
  grip.setPointerCapture?.(ev.pointerId);
  node.setAttribute("data-lifted", "1");
  ev.preventDefault();
}

function dragMove(ev) {
  if (!drag || ev.pointerId !== drag.id) return;
  const { rects, from, graph, line } = drag;
  const dy = ev.clientY - drag.y0;
  drag.node.style.transform = `translateY(${dy}px)`;
  const mid = rects[from].top + rects[from].height / 2 + dy;
  const others = rects.filter((_, i) => i !== from);
  const to = others.filter((r) => r.top + r.height / 2 < mid).length;
  drag.to = to;
  const g = graph.getBoundingClientRect();
  const at = to < others.length ? others[to].top - 7 : others[others.length - 1].bottom + 7;
  const ref = others[Math.min(to, others.length - 1)];
  line.style.top = `${at - g.top}px`;
  line.style.left = `${ref.left - g.left}px`;
  line.style.width = `${ref.width}px`;
  line.hidden = to === from;
}

function dragEnd(ev, cancel = false) {
  if (!drag || (ev && ev.pointerId !== drag.id)) return;
  const d = drag;
  drag = null;
  d.node.removeAttribute("data-lifted");
  d.node.style.transform = "";
  d.line.remove();
  if (cancel || d.to === d.from || view.edit !== d.e) return;
  move(d.e, d.key, d.to, "[data-grip]");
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
    if (e.target.closest?.("[data-copy-pools]")) {
      navigator.clipboard?.writeText(POOLS_EXAMPLE).then(() => notify("Copied"), () => fail("Could not copy: select the example and copy it"));
      return;
    }
    const reset = e.target.closest?.("[data-whatif-reset],[data-whatif-reset-all]");
    if (reset) return void resetWhatIf(reset);
    if (editClick(e, e)) return;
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
      if (view.edit) paintEdit(view.edit.pool);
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
    const verdicts = el.closest?.("[data-edit-verdicts]");
    if (verdicts && view.edit) {
      const next = withMinVerdicts(view.edit.draft, verdicts.value);
      return void changeDraft(view.edit, next, `${next.min_verdicts || 5} judged pairs make a group evidence.`);
    }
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
  body.addEventListener("pointerdown", dragStart);
  body.addEventListener("pointermove", dragMove);
  body.addEventListener("pointerup", (e) => dragEnd(e));
  body.addEventListener("pointercancel", (e) => dragEnd(e, true));
  body.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && view.sheet && e.target.closest?.(".pg-scenario")) {
      view.sheet = false;
      paintBar();
      body.querySelector(".pg-handle")?.focus();
      return;
    }
    if (e.key !== "Escape") return;
    if (drag) return void dragEnd(null, true);
    if (view.edit?.picker) {
      closePicker(view.edit, true);
      e.stopPropagation();
      return;
    }
    if (!view.open) return;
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
