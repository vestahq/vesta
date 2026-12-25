// The Pool graph: one Pool drawn as it resolves a request, from a POST /pools/explain reply and nothing else. The
// request on one side, a small node for each member in the Pool's order, the answer on the other; a curve from the
// request to every member, the order as a numbered circle on it; the path the request takes lit and thick; a branch that
// fails dashed and grey with the check that dropped it as a pill on its own edge and a crossed terminal; a branch that
// waits dotted. Everything is a pure function of the reply and the layout, for jstest. The drawing names no check: a
// member's checks are drawn as the glyph of their verdict, in the order the reply has them, and a rule the endpoint
// learns later appears as one more glyph and one more row in the node's popover. The one id it reads is GROUP_CHECK,
// for the badge that links the members a Group loads together.
import { compact, esc } from "./format.js";
import { memberName, poolReasonText } from "./reasons.js";

// GROUP_CHECK is the id of the check that says a member is loaded with the others of its Group.
export const GROUP_CHECK = "group";

// GLYPHS are the verdicts of a check as [glyph, words]. Colour never stands alone: each verdict has its own glyph and the
// words are what a screen reader reads.
export const GLYPHS = {
  pass: ["✓", "passes"],
  fail: ["✕", "fails"],
  prefer: ["↑", "goes first"],
  info: ["i", "does not decide here"],
  unknown: ["?", "only another Host can say"],
};

// STANDINGS are what a member's standing in the reply says, as [pill, tone].
const STANDINGS = {
  winner: ["Endpoint answers", "info"],
  next: ["Next", "muted"],
  standby: ["Standby", "muted"],
  dropped: ["Dropped", "bad"],
  kept: ["Harness only", "muted"],
};

// The wide layout is x in percent of the graph's width and y in pixels: the request on the left, the members stacked in
// the middle, the answer on the right. The tall layout (a phone) is all pixels: the request on top, the members
// stacked, the answer at the bottom, and the branches leave a spine down the left.
const WIDE = { req: [0, 14], mem: [44, 72], ans: [84, 100], fan: 24, labelX: 34, term: 78, row: 96, node: 84, pad: 14, step: 44, reqMin: 104, ansH: 104 };
const TALL = { spine: 16, left: 44, termX: 36, reqH: 92, ansH: 92, node: 84, ctl: 48, gap: 16, labelH: 36, labelGap: 6 };

const f = (n) => Math.round(n * 10) / 10;

// litMember is the name of the member the request takes: the Role's Choice when the reply has one and it is a member of
// this Pool, else the endpoint's winner; "" when none answers.
export function litMember(reply) {
  const names = new Set((reply.members ?? []).map((m) => m.member));
  const c = reply.choice;
  if (c && names.has(c.member)) return c.member;
  const w = reply.endpoint?.winner;
  return w && names.has(w.member) ? w.member : "";
}

// dropCheck is the check a dropped member is dropped by: the one the reply names, else the first that fails.
function dropCheck(m) {
  const checks = m.checks ?? [];
  return checks.find((c) => c.id === m.dropped_by) ?? checks.find((c) => c.verdict === "fail") ?? null;
}

// glyphOf is a verdict as [glyph, words]; a verdict it does not know is shown as it came.
function glyphOf(verdict) {
  return GLYPHS[verdict] ?? ["·", verdict || "unknown"];
}

// stepOf is the endpoint's step for a member: the one that says how it would be answered.
function stepOf(reply, name) {
  return (reply.endpoint?.order ?? []).find((s) => s.member === name) ?? null;
}

// reasonLine says how the endpoint reaches a member: "already loaded on dev", "first that fits on dev-peer, forwarded".
export function reasonLine(step) {
  if (!step) return "";
  const why = step.reason ? poolReasonText(step.reason) : "";
  const on = step.host ? `on ${step.host}` : "";
  const head = [why, on].filter(Boolean).join(" ");
  const tail = [step.forward ? "forwarded" : "", step.load && step.reason !== "ready" && step.reason !== "first" ? "it loads first" : ""].filter(Boolean);
  return [head, ...tail].join(", ");
}

