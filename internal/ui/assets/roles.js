// The Roles view: what `vesta roles` shows (each Harness's claimed Roles, the model they use now and the one their Pool
// recommends), then each Role's evidence (evidence.js: Exam results first), with the Auditions' tallies collapsed under
// them as "pairwise (optional)", and the blind pair page where Genar judges a candidate's answer against the reference's. The exported helpers at the top are pure, for jstest.
import { ApiError, get, post } from "./api.js";
import { compact, esc, percent, seconds } from "./format.js";
import { plansTableHTML } from "./plans.js";
import { effectText, examStatusText, examTone, skipText } from "./reasons.js";
import {
  afterRender, evidenceHTML, evidenceReady, initEvidence, loadEvidence, onClick as evidenceClick, resetEvidence, reviewing,
  setEvidenceRoles, stopEvidence,
} from "./evidence.js";

const $ = (id) => document.getElementById(id);

/** Which key judges which side: 1 prefers A, 2 calls them the same, 3 prefers B. */
const KEYS = { 1: "A", 2: "tie", 3: "B" };
const NONE_SINCE_START = "(none since the start of the session)";

// pickOfKey is the pick a pressed key stands for, or "" for any other key.
export function pickOfKey(key) {
  return KEYS[key] || "";
}

/** What each pick says, for naming the verdict an Undo takes back. */
const PICK_LABELS = { A: "A better", tie: "Same", B: "B better" };

// undoLabel names a verdict the Undo takes back: "A better", "Same" or "B better".
export function undoLabel(pick) {
  return PICK_LABELS[pick] || pick;
}

// isUndoKey is whether a pressed key takes back the last verdict.
export function isUndoKey(key) {
  return key === "u" || key === "U";
}

// saveReasons lists why saving an Audition now needs a second look: answers still to judge, a stale reference, a
// tie-or-win share below saveMin (whole percent, what GET /auditions answers as save_min; none when absent).
// Empty when nothing speaks against saving.
export function saveReasons(a, saveMin) {
  const reasons = [];
  if (a.left > 0) reasons.push(`${a.left} pair${a.left === 1 ? "" : "s"} not judged yet`);
  if (a.stale) reasons.push("the reference is stale");
  if (saveMin > 0 && a.n > 0 && 100 * (a.win + a.tie) < saveMin * a.n) {
    reasons.push(`${tieOrWin(a)}% tie or win, under the ${saveMin}% a result should reach`);
  }
  return reasons;
}

// saveConfirmText is the question the card asks before saving a partial, stale or weak Audition: "4 pairs not judged
// yet; save anyway?"
export function saveConfirmText(a, saveMin) {
  const text = `${saveReasons(a, saveMin).join("; ")}; save anyway?`;
  return text[0].toUpperCase() + text.slice(1);
}

// tieOrWin is the share of judged pairs where the candidate was not worse, in whole percent, or null with none judged.
export function tieOrWin(t) {
  const n = t.n ?? t.win + t.tie + t.loss;
  return n > 0 ? Math.round(((t.win + t.tie) / n) * 100) : null;
}

// pctText writes a tie-or-win share: "82%", or an em dash with nothing judged.
export function pctText(t) {
  return percent(tieOrWin(t));
}

// tallyText writes wins, ties and losses of the candidate: "12 W · 8 T · 5 L".
export function tallyText(t) {
  return `${t.win} W · ${t.tie} T · ${t.loss} L`;
}

// groupRows lists an Audition's per-group tallies by group name, with their tie-or-win share.
export function groupRows(groups) {
  return Object.keys(groups || {})
    .sort()
    .map((group) => ({ group, ...groups[group], pct: tieOrWin(groups[group]) }));
}

// usdText writes an API-equivalent cost with the precision its size needs, or an em dash when absent.
export function usdText(x) {
  if (x === null || x === undefined || Number.isNaN(x)) return "—";
  if (x === 0) return "$0";
  const digits = x >= 1 ? 2 : x >= 0.01 ? 3 : 4;
  return `$${Number(x).toFixed(digits)}`;
}

