// Editing a Pool in place on its graph (ADR 0022, step 3). The Pool as edited is a draft: its members in order, the step
// Strategy's setting, and what POST /pools/edit takes. Everything here is a pure function of a draft or a reply, for jstest:
// the changes a control makes, the body of the dry run and of the save, which node a problem of `vesta cookbook check`
// belongs to, the words of the rollout strip and the html of the edit bar, the picker, the conflict and the strip. The
// view (pools.js) holds the state and does the calls.
import { compact, esc, num } from "./format.js";

// STEP_MODES are the settings of the step Strategy as [mode, label, the Strategy it writes]; Off writes none.
export const STEP_MODES = [["off", "Off", ""], ["shadow", "Shadow", "step?"], ["on", "On", "step"]];

// ORDER_MODES say which member goes first, as [mode, label]: the one loaded on the Host that got the request, the first in the
// list of those loaded on any Host (the fleet Strategy), or the first in the list, loaded or not (the order Strategy).
export const ORDER_MODES = [["loaded", "The loaded one"], ["fleet", "First loaded in the Fleet"], ["order", "First in the list"]];

// memberKey names a member as the Pool's list does: an Alias, or plan:model.
export function memberKey(m) {
  return typeof m === "string" ? m : `${m.plan}:${m.model}`;
}

// draftOf is a copy of a Pool as the Cookbook's file holds it (an entry of GET /pools' cookbook.pools) to edit.
export function draftOf(spec) {
  return {
    members: (spec.members || []).map((m) => (typeof m === "string" ? m : { ...m })),
    strategies: [...(spec.strategies || [])],
    min_verdicts: spec.min_verdicts || 0,
    unknown: spec.unknown || "",
    reserve: Boolean(spec.reserve),
  };
}

// sameDraft reports whether two drafts write the same Pool.
export function sameDraft(a, b) {
  return JSON.stringify(normal(a)) === JSON.stringify(normal(b));
}

function normal(d) {
  return { m: d.members.map((m) => (typeof m === "string" ? m : { plan: m.plan, model: m.model, surplus: Boolean(m.surplus) })), s: d.strategies, v: d.min_verdicts || 0, u: d.unknown || "", r: Boolean(d.reserve) };
}

// stepMode is the step Strategy's setting a draft says: "on" (step), "shadow" (step?) or "off". "step" wins over "step?", as
// the endpoint reads them.
export function stepMode(draft) {
  if (draft.strategies.includes("step")) return "on";
  return draft.strategies.includes("step?") ? "shadow" : "off";
}

// withStepMode is draft with the step Strategy set to mode; other Strategies stay. Turning it off clears what only it reads.
export function withStepMode(draft, mode) {
  const row = STEP_MODES.find((m) => m[0] === mode);
  if (!row) return draft;
  const rest = draft.strategies.filter((s) => s !== "step" && s !== "step?");
  const strategies = row[2] ? [...rest, row[2]] : rest;
  return mode === "off" ? { ...draft, strategies, min_verdicts: 0, unknown: "" } : { ...draft, strategies };
}

// orderMode is which of ORDER_MODES a draft says.
export function orderMode(draft) {
  return ["order", "fleet"].find((s) => draft.strategies.includes(s)) ?? "loaded";
}

// withOrderMode is draft with that mode's Strategy, or neither for "loaded"; other Strategies stay.
export function withOrderMode(draft, mode) {
  const rest = draft.strategies.filter((s) => s !== "order" && s !== "fleet");
  return { ...draft, strategies: mode === "loaded" ? rest : [...rest, mode] };
}

// withMinVerdicts and withUnknown set the step Strategy's other two settings; 0 and "" are the Cookbook's defaults, which it writes as nothing.
export function withMinVerdicts(draft, n) {
  const v = Math.trunc(Number(n));
  return { ...draft, min_verdicts: Number.isFinite(v) && v > 0 ? v : 0 };
}
export function withUnknown(draft, unknown) {
  return { ...draft, unknown: unknown === "drop" ? "drop" : "" };
}