// requestNode is the request as the decision read it.
function requestNode(reply) {
  const n = reply.needs ?? {};
  const who = reply.choice ? `${reply.choice.harness} · ${reply.choice.role}` : "Endpoint";
  const flags = [n.class, n.tools ? "tools" : "", n.images ? "images" : ""].filter(Boolean).join(" · ");
  return { title: `${compact(n.tokens ?? 0)} tokens`, lines: [who, flags].filter(Boolean) };
}

// answerNode is what the request ends with: the member that answers and how, or why none does.
function answerNode(reply, lit) {
  const m = (reply.members ?? []).find((x) => x.member === lit);
  if (m) {
    if (m.kind === "provider") {
      const by = reply.choice ? `called by ${reply.choice.harness}` : "called by the Harness";
      return { tone: "ok", title: memberName(m.member), lines: [`${by}, through plan ${m.plan}`], name: m.member };
    }
    const reason = reasonLine(stepOf(reply, m.member));
    return { tone: "ok", title: m.member, lines: [reason || (m.host ? `on ${m.host}` : "")].filter(Boolean), name: m.member };
  }
  const text = reply.endpoint?.error?.text || reply.choice?.why || "no member can answer";
  return { tone: "bad", title: "No answer", lines: [text], name: "" };
}

// sentence is the whole answer in a line for under the Pool's name, and the endpoint's own answer when the Choice a Role
// made differs from it ("" when it does not).
export function sentence(reply) {
  const lit = litMember(reply);
  const w = reply.endpoint?.winner;
  const ans = answerNode(reply, lit);
  if (!lit) return { text: `Nothing answers: ${ans.lines[0]}.`, endpoint: "" };
  const m = reply.members.find((x) => x.member === lit);
  const how = ans.lines[0] ? `: ${ans.lines[0]}` : "";
  const text = `${ans.title} answers${how}.`;
  const differs = reply.choice && w && w.member !== m.member;
  const endpoint = differs
    ? `A request that names ${reply.pool} gets ${w.member}${w.host ? ` on ${w.host}` : ""} from the endpoint, which never calls a Provider model.`
    : reply.choice && !w && reply.endpoint?.error ? `A request that names ${reply.pool} gets an error from the endpoint: ${reply.endpoint.error.text}.` : "";
  return { text, endpoint };
}

// pillOf is the status pill of a member as [text, tone].
function pillOf(m, lit) {
  if (m.member === lit) return ["Answers", "ok"];
  return STANDINGS[m.standing] ?? [m.standing || "Unknown", "muted"];
}

// labelOf is the pill on a member's edge: the check that dropped it, what it waits as, or that only a Harness calls it.
function labelOf(m, lit) {
  if (m.member === lit) return "";
  const harness = m.kind === "provider" ? "harness only" : "";
  if (m.standing === "dropped") {
    const c = dropCheck(m);
    return [harness, c ? `✕ ${c.strategy}: ${c.why}` : "✕ dropped"].filter(Boolean).join(" · ");
  }
  if (harness) return harness;
  return m.standing === "next" ? "next" : m.standing === "standby" ? "standby" : "";
}

// edgeClass is how an edge is drawn: lit, dropped, standby (it waits) or harness (a Provider member the Harness calls).
function edgeClass(m, lit) {
  if (m.member === lit) return "lit";
  if (m.standing === "dropped") return "dropped";
  return m.kind === "provider" ? "harness" : "standby";
}

// groupBadges say which members a Group loads together: each member whose check says it is, with the others of them.
function groupBadges(members) {
  const grouped = members.filter((m) => (m.checks ?? []).some((c) => c.id === GROUP_CHECK && c.verdict === "prefer"));
  const out = new Map();
  for (const m of grouped) {
    const others = grouped.filter((o) => o !== m).map((o) => o.member);
    const why = m.checks.find((c) => c.id === GROUP_CHECK).why;
    out.set(m.member, { text: others.length ? `${m.member} ↔ ${others.join(", ")} · Group` : "in a Group", why });
  }
  return out;
}