// pairText writes "candidate / reference" values with one formatter.
export function pairText(p, fmt) {
  return `${fmt(p?.candidate)} / ${fmt(p?.reference)}`;
}

// unpricedNote says how many judged steps carry the candidate's real cost, not the comparable one; "" when none do.
export function unpricedNote(a) {
  const n = a?.unpriced ?? 0;
  if (!(n > 0)) return "";
  return `<span class="fine" title="No learned price for the candidate on these steps: its cost there is what omp recorded for the replay, which writes the whole context to the cache">${n} unpriced</span>`;
}

// auditionKey identifies an Audition among the others.
export function auditionKey(a) {
  return `${a.role}\u0000${a.candidate}`;
}

// auditionsByRole groups Auditions by Role, in Role order, each group's candidates in the order given.
export function auditionsByRole(auditions) {
  const out = new Map();
  for (const a of [...auditions].sort((x, y) => x.role.localeCompare(y.role))) {
    if (!out.has(a.role)) out.set(a.role, []);
    out.get(a.role).push(a);
  }
  return out;
}

// unreachableText is the notice for the peers a Fleet report could not read: "No answer from guanaco (timeout), dev-old
// (older vesta)". Each entry is {name, reason} as GET /roles answers it, or a bare name from an older vesta (a peer seen
// through the Host switcher).
export function unreachableText(peers) {
  const one = (p) => (typeof p === "string" ? p : p.reason ? `${p.name} (${p.reason})` : p.name);
  return `No answer from ${peers.map(one).join(", ")}`;
}

// harnessesOf groups the Roles' Choices by Harness, in the order given.
export function harnessesOf(choices) {
  const out = new Map();
  for (const c of choices) {
    if (!out.has(c.harness)) out.set(c.harness, []);
    out.get(c.harness).push(c);
  }
  return out;
}

// verdictBody is the POST /auditions/verdicts body for a pick on the pair on screen.
export function verdictBody(next, pick, note) {
  return { sample: next.sample.id, candidate: next.candidate, pick, note: note.trim() };
}

// judgePath is GET /auditions/next for an optional Role and candidate.
export function judgePath(filter) {
  const q = new URLSearchParams();
  if (filter.role) q.set("role", filter.role);
  if (filter.candidate) q.set("candidate", filter.candidate);
  const s = q.toString();
  return s ? `/auditions/next?${s}` : "/auditions/next";
}

// judgeTitle names what is being judged: "default · anthropic/claude-haiku" or "all Auditions".
export function judgeTitle(filter) {
  const parts = [filter.role, filter.candidate].filter(Boolean);
  return parts.length ? parts.join(" · ") : "all Auditions";
}

// choiceRowHTML is one row of a Harness's Roles table.
// examHTML is what the Exam that covers a Role says of the models in its Pool, as a tag per model with its why in the
// title, then the advice lines; "" for a Role no Exam covers (its Pool's members then need an Audition).
export function examHTML(x) {
  if (!x) return "";
  const tags = (x.members || [])
    .filter((m) => m.in_pool)
    .map((m) => `<span class="tag ${examTone(m.status)}" data-exam-status="${esc(m.status)}" title="${esc(m.why)}">${esc(m.member)}: ${esc(examStatusText(m.status))}</span>`)
    .join("");
  const advice = (x.advice || []).map((a) => `<li>${esc(a)}</li>`).join("");
  return `<div class="exam" data-exam="${esc(x.exam)}"><div class="fsub">Exam ${esc(x.exam)}, compared with ${esc(x.reference)}</div>` +
    `<div class="tags">${tags}</div>${advice ? `<ul class="plain advice fsub">${advice}</ul>` : ""}</div>`;
}