// moveMember is draft with the member at index from moved to index to (the place it ends at in the new list).
export function moveMember(draft, from, to) {
  const n = draft.members.length;
  if (from < 0 || from >= n || to < 0 || to >= n || from === to) return draft;
  const members = [...draft.members];
  const [m] = members.splice(from, 1);
  members.splice(to, 0, m);
  return { ...draft, members };
}

// removeMember is draft without the member at index i.
export function removeMember(draft, i) {
  return { ...draft, members: draft.members.filter((_, j) => j !== i) };
}

// addMember is draft with candidate c (an Alias or a Provider model of GET /pools/candidates) added last.
export function addMember(draft, c) {
  const m = c.alias !== undefined ? c.alias : { plan: c.plan, model: c.model };
  return draft.members.some((x) => memberKey(x) === memberKey(m)) ? draft : { ...draft, members: [...draft.members, m] };
}

// poolOf is a draft as a Pool is written in a request: what POST /pools/edit and the explain route's `pool` take. The
// settings the Cookbook leaves out when they are its defaults are left out.
export function poolOf(draft) {
  const p = { members: draft.members, strategies: draft.strategies };
  if (draft.min_verdicts) p.min_verdicts = draft.min_verdicts;
  if (draft.unknown) p.unknown = draft.unknown;
  if (draft.reserve) p.reserve = true;
  return p;
}

// editBody is the POST /pools/edit body for draft: a dry run, which checks and writes nothing, or the save. A dry run
// takes the file's uncommitted changes as they are: it writes none of them, and only the save may refuse them.
export function editBody(name, base, draft, { dry = false, include = false } = {}) {
  return { pool: name, base, dry, include_local_changes: dry || include, members: draft.members, strategies: draft.strategies,
    min_verdicts: draft.min_verdicts || 0, unknown: draft.unknown || "", reserve: Boolean(draft.reserve) };
}

const escapeRe = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const named = (text, key) => new RegExp(`(^|[^\\w.:/-])${escapeRe(key)}($|[^\\w.:/-])`).test(text);

// problemNodes says which members the problems of `vesta cookbook check` are about, as a Map from the member's key to the
// check's own sentence. A Pool that mixes Capabilities names the groups ("mixes chat models (inkling) with image models
// (flux-dev)"): the members of every group but the largest, the first when they tie, are the ones that do not belong. Any
// other problem is about the members it names. A problem about no member (the Pool has none) belongs to none.
export function problemNodes(problems, members) {
  const keys = members.map(memberKey);
  const out = new Map();
  for (const text of problems || []) {
    const mix = /\bmixes (.+)$/.exec(text);
    let hit;
    if (mix) {
      const groups = [...mix[1].matchAll(/models \(([^)]*)\)/g)].map((g) => g[1].split(",").map((s) => s.trim()).filter(Boolean));
      const biggest = groups.reduce((best, g, i) => (g.length > groups[best].length ? i : best), 0);
      hit = groups.flatMap((g, i) => (i === biggest ? [] : g));
    } else {
      hit = keys.filter((k) => named(text, k));
    }
    for (const k of hit) if (keys.includes(k) && !out.has(k)) out.set(k, text);
  }
  return out;
}

// diffCounts is how many lines a unified diff adds and removes.
export function diffCounts(diff) {
  let added = 0;
  let removed = 0;
  for (const l of String(diff || "").split("\n")) {
    if (l.startsWith("+") && !l.startsWith("+++")) added++;
    else if (l.startsWith("-") && !l.startsWith("---")) removed++;
  }
  return { added, removed };
}

// diffSummary is a diff in one line: "1 line changed in vesta/pools.json", "" for none.
export function diffSummary(diff) {
  const { added, removed } = diffCounts(diff);
  if (!added && !removed) return "";
  const changed = Math.max(added, removed);
  return `${changed} line${changed === 1 ? "" : "s"} changed in vesta/pools.json (+${added} −${removed})`;
}