// graphModel places everything: boxes, curves, number circles, labels and terminals, in the units of layout ("wide":
// x in percent, y in pixels; "tall": pixels). It reads only the reply, and edit when the Pool is being edited: edit.invalid
// is a Map from a member's name to the sentence of the check that refuses it, which turns its node red. A tall node of an
// edited Pool has a row of controls under it.
export function graphModel(reply, layout = "wide", edit = null) {
  const members = reply.members ?? [];
  const lit = litMember(reply);
  const badges = groupBadges(members);
  const litIndex = members.findIndex((m) => m.member === lit);
  const nodes = members.map((m, i) => {
    const invalid = edit?.invalid.get(m.member) ?? "";
    const [pill, tone] = invalid ? ["Invalid", "bad"] : pillOf(m, lit);
    const where = m.kind === "provider" ? `plan ${m.plan}` : m.host || "no Host";
    return {
      key: m.member, index: i, rank: i + 1, where, name: m.kind === "provider" ? memberName(m.member) : m.member,
      kind: m.kind, standing: m.standing, lit: m.member === lit, pill, tone, edge: edgeClass(m, lit), label: labelOf(m, lit), invalid,
      checks: (m.checks ?? []).map((c) => ({ ...c, glyph: glyphOf(c.verdict) })),
      droppedBy: m.standing === "dropped" ? dropCheck(m)?.id ?? "" : "",
      group: badges.get(m.member) ?? null,
      pop: litIndex > i ? "up" : "down",
    };
  });
  const model = { layout, edit: Boolean(edit), lit, request: requestNode(reply), answer: answerNode(reply, lit), nodes, sentence: sentence(reply), pool: reply.pool };
  return layout === "tall" ? placeTall(model) : placeWide(model);
}

function placeWide(model) {
  const g = WIDE;
  const n = model.nodes.length;
  const stack = n ? (n - 1) * g.row + g.node : 0;
  const reqH = Math.max(g.reqMin, (n - 1) * g.step + 44);
  const h = Math.max(stack, reqH, g.ansH) + 2 * g.pad;
  const c = h / 2;
  const top = (h - stack) / 2;
  model.h = f(h);
  model.req = { x: g.req[0], w: g.req[1] - g.req[0], y: f(c - reqH / 2), h: reqH };
  model.ans = { x: g.ans[0], w: g.ans[1] - g.ans[0], y: f(c - g.ansH / 2), h: g.ansH, cy: f(c) };
  model.nodes.forEach((nd, i) => {
    const mid = top + i * g.row + g.node / 2;
    const ys = c + (i - (n - 1) / 2) * g.step;
    const xm = (g.req[1] + g.fan) / 2;
    // The edge fans out of the request in a short S, then runs flat to its member: its label sits on the flat part, where
    // no other edge is within a row of it.
    const p = [[g.req[1], ys], [xm, ys], [xm, mid], [g.fan, mid]];
    nd.box = { x: g.mem[0], w: g.mem[1] - g.mem[0], y: f(top + i * g.row), h: g.node, mid: f(mid) };
    nd.d = `M${p[0][0]},${f(ys)} C${xm},${f(ys)} ${xm},${f(mid)} ${g.fan},${f(mid)} L${g.mem[0]},${f(mid)}`;
    nd.start = { x: g.req[1], y: f(ys) };
    nd.labelAt = { x: g.labelX, y: f(mid) };
    nd.curve = p;
    if (nd.lit) {
      const xa = (g.mem[1] + g.ans[0]) / 2;
      nd.out = `M${g.mem[1]},${f(mid)} C${xa},${f(mid)} ${xa},${f(c)} ${g.ans[0]},${f(c)}`;
      nd.path = `${nd.d} L${g.mem[1]},${f(mid)} ${nd.out.replace(/^M[^C]*/, "")}`;
    } else {
      nd.out = `M${g.mem[1]},${f(mid)} L${g.term},${f(mid)}`;
      nd.term = { x: g.term, y: f(mid) };
    }
  });
  return model;
}