export function choiceRowHTML(c) {
  // A model id stays on one line: it is cut with an ellipsis, its full text in the title, not broken at a hyphen.
  const id = (text) => `<span class="mono id" title="${esc(text)}">${esc(text)}</span>`;
  const now = c.current ? id(c.current) : `<span class="muted">its own default</span>`;
  const next = c.model ? id(c.model) : `<span class="muted">none: every member is out of the running</span>`;
  const mark = c.change ? `<span class="tag need">change</span>` : "";
  const skipped = (c.skipped || [])
    .map((s) => `<span class="tag q" title="${esc(s.member)}: ${esc(effectText(s.why))}">${esc(skipText(s))}</span>`)
    .join("");
  return `<tr><td class="strong">${esc(c.role)}</td><td class="wrap" data-label="Now">${now}</td><td class="wrap" data-label="Recommended"><div class="idrow">${next}${mark}</div></td>` +
    `<td class="wrap" data-label="Why"><div>${esc(c.why)}</div>${skipped ? `<div class="tags">${skipped}</div>` : ""}${examHTML(c.exam)}</td></tr>`;
}

// harnessHTML is one Harness's Roles table.
export function harnessHTML(harness, choices) {
  return `<section class="roles-harness" aria-label="${esc(harness)} Roles"><h3>${esc(harness)}</h3>` +
    `<div class="table-wrap" role="region" tabindex="0" aria-label="${esc(harness)} Roles table"><table class="roles-table"><thead><tr><th scope="col">Role</th><th scope="col">Now</th>` +
    `<th scope="col">Recommended</th><th scope="col">Why</th></tr></thead><tbody>` +
    `${choices.map(choiceRowHTML).join("")}</tbody></table></div></section>`;
}

// groupTableHTML is an Audition's per-group rows; label names the table for a screen reader, so two Auditions' tables differ.
export function groupTableHTML(groups, label = "Results by group") {
  const rows = groupRows(groups);
  if (!rows.length) return "";
  const body = rows
    .map((g) => `<tr><td class="strong">${esc(g.group)}</td><td class="r">${g.n}</td><td class="r">${pctText(g)}</td>` +
      `<td class="r">${g.win}</td><td class="r">${g.tie}</td><td class="r">${g.loss}</td></tr>`)
    .join("");
  return `<div class="table-wrap" role="region" tabindex="0" aria-label="${esc(label)}"><table class="group-table"><thead><tr><th scope="col">Group</th>` +
    `<th scope="col" class="r">Judged</th><th scope="col" class="r">Tie or win</th><th scope="col" class="r">Wins</th>` +
    `<th scope="col" class="r">Ties</th><th scope="col" class="r">Losses</th></tr></thead><tbody>${body}</tbody></table></div>`;
}

// saveNoteHTML says what saving an Audition did: the commit, and the push error when the push failed.
export function saveNoteHTML(result) {
  if (!result) return "";
  const commit = result.commit ? `Committed <code>${esc(String(result.commit).slice(0, 7))}</code>` : "Saved";
  if (result.push_error) return `<p class="aud-note bad" role="status">${commit}, but the push failed: ${esc(result.push_error)}</p>`;
  return `<p class="aud-note" role="status">${commit} and pushed.</p>`;
}