// diffHTML is a unified diff with a class on the lines it adds and removes.
export function diffHTML(diff) {
  return String(diff || "").split("\n").filter((l, i, a) => l !== "" || i < a.length - 1).map((l) => {
    const cls = l.startsWith("+++") || l.startsWith("---") ? "meta" : l.startsWith("+") ? "add" : l.startsWith("-") ? "del" : l.startsWith("@@") ? "meta" : "";
    return `<span class="pe-dl${cls ? ` ${cls}` : ""}">${esc(l) || " "}</span>`;
  }).join("");
}

// short is a commit as seven characters.
export const short = (head) => String(head || "").slice(0, 7);

// rolloutEntry is what one Host says of the Cookbook after a save, as {name, state, text, tone}. m is its GET /metrics, err
// the failure of asking it (an ApiError, or null); commit is the commit that was saved ("" when the save changed nothing).
// states: ok (it is on the commit), waiting, refused, unknown, silent (no answer) and outdated.
export function rolloutEntry(name, m, err, commit) {
  if (err) {
    if (err.code === "outdated" || err.status === 404) return { name, state: "outdated", tone: "warn", text: `${name}: older vesta, cannot say` };
    if (err.code === "refused") return { name, state: "silent", tone: "bad", text: `${name}: key refused` };
    return { name, state: "silent", tone: "bad", text: `${name}: not answering` };
  }
  const head = m.cookbook_head || "";
  if (!head) return { name, state: "unknown", tone: "muted", text: `${name}: does not report its Cookbook` };
  const refusal = m.catalog_error;
  if (refusal && refusal.error) {
    const first = String(refusal.error).split("\n")[0];
    return { name, state: "refused", tone: "bad", text: `${name}: refuses the new Cookbook: ${first}`, head };
  }
  if (!commit || head === commit) return { name, state: "ok", tone: "ok", text: `${name}: ${short(head)}`, head };
  const pull = m.cookbook_pull;
  const why = pull && (pull.error || pull.diverged) ? `; its pull failed: ${pull.error || "its Cookbook has diverged"}` : "";
  return { name, state: "waiting", tone: "info", text: `${name}: waiting, on ${short(head)}${why}`, head };
}

// rolloutDone reports whether every Host in entries has settled: none is still waiting.
export function rolloutDone(entries) {
  return entries.every((e) => e.state !== "waiting");
}

// ---- drawing ----

// checkLine is the validation line under the graph as {tone, text}: what `vesta cookbook check` says of the Pool as edited.
export function checkLine(c, changed) {
  switch (c.state) {
    case "checking":
      return { tone: "muted", glyph: "…", text: "Checking…" };
    case "invalid":
      return { tone: "bad", glyph: "✕", text: c.problems.join(" · ") };
    case "stale":
      return { tone: "warn", glyph: "!", text: c.message };
    case "error":
      return { tone: "bad", glyph: "✕", text: c.message };
    case "valid":
      return changed
        ? { tone: "ok", glyph: "✓", text: `vesta cookbook check is clean · ${diffSummary(c.diff) || "no change to the file"}` }
        : { tone: "muted", glyph: "·", text: "No change yet." };
    default:
      return { tone: "muted", glyph: "·", text: "No change yet." };
  }
}

// canSave reports whether the draft may be saved: it differs from the Pool, the dry run found it clean and nothing waits.
export function canSave(e) {
  return e.check.state === "valid" && !sameDraft(e.draft, e.spec) && !e.saving && !e.conflict;
}