function placeTall(model) {
  const g = TALL;
  let y = g.reqH + g.gap * 1.5;
  const sp = g.spine;
  model.req = { x: g.left, y: 0, h: g.reqH, cy: g.reqH / 2 };
  const rc = g.reqH / 2;
  const nodeH = model.edit ? g.node + g.ctl : g.node;
  model.nodes.forEach((nd) => {
    const mid = y + g.node / 2;
    const join = mid - 26;
    const end = nd.lit ? g.left : g.termX;
    nd.box = { x: g.left, y: f(y), h: nodeH, mid: f(mid) };
    nd.start = { x: sp, y: f(join) };
    nd.d = `M${sp},${f(join)} C${sp},${f(mid - 4)} ${sp + 10},${f(mid)} ${end},${f(mid)}`;
    nd.labelAt = nd.label ? { x: g.left, y: f(y + nodeH + g.labelGap) } : null;
    if (!nd.lit) nd.term = { x: g.termX, y: f(mid) };
    y += nodeH + (nd.label ? g.labelH : 0) + g.gap;
  });
  const ansTop = y - g.gap + g.gap * 1.5;
  const ca = ansTop + g.ansH / 2;
  model.ans = { x: g.left, y: f(ansTop), h: g.ansH, cy: f(ca) };
  model.h = f(ansTop + g.ansH + 4);
  const start = `M${g.left},${rc} C${sp + 10},${rc} ${sp},${rc + 4} ${sp},${rc + 20}`;
  const down = (to) => `L${sp},${f(to)}`;
  const into = `C${sp},${f(ca - 4)} ${sp + 10},${f(ca)} ${g.left},${f(ca)}`;
  model.spine = `${start} ${down(ca - 16)} ${into}`;
  const lit = model.nodes.find((nd) => nd.lit);
  if (lit) {
    const m = lit.box.mid;
    lit.path = `${start} ${down(lit.start.y)} ${lit.d.replace(/^M[^C]*/, "")}`;
    lit.out = `M${g.left},${f(m + 14)} C${sp + 10},${f(m + 14)} ${sp},${f(m + 18)} ${sp},${f(m + 34)} ${down(ca - 16)} ${into}`;
  }
  return model;
}

// ---- drawing ----

const pos = (layout, x, y) => (layout === "tall" ? `left:${x}px;top:${y}px` : `left:${x}%;top:${y}px`);
const boxStyle = (layout, b) => (layout === "tall" ? `left:${b.x}px;top:${b.y}px;height:${b.h}px;right:0` : `left:${b.x}%;width:${b.w}%;top:${b.y}px;height:${b.h}px`);

function checkRows(nd) {
  return nd.checks.map((c) => {
    const [glyph, words] = c.glyph;
    const src = c.source ? ` <span class="pg-src">asked ${esc(c.source)}</span>` : "";
    return `<li class="v-${esc(c.verdict)}" data-check="${esc(c.id)}"><span class="cg" aria-hidden="true">${glyph}</span><span class="sr">${esc(words)}:</span>` +
      `<b class="cstrat">${esc(c.strategy)}</b><span class="cwhy">${esc(c.why)}${src}</span></li>`;
  }).join("");
}