// auditionHTML is one Audition's card. result is what saving it answered in this page, if anything; confirming is
// whether the card asks to confirm saving a partial, stale or weak Audition instead of showing its buttons; saveMin is
// the share (whole percent) below which a save asks.
export function auditionHTML(a, result, confirming, saveMin) {
  const marks = [];
  if (a.stale) marks.push(`<span class="tag need">stale</span>`);
  if (a.saved) marks.push(`<span class="tag" title="The Cookbook's summary matches">saved</span>`);
  const left = a.left > 0 ? `${a.left} pair${a.left === 1 ? "" : "s"} left` : "all judged";
  const data = `data-role="${esc(a.role)}" data-candidate="${esc(a.candidate)}"`;
  const groups = groupTableHTML(a.groups, `Results by group for ${a.candidate} as ${a.role}`);
  const forWhom = `${a.candidate} for ${a.role}`; // what a button's name adds to its words, so each card's buttons differ
  const actionsLabel = `Actions for ${forWhom}`;
  return `<article class="aud" ${data}>` +
    `<header class="aud-head"><div class="aud-names"><b class="mono clip">${esc(a.candidate)}</b>` +
    `<span class="fine clip">against <span class="mono">${esc(a.reference)}</span></span></div>` +
    `<div class="tags">${marks.join("")}</div></header>` +
    `<dl class="aud-facts num">` +
    `<div><dt>Tie or win</dt><dd class="big">${pctText(a)}</dd></div>` +
    `<div><dt>Judged</dt><dd>${a.n}<span class="fine">${tallyText(a)}</span></dd></div>` +
    `<div><dt>Median time</dt><dd>${pairText(a.median_s, seconds)}</dd></div>` +
    `<div><dt>API-equivalent $</dt><dd>${pairText(a.cost_usd, usdText)}${unpricedNote(a)}</dd></div>` +
    `<div><dt>To judge</dt><dd>${left}</dd></div></dl>` +
    `<p class="fine aud-legend">Times and costs read candidate / reference.</p>` +
    (a.stale
      ? `<p class="aud-stale">The reference is stale: it is no longer a member of the Role's Pool, nor the model the Harness gives the Role.</p>`
      : "") +
    (groups ? `<details class="aud-groups"><summary>By group</summary>${groups}</details>` : "") +
    (confirming && !a.saved && saveReasons(a, saveMin).length
      ? `<div class="aud-confirm" role="group" aria-label="Confirm saving ${esc(a.candidate)}">` +
        `<p class="aud-confirm-t">${esc(saveConfirmText(a, saveMin))}</p><div class="aud-actions" role="group" aria-label="${esc(actionsLabel)}">` +
        `<button class="btn sm" type="button" data-save-cancel ${data} aria-label="Cancel: ${esc(forWhom)}">Cancel</button>` +
        `<button class="btn sm primary" type="button" data-save-confirm ${data} aria-label="Save anyway: ${esc(forWhom)}">Save anyway</button></div></div>`
      : `<div class="aud-actions" role="group" aria-label="${esc(actionsLabel)}">` +
        `<button class="btn sm primary" type="button" data-judge ${data} aria-label="Judge ${esc(forWhom)}"${a.left > 0 ? "" : " disabled"}>Judge</button>` +
        `<button class="btn sm" type="button" data-save ${data} aria-label="${a.saved ? "Saved to Cookbook" : "Save to Cookbook"}: ${esc(forWhom)}"${a.saved ? " disabled" : ""}>${a.saved ? "Saved to Cookbook" : "Save to Cookbook"}</button>` +
        `</div>`) +
    `${saveNoteHTML(result)}</article>`;
}

// roleAuditionsHTML is one Role's Auditions.
export function roleAuditionsHTML(role, auditions, results, confirming, saveMin) {
  return `<section class="aud-role" aria-label="${esc(role)} Auditions"><h3>${esc(role)}</h3>` +
    `<div class="auds">${auditions.map((a) => auditionHTML(a, results.get(auditionKey(a)), confirming === auditionKey(a), saveMin)).join("")}</div></section>`;
}

// block is a collapsible text of the pair page.
function block(title, text, open) {
  return `<details class="ctx"${open ? " open" : ""}><summary>${esc(title)}</summary><pre role="region" tabindex="0" aria-label="${esc(title)}">${esc(text)}</pre></details>`;
}