// pickerHTML is the list of what may join the Pool: its Aliases, then the Provider models its Plans pay for; one that
// cannot join is disabled and says why. c is the reply of GET /pools/candidates, or {error}, or null while it loads.
export function pickerHTML(c) {
  if (!c) return `<p class="fsub" role="status">Loading…</p>`;
  if (c.error) return `<p class="pnotice bad" role="status">Could not list what can join: ${esc(c.error)}</p>`;
  const row = (attrs, name, meta, ok, why) =>
    `<li><button type="button" class="pe-cand" ${attrs}${ok ? "" : " disabled"}><b class="mono">${esc(name)}</b><span class="pe-meta">${esc(meta)}</span>` +
    `${ok ? "" : `<span class="pe-why">${esc(why)}</span>`}</button></li>`;
  const aliases = (c.aliases || []).map((a) =>
    row(`data-add-alias="${esc(a.alias)}"`, a.alias, [a.host, a.capability, a.ctx ? `${compact(a.ctx)} ctx` : "", a.vision ? "vision" : ""].filter(Boolean).join(" · "), a.can_add, a.why)).join("");
  const models = (c.models || []).map((m) =>
    row(`data-add-plan="${esc(m.plan)}" data-add-model="${esc(m.model)}"`, m.model, `plan ${m.plan}${(m.holders || []).length ? ` · held by ${m.holders.join(", ")}` : ""}`, m.can_add, m.why)).join("");
  return `<h4 class="pe-pick-h">Aliases</h4><ul class="pe-list">${aliases || `<li class="fsub">None.</li>`}</ul>` +
    `<h4 class="pe-pick-h">Provider models, through a Plan</h4><ul class="pe-list">${models || `<li class="fsub">None.</li>`}</ul>`;
}

// conflictHTML is the panel a refused save leaves: the uncommitted changes in the file to include or leave, or the newer Pool to reload.
export function conflictHTML(cf, name, base) {
  if (!cf) return "";
  if (cf.code === "local_changes") {
    return `<div class="pe-conflict" role="alert" data-conflict="local_changes"><p><b>vesta/pools.json has changes that are not committed.</b> ` +
      `Saving ${esc(name)} would commit them under its message, or leave them out of this save.</p>` +
      `<p class="pe-btns"><button type="button" class="btn sm primary" data-conflict-include>Include them in this commit</button> ` +
      `<button type="button" class="btn sm" data-conflict-leave>Leave them, keep editing</button></p>` +
      `${cf.diff ? `<pre class="pe-diff" tabindex="0" aria-label="The uncommitted changes">${diffHTML(cf.diff)}</pre>` : `<p class="fsub">git shows no diff for them (the file is new, or only its mode changed).</p>`}</div>`;
  }
  if (cf.code === "stale") {
    const now = (Array.isArray(cf.pool) ? cf.pool : cf.pool?.members || []).map(memberKey); // a Pool of nothing but members is written as its list
    return `<div class="pe-conflict" role="alert" data-conflict="stale"><p><b>${esc(name)} changed since you opened it</b> (another tab, or a pull).` +
      `${now.length ? ` It is now: <span class="mono">${esc(now.join(", "))}</span>.` : ""} Reload it and redo the change.</p>` +
      `<p class="pe-btns"><button type="button" class="btn sm primary" data-conflict-reload>Reload ${esc(name)}</button></p></div>`;
  }
  return `<div class="pe-conflict" role="alert"><p>${esc(cf.message || "The save was refused.")}</p></div>`;
}

// rolloutHTML is the strip of Hosts after a save: where each one is on the Cookbook. r is {commit, pushError, entries,
// pending}; "" when nothing was saved.
export function rolloutHTML(r) {
  if (!r) return "";
  const head = r.commit
    ? r.pushError
      ? `Saved on this Host (${esc(short(r.commit))}), not pushed: ${esc(r.pushError)}`
      : `Saved: ${esc(short(r.commit))}`
    : "Saved: the file already held this Pool";
  const items = r.entries.map((e) => `<li class="ro-${esc(e.state)} tone-${esc(e.tone)}" data-host="${esc(e.name)}"><i class="ro-dot" aria-hidden="true"></i>${esc(e.text)}</li>`).join("");
  const wait = r.pending ? `<span class="fsub">Checking the other Hosts…</span>` : "";
  return `<div class="pe-rollout" role="status" aria-label="Where each Host is on the Cookbook"><span class="ro-head">${head}</span>` +
    `<ul class="ro-list">${items}</ul>${wait}</div>`;
}