// nodeHTML is one member's node: rank and where it runs, the status pill, the name, the glyph of each check and the
// Group badge; the popover holds every check with its verdict and why, and extra, the caller's html for the rest of
// what it knows of the member. The node opens it on hover and focus; the name button pins it.
function nodeHTML(nd, ctx) {
  const id = `${ctx.id}-${nd.index}`;
  const glyphs = nd.checks.map((c) => `<span class="cg v-${esc(c.verdict)}" title="${esc(`${c.strategy}: ${c.why}`)}">${c.glyph[0]}</span>`).join("");
  const badge = nd.group ? `<span class="pg-group" title="${esc(nd.group.why)}">${esc(nd.group.text)}</span>` : "";
  const open = ctx.open === nd.key;
  const changed = ctx.changed?.has(nd.key);
  const dot = changed ? `<i class="pg-dot" title="Its state differs from the real one: a what-if"><span class="sr">A what-if sets its state</span></i>` : "";
  const drop = nd.droppedBy ? `<p class="pg-popdrop">Dropped by ${esc(nd.checks.find((c) => c.id === nd.droppedBy)?.strategy ?? nd.droppedBy)}.</p>` : "";
  const bad = nd.invalid ? `<p class="pg-popdrop">Invalid: ${esc(nd.invalid)}</p>` : "";
  const who = esc(nd.name);
  const last = ctx.count - 1;
  const ctl = ctx.edit
    ? `<button type="button" class="pg-drag" data-grip aria-label="Drag ${who} to reorder" title="Drag to reorder"><i aria-hidden="true"></i></button>` +
      `<div class="pg-btns"><button type="button" data-move="-1" aria-label="Move ${who} up" title="Move up"${nd.index === 0 ? " disabled" : ""}>▲</button>` +
      `<button type="button" data-move="1" aria-label="Move ${who} down" title="Move down"${nd.index === last ? " disabled" : ""}>▼</button>` +
      `<button type="button" data-remove aria-label="Remove ${who} from ${esc(ctx.pool)}" title="Remove from the Pool">✕</button></div>`
    : "";
  return `<div class="pg-node" data-member="${esc(nd.key)}" data-index="${nd.index}" data-standing="${esc(nd.standing)}" data-edge="${nd.edge}" data-pop="${nd.pop}"${nd.lit ? ` data-lit="1"` : ""}${nd.invalid ? ` data-invalid="1"` : ""}${changed ? ` data-differs="1"` : ""}${open ? ` data-open="1"` : ""} style="${boxStyle(ctx.layout, nd.box)}">` +
    `<div class="pg-top"><span class="pg-rank num">${nd.rank} · ${esc(nd.where)}</span><span class="pg-pill ${nd.tone}">${esc(nd.pill)}</span></div>` +
    `<button type="button" class="pg-name mono" aria-expanded="${open}" aria-controls="pgp-${id}">${esc(nd.name)}${dot}</button>` +
    `<div class="pg-glyphs" aria-hidden="true">${glyphs}</div>${badge}${ctl}` +
    `<div class="pg-pop" id="pgp-${id}" role="region" aria-label="${esc(`What the checks say of ${nd.name}`)}"><button type="button" class="pg-close" aria-label="Close the checks">✕</button><h4 class="pg-poph mono">${esc(nd.name)}<span> · ${esc(nd.where)}</span></h4>` +
    `${bad}${drop}<ul class="pg-checks">${checkRows(nd)}</ul>${ctx.extra ? ctx.extra(nd.key) : ""}</div></div>`;
}