// pairHTML is the judge panel's pair: where the step comes from, its context, and the two answers side by side. Every
// text comes from a session or a model, so every one is escaped. The session start opens when no user message
// followed it, because then it is the task.
export function pairHTML(next) {
  const s = next.sample;
  const meta = [
    s.group && `<span class="tag">${esc(s.group)}</span>`,
    s.project && `<span class="tag">${esc(s.project)}</span>`,
    s.context_tokens > 0 && `<span class="tag q">${esc(compact(s.context_tokens))} tokens of context</span>`,
    s.thinking && `<span class="tag q">thinking ${esc(s.thinking)}</span>`,
    s.tools && `<span class="tag q" title="Tools">${esc(s.tools)}</span>`,
  ].filter(Boolean);
  const task = s.task
    ? `<pre class="task" role="region" tabindex="0" aria-label="Last user message">${esc(s.task)}</pre>`
    : `<p class="muted task-none">${esc(NONE_SINCE_START)}</p>`;
  const answer = (side, text) =>
    `<section class="answer" aria-labelledby="ans-${side}"><h3 id="ans-${side}">${side}</h3><pre role="region" tabindex="0" aria-label="Answer ${side}">${esc(text)}</pre></section>`;
  return `<div class="tags">${meta.join("")}</div>` +
    (s.start ? block("Start of the session", s.start, !s.task) : "") +
    (s.tail ? block("Last turns", s.tail, false) : "") +
    `<h3 class="ctx-h">Last user message</h3>${task}` +
    `<div class="ab">${answer("A", next.a)}${answer("B", next.b)}</div>`;
}

// progressText writes how far through the pairs the judge is: "12 of 40".
export function progressText(next) {
  return `${next.done} of ${next.total} judged`;
}

// ---- the view ----

const view = {
  visible: false,
  roles: null, // GET /roles, or {error}
  plans: null, // GET /plans?fleet=1, or {error}
  auds: null, // GET /auditions, or {error}
  seq: 0, // bumped on every load; older replies are dropped
  judge: null, // {filter, next, busy, last, note} while the judge panel is open; last = {next, pick, note} of the verdict Undo takes back, note prefills the textarea after an Undo
  results: new Map(), // auditionKey -> what saving it answered
  confirm: null, // auditionKey of the Audition whose card asks before saving a partial or stale one
  notice: "", // why the judge closed ("Nothing left to judge for …")
  pairOpen: false, // the pairwise section is open
};
let notify = () => {};
let fail = () => {};

async function load(path) {
  try {
    return { data: await get(path) };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    return { error: err.message };
  }
}

async function refresh() {
  const seq = ++view.seq;
  const [roles, auds, plans, evidence] = await Promise.all([load("/roles"), load("/auditions"), load("/plans?fleet=1"), loadEvidence()]);
  if (seq !== view.seq || !evidence) return;
  setEvidenceRoles(roles.data?.roles);
  view.roles = roles;
  view.plans = plans;
  view.auds = auds;
  render();
}

function noticeHTML(text, bad) {
  return `<p class="pnotice${bad ? " bad" : ""}" role="status">${esc(text)}</p>`;
}

function plansPanelHTML() {
  const p = view.plans;
  let body;
  if (p.error) {
    body = noticeHTML(`Could not load Plans: ${p.error}`, true);
  } else {
    const notes = (p.data.errors || []).map((e) => noticeHTML(e, true));
    if (p.data.unreachable?.length) notes.push(noticeHTML(unreachableText(p.data.unreachable), false));
    body = notes.join("") + plansTableHTML(p.data.plans || [], Date.now());
  }
  return `<section class="card panel" aria-labelledby="plans-h"><div class="panel-head"><h2 id="plans-h">Plans</h2></div>${body}</section>`;
}

function rolesPanelHTML() {
  const r = view.roles;
  let body;
  if (r.error) {
    body = noticeHTML(`Could not load Roles: ${r.error}`, true);
  } else {
    const notes = [...(r.data.errors || []).map((e) => noticeHTML(e, true))];
    if (r.data.unreachable?.length) notes.push(noticeHTML(unreachableText(r.data.unreachable), false));
    const groups = [...harnessesOf(r.data.roles || [])].map(([h, cs]) => harnessHTML(h, cs));
    body = notes.join("") + (groups.length ? groups.join("") :
      `<p class="empty"><span class="empty-h">No Roles claimed</span><span class="empty-p">The Cookbook's vesta/roles.json names the Roles it claims for each Harness.</span></p>`);
  }
  return `<section class="card panel" aria-labelledby="roles-h"><div class="panel-head"><h2 id="roles-h" tabindex="-1">Roles</h2></div>${body}</section>`;
}