// editBarHTML is the Pool's edit bar: Add a member, which member goes first (the order and fleet Strategies), the step Strategy, the validation line, Save and Discard, then the diff and the
// conflict. e is the editing state, sentence the winner sentence and presets the request row, which the sheet of a phone repeats
// (the sheet is fixed to the bottom of the screen: collapsed it has the controls that decide, open every one).
export function editBarHTML(e, { sentence = "", presets = "" } = {}) {
  const name = esc(e.pool);
  const mode = stepMode(e.draft);
  const changed = !sameDraft(e.draft, e.spec);
  const line = checkLine(e.check, changed);
  const seg = (label, key, pairs, current) =>
    `<div class="pe-set"><span class="pe-l" id="pe-${key}-${name}">${label}</span><div class="seg" role="group" aria-labelledby="pe-${key}-${name}">` +
    pairs.map(([v, text]) => `<button type="button" data-edit-${key}="${v}" aria-pressed="${v === current}">${text}</button>`).join("") + `</div></div>`;
  const order = seg("Goes first", "order", ORDER_MODES, orderMode(e.draft));
  const step = seg("Step Strategy", "step", STEP_MODES.map((m) => [m[0], m[1]]), mode);
  const more = mode === "off" ? "" :
    seg("No evidence", "unknown", [["keep", "Keep"], ["drop", "Drop"]], e.draft.unknown === "drop" ? "drop" : "keep") +
    `<label class="pe-set"><span class="pe-l">Judged pairs a group needs</span><input class="pe-num" type="number" min="1" max="99" inputmode="numeric" data-edit-verdicts value="${esc(e.draft.min_verdicts || 5)}" aria-label="Judged pairs a group needs as evidence"></label>`;
  const diff = e.check.state === "valid" && changed && e.check.diff
    ? `<details class="pe-details"><summary>Show the diff</summary><pre class="pe-diff" tabindex="0" aria-label="The change to vesta/pools.json">${diffHTML(e.check.diff)}</pre></details>` : "";
  const open = e.sheet;
  return `<div class="pe" data-pool="${name}" data-sheet="${open ? "open" : "closed"}" role="group" aria-label="Edit ${name}">` +
    `<button type="button" class="pe-handle" data-edit-sheet aria-expanded="${open}" aria-controls="pe-body-${name}"><i aria-hidden="true"></i>${open ? "Fewer controls" : "All controls"}</button>` +
    `<div class="pe-tools" id="pe-body-${name}"><div class="pe-add"><button type="button" class="btn sm" data-edit-add aria-haspopup="dialog" aria-expanded="${e.picker}">Add a member</button>` +
    `${e.picker ? `<div class="pe-picker" role="dialog" aria-label="Add a member to ${name}"><button type="button" class="pe-x" data-edit-add-close aria-label="Close the list">✕</button>${pickerHTML(e.candidates)}</div>` : ""}</div>` +
    `${order}${step}${more}</div>` +
    `<div class="pe-foot"><p class="pe-check ${line.tone}" role="status" data-check="${esc(e.check.state)}"><span class="pe-glyph" aria-hidden="true">${line.glyph}</span><span class="pe-msg">${esc(line.text)}</span></p>` +
    `<div class="pe-actions"><button type="button" class="btn sm" data-edit-discard>Discard</button> ` +
    `<button type="button" class="btn sm primary" data-edit-save${canSave(e) ? "" : " disabled"}>${e.saving ? "Saving…" : "Save"}</button></div></div>` +
    `<div class="pe-extra">${diff}${conflictHTML(e.conflict, e.pool, e.base)}</div>` +
    `<div class="pe-phone"><p class="pe-sentence">${esc(sentence)}</p>${presets}</div>` +
    `<p class="sr" role="status" aria-live="polite" data-edit-live>${esc(e.live || "")}</p></div>`;
}

// membersText lists a draft's members for a sentence.
export const membersText = (draft) => draft.members.map(memberKey).join(", ");

// countText is "3 members".
export const countText = (n) => `${num(n)} member${n === 1 ? "" : "s"}`;