// graphHTML draws the graph of reply. opts.layout is "wide" or "tall", opts.open the member whose popover is pinned,
// opts.extra a function from a member's name to html for the foot of its popover (already escaped), opts.changed the names
// of the members whose state a what-if sets (each gets a dot), opts.id a prefix that keeps element ids apart when several
// graphs are on one page, opts.edit {invalid} that the Pool is being edited: each node gets its controls (a handle to
// drag, move up and down, remove) and an invalid member is red.
export function graphHTML(reply, opts = {}) {
  const layout = opts.layout === "tall" ? "tall" : "wide";
  const m = graphModel(reply, layout, opts.edit);
  const ctx = { layout, open: opts.open ?? "", extra: opts.extra, changed: opts.changed, id: esc(opts.id ?? "pg"), edit: Boolean(opts.edit), count: m.nodes.length, pool: m.pool };
  const wide = layout === "wide";
  const edges = m.nodes.filter((n) => !n.lit);
  const litNode = m.nodes.find((n) => n.lit);
  // A wide graph stretches its x (percent) over the width, so its strokes must not scale with it.
  const vec = wide ? ` vector-effect="non-scaling-stroke"` : "";
  const line = (cls, d, member) => `<path class="${cls}" d="${d}"${member === undefined ? "" : ` data-member="${esc(member)}"`}${vec}/>`;
  const others = edges.map((n) => line(`pg-edge ${n.edge}`, n.d, n.key) + (n.out ? line(`pg-link ${n.edge}`, n.out) : "")).join("");
  const spine = wide ? "" : `<path class="pg-spine" d="${m.spine}"/>`;
  const rest = (d) => d.replace(/^M[^C]*/, "");
  const lit = litNode
    ? line("pg-edge lit", wide ? litNode.d : litNode.path, litNode.key) + line("pg-edge lit pg-out", litNode.out) +
      line("pg-pulse", `${litNode.path} ${wide ? "" : rest(litNode.out)}`.trim())
    : "";
  const view = wide ? `viewBox="0 0 100 ${m.h}" preserveAspectRatio="none"` : "";
  const svg = `<svg class="pg-svg" ${view} aria-hidden="true" focusable="false">${spine}${others}</svg>` +
    (lit ? `<svg class="pg-svg lit" ${view} aria-hidden="true" focusable="false">${lit}</svg>` : "");
  const req = `<div class="pg-box pg-req" style="${boxStyle(layout, m.req)}"><span class="pg-k">Request</span><b class="pg-t">${esc(m.request.title)}</b>` +
    m.request.lines.map((l) => `<span class="pg-s">${esc(l)}</span>`).join("") + `</div>`;
  const ans = `<div class="pg-box pg-ans ${m.answer.tone}" data-member="${esc(m.answer.name)}" style="${boxStyle(layout, m.ans)}"><span class="pg-k">Answer</span><b class="pg-t">${esc(m.answer.title)}</b>` +
    m.answer.lines.map((l) => `<span class="pg-s">${esc(l)}</span>`).join("") + `</div>`;
  const nodes = m.nodes.map((n) => nodeHTML(n, ctx)).join("");
  const nums = m.nodes.map((n) => `<span class="pg-num ${n.lit ? "lit" : n.edge}" style="${wide ? `left:calc(${n.start.x}% + 16px);top:${n.start.y}px` : pos(layout, n.start.x, n.start.y)}" aria-hidden="true">${n.rank}</span>`).join("");
  const labels = m.nodes.filter((n) => n.label && n.labelAt).map((n) => `<span class="pg-label ${n.edge}" data-member="${esc(n.key)}" style="${pos(layout, n.labelAt.x, n.labelAt.y)}" title="${esc(n.label)}">${esc(n.label)}</span>`).join("");
  const terms = m.nodes.filter((n) => n.term).map((n) => `<span class="pg-term ${n.edge}" style="${pos(layout, n.term.x, n.term.y)}" aria-hidden="true">${n.edge === "dropped" ? "✕" : ""}</span>`).join("");
  const tail = m.sentence.endpoint ? `<p class="pg-endpoint fsub">${esc(m.sentence.endpoint)}</p>` : "";
  return `<p class="pg-sentence" data-answer="${esc(m.lit)}">${esc(m.sentence.text)}</p>${tail}` +
    `<div class="pg pg-${layout}" data-layout="${layout}"${opts.edit ? ` data-editing="1"` : ""} style="height:${m.h}px" role="group" aria-label="${esc(`How a request flows through ${m.pool}`)}">${svg}${req}${nodes}${nums}${labels}${terms}${ans}</div>`;
}