// pairwiseHTML is the Audition's section: collapsed, under the Exam results.
function pairwiseHTML() {
  const a = view.auds;
  let body;
  let head = "";
  let count = "";
  if (a.error) {
    body = noticeHTML(`Could not load Auditions: ${a.error}`, true);
  } else {
    const list = a.data.auditions || [];
    const pending = a.data.pending || 0;
    if (pending > 0) {
      count = ` · ${pending} pair${pending === 1 ? "" : "s"} to judge`;
      head = `<div class="aud-all"><span class="fine num">${pending} pair${pending === 1 ? "" : "s"} to judge</span>` +
        `<button class="btn sm" type="button" data-judge-all>Judge all</button></div>`;
    }
    body = list.length
      ? [...auditionsByRole(list)].map(([role, as]) => roleAuditionsHTML(role, as, view.results, view.confirm, a.data.save_min)).join("")
      : `<p class="empty"><span class="empty-h">No Auditions yet</span><span class="empty-p">Sample a Role's steps and run a candidate with vesta audition sample and vesta audition run, or import the prototype's data with vesta audition import.</span></p>`;
  }
  return `<details class="pairwise"${view.pairOpen ? " open" : ""}><summary id="auds-h">Pairwise (optional)<span class="fine">${esc(count)}</span></summary>` +
    `<p class="fine">The Audition: blind pairs of a candidate's answer and the reference's, judged by hand. A cheap taste check for a Role with no Exercises yet, ` +
    `or between two candidates that both passed the Exam.</p>${head}${view.notice ? noticeHTML(view.notice, false) : ""}${body}</details>`;
}

// firstRun is a Host whose Cookbook declares no Plan and claims no Role, with nothing to warn about: one panel says
// what to write first instead of two empty ones.
function firstRun() {
  const { plans: p, roles: r } = view;
  if (p.error || r.error || p.data.errors?.length || r.data.errors?.length || p.data.unreachable?.length || r.data.unreachable?.length) return false;
  return !(p.data.plans || []).length && !(r.data.roles || []).length;
}

function firstRunHTML() {
  return `<section class="card panel" aria-labelledby="roles-h"><div class="empty lead">` +
    `<h2 class="empty-h" id="roles-h" tabindex="-1">No Plans or Roles yet</h2>` +
    `<span class="empty-p">Two files of the Cookbook fill this view:</span><ol class="empty-steps">` +
    `<li><code>vesta/plans.json</code> declares how each cloud Provider is paid for; with it, Pace shows here.</li>` +
    `<li><code>vesta/roles.json</code> names the Roles each Harness claims; with them, their Exam results show below.</li></ol>` +
    `<div class="empty-acts"><a class="btn sm" href="https://getvesta.app/docs/guides/plans-and-roles/" target="_blank" rel="noopener">Read the Plans and Roles guide</a></div>` +
    `</div></section>`;
}

function render() {
  if (!view.roles || !view.auds || !view.plans || !evidenceReady()) {
    $("roles-summary").innerHTML = `<p class="empty"><span class="empty-p">Loading…</span></p>`;
    return;
  }
  $("roles-summary").innerHTML = (firstRun() ? firstRunHTML() : plansPanelHTML() + rolesPanelHTML()) + evidenceHTML(pairwiseHTML());
  afterRender();
}

function judgeBusy(on) {
  view.judge.busy = on;
  for (const b of $("judge").querySelectorAll("button")) b.disabled = on;
  if (!on) focusJudge();
}

// focusJudge keeps the keyboard on the judge panel: disabling the buttons, or drawing the next pair, would otherwise
// drop focus to the page, where the next stray key press is final.
function focusJudge() {
  $("judge-h")?.focus({ preventScroll: true });
}

function renderJudge() {
  const j = view.judge;
  const el = $("judge");
  el.hidden = !j;
  $("roles-summary").hidden = Boolean(j) || reviewing();
  if (!j) return;
  const undo = j.last
    ? `<button class="btn sm" type="button" data-undo>Undo ${esc(undoLabel(j.last.pick))} <kbd>u</kbd></button>`
    : "";
  const head = (progress) => `<div class="panel-head"><h2 id="judge-h" tabindex="-1">Judging ${esc(judgeTitle(j.filter))}</h2>` +
    (progress ? `<span class="fine num">${esc(progress)}</span>` : "") + undo +
    `<button class="link-btn" type="button" data-back>Back to the summary</button></div>`;
  if (!j.next) {
    el.innerHTML = head("") + noticeHTML(`Nothing left to judge for ${judgeTitle(j.filter)}.`, false);
    focusJudge();
    return;
  }
  const verdicts = [["A", "A better", 1], ["tie", "Same", 2], ["B", "B better", 3]]
    .map(([pick, label, key]) =>
      `<button class="btn verdict" type="button" data-pick="${pick}">${label} <kbd>${key}</kbd></button>`)
    .join("");
  el.innerHTML = head(progressText(j.next)) +
    pairHTML(j.next) +
    `<label class="note-l"><span class="label">Note (optional)</span>` +
    `<textarea id="judge-note" rows="2" maxlength="2000" placeholder="Why, if it is not obvious">${esc(j.note || "")}</textarea></label>` +
    `<div class="verdicts" role="group" aria-label="Which answer is better">${verdicts}</div>` +
    `<p class="fine">Keys while focus is in this panel: 1 A better, 2 Same, 3 B better${j.last ? ", u undo the last verdict" : ""}.</p>`;
  window.scrollTo({ top: 0 });
  focusJudge();
}

// loadNext fetches the next pair for the judge's filter. Nothing left closes the panel.
async function loadNext() {
  const j = view.judge;
  let next;
  try {
    next = await get(judgePath(j.filter));
  } catch (err) {
    if (view.judge !== j) return; // another Host or session is on screen now
    fail(`Could not load the next pair: ${err.message}`);
    if (j.next) judgeBusy(false);
    else closeJudge("");
    return;
  }
  if (view.judge !== j) return;
  if (!next) {
    if (!j.last) {
      closeJudge(`Nothing left to judge for ${judgeTitle(j.filter)}.`);
      return;
    }
    // The last verdict may have been a stray key press: stay, so Undo can still take it back.
    j.next = null;
    j.busy = false;
    renderJudge();
    refresh();
    return;
  }
  j.next = next;
  j.note = "";
  j.busy = false;
  renderJudge();
}

async function openJudge(filter) {
  view.notice = "";
  view.judge = { filter, next: null, busy: true };
  await loadNext();
}

function closeJudge(notice) {
  view.judge = null;
  view.notice = notice;
  renderJudge();
  refresh();
}

// submit posts the pick for the pair on screen, then loads the next one.
async function submit(pick) {
  const j = view.judge;
  if (!j || j.busy || !j.next) return;
  const note = $("judge-note").value;
  judgeBusy(true);
  try {
    await post("/auditions/verdicts", verdictBody(j.next, pick, note));
  } catch (err) {
    fail(`Could not save the verdict: ${err.message}`);
    judgeBusy(false);
    return;
  }
  j.last = { next: j.next, pick, note };
  await loadNext();
}

// undo shows the last judged pair again. Judging it again overwrites the verdict: the server keeps the newest one
// for each pair. Until then the old verdict stands.
function undo() {
  const j = view.judge;
  if (!j || j.busy || !j.last) return;
  j.next = j.last.next;
  j.note = j.last.note;
  j.last = null;
  renderJudge();
}

async function save(btn) {
  const body = { role: btn.dataset.role, candidate: btn.dataset.candidate };
  view.confirm = null;
  btn.disabled = true;
  try {
    const reply = await post("/auditions/save", body);
    view.results.set(auditionKey(body), reply || {});
    if (reply?.push_error) fail("Saved and committed, but not pushed");
    else notify("Saved to the Cookbook");
  } catch (err) {
    fail(`Could not save: ${err.message}`);
  }
  await refresh();
}

// focusCard puts the focus on a control of one Audition's card.
function focusCard(key, selector) {
  for (const card of $("roles-summary").querySelectorAll("article.aud")) {
    if (auditionKey({ role: card.dataset.role, candidate: card.dataset.candidate }) === key) {
      card.querySelector(selector)?.focus();
      return;
    }
  }
}

// askSave saves at once, or asks first when answers are left to judge or the reference is stale.
async function askSave(btn) {
  if (!view.auds) return; // the Host's Auditions are not loaded: a Save would skip the confirmation
  const key = auditionKey({ role: btn.dataset.role, candidate: btn.dataset.candidate });
  const a = (view.auds?.data?.auditions || []).find((x) => auditionKey(x) === key);
  if (!a || saveReasons(a, view.auds.data.save_min).length === 0) return save(btn);
  view.confirm = key;
  render();
  focusCard(key, "[data-save-cancel]");
}

function cancelSave() {
  const key = view.confirm;
  view.confirm = null;
  render();
  focusCard(key, "[data-save]");
}

function onClick(event) {
  if (evidenceClick(event)) return;
  const t = event.target;
  const judge = t.closest("button[data-judge]");
  if (judge) openJudge({ role: judge.dataset.role, candidate: judge.dataset.candidate }).catch((e) => fail(e.message));
  else if (t.closest("button[data-judge-all]")) openJudge({ role: "", candidate: "" }).catch((e) => fail(e.message));
  else if (t.closest("button[data-save]")) askSave(t.closest("button[data-save]")).catch((e) => fail(e.message));
  else if (t.closest("button[data-save-confirm]")) save(t.closest("button[data-save-confirm]")).catch((e) => fail(e.message));
  else if (t.closest("button[data-save-cancel]")) cancelSave();
}

function onJudgeClick(event) {
  const pick = event.target.closest("button[data-pick]");
  if (pick) submit(pick.dataset.pick).catch((e) => fail(e.message));
  else if (event.target.closest("[data-undo]")) undo();
  else if (event.target.closest("[data-back]")) {
    const j = view.judge;
    closeJudge(j.next ? "" : `Nothing left to judge for ${judgeTitle(j.filter)}.`);
  }
}

function onKey(event) {
  if (!view.visible || event.ctrlKey || event.metaKey || event.altKey || event.repeat) return;
  if (view.confirm && !view.judge && event.key === "Escape") {
    cancelSave();
    return;
  }
  if (!view.judge) return;
  if (!$("judge").contains(event.target) || event.target.closest?.("textarea, input, select")) return;
  if (isUndoKey(event.key)) {
    event.preventDefault();
    undo();
    return;
  }
  const pick = pickOfKey(event.key);
  if (!pick) return;
  event.preventDefault();
  submit(pick).catch((e) => fail(e.message));
}

// initRoles wires the view. deps.notify and deps.fail show messages.
export function initRoles(deps) {
  notify = deps.notify;
  fail = deps.fail;
  initEvidence({ notify, fail, repaint: render, onReview: () => { $("roles-summary").hidden = Boolean(view.judge) || reviewing(); } });
  $("roles-summary").addEventListener("click", onClick);
  $("roles-summary").addEventListener("toggle", (e) => {
    if (e.target.classList?.contains("pairwise")) view.pairOpen = e.target.open;
  }, true);
  $("judge").addEventListener("click", onJudgeClick);
  document.addEventListener("keydown", onKey);
}

// showRoles loads and draws the view.
export async function showRoles() {
  view.visible = true;
  render();
  renderJudge();
  await refresh();
}

export function hideRoles() {
  view.visible = false;
  stopEvidence();
}

// setRolesHost drops everything loaded for the Host before, so a switch never shows one Host's Roles as another's.
export function setRolesHost() {
  view.seq++;
  view.roles = null;
  view.plans = null;
  view.auds = null;
  view.judge = null;
  view.notice = "";
  view.confirm = null;
  view.results.clear();
  resetEvidence();
  render();
  renderJudge();
}
