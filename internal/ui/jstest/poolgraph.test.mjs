import { test } from "node:test";
import assert from "node:assert/strict";
import { GLYPHS, graphHTML, graphModel, litMember, reasonLine, sentence } from "../assets/poolgraph.js";

const check = (id, verdict, why = id, extra = {}) => ({ id, strategy: id[0].toUpperCase() + id.slice(1), verdict, needs_request: false, why, ...extra });
const alias = (member, host, standing, checks, extra = {}) => ({ member, kind: "alias", host, standing, checks, ...extra });
const provider = (plan, model, standing, checks, extra = {}) => ({ member: `${plan}:${model}`, kind: "provider", plan, standing, checks, ...extra });

// reply is the Pool of the design: inkling answers, glimmer is dropped by its context, coder-3d waits, a Provider member is the Harness's.
const reply = (over = {}) => ({
  host: "dev", pool: "auto", kind: "pool", scope: "fleet",
  needs: { tokens: 158192, images: false, tools: true, class: "tool-long" },
  endpoint: { winner: { member: "inkling", host: "dev", reason: "ready", forward: false, load: false }, order: [{ member: "inkling", host: "dev", reason: "ready", forward: false, load: false }], error: null },
  members: [
    alias("inkling", "dev", "winner", [check("served", "pass"), check("group", "prefer", "loaded with the other members of its Group"), check("context", "pass", "158k tokens of 256k")]),
    alias("glimmer", "dev-peer", "dropped", [check("context", "fail", "158k tokens over its 131k"), check("fits", "unknown", "dev-peer decides when it arrives", { source: "dev-peer" })], { dropped_by: "context" }),
    alias("coder-3d", "dev", "standby", [check("group", "prefer", "loaded with the other members of its Group")]),
    provider("max", "claude-sonnet-5-5", "dropped", [check("pace", "fail", "plan max: ahead of Pace by 14 points"), check("endpoint", "info", "a Provider model is called by the Harness")], { dropped_by: "pace" }),
  ],
  peers: [], notes: [], ...over,
});

const byKey = (m, key) => m.nodes.find((n) => n.key === key);

test("the request takes the endpoint's winner; each member is numbered by the Pool's order and drawn by what became of it", () => {
  const m = graphModel(reply());
  assert.equal(m.lit, "inkling");
  assert.deepEqual(m.nodes.map((n) => [n.rank, n.key, n.edge, n.pill]), [
    [1, "inkling", "lit", "Answers"], [2, "glimmer", "dropped", "Dropped"], [3, "coder-3d", "standby", "Standby"], [4, "max:claude-sonnet-5-5", "dropped", "Dropped"]]);
  assert.equal(m.answer.title, "inkling");
  assert.deepEqual(m.answer.lines, ["already loaded on dev"]);
  assert.equal(m.request.title, "158k tokens");
  assert.deepEqual(m.request.lines, ["Endpoint", "tool-long · tools"]);
  assert.equal(byKey(m, "max:claude-sonnet-5-5").name, "claude-sonnet-5-5", "a Provider member is named by its model, its Plan beside it");
  assert.equal(byKey(m, "max:claude-sonnet-5-5").where, "plan max");
});

test("the drop label is the check that dropped the member, a Provider member says it is the Harness's, a waiting one says standby", () => {
  const m = graphModel(reply());
  assert.equal(byKey(m, "glimmer").label, "✕ Context: 158k tokens over its 131k");
  assert.equal(byKey(m, "max:claude-sonnet-5-5").label, "harness only · ✕ Pace: plan max: ahead of Pace by 14 points");
  assert.equal(byKey(m, "coder-3d").label, "standby");
  assert.equal(byKey(m, "inkling").label, "", "the lit edge has no label");
  const kept = graphModel(reply({ members: [provider("max", "opus", "kept", [check("plan_held", "pass")])], endpoint: { winner: null, order: [], error: { status: 400, text: "no member can answer" } } }));
  assert.equal(kept.nodes[0].label, "harness only");
  assert.equal(kept.nodes[0].pill, "Harness only");
});

test("a drop with no dropped_by is labelled by the first failing check, and one with none says dropped", () => {
  const m = graphModel(reply({ members: [alias("a", "dev", "dropped", [check("x", "pass"), check("y", "fail", "too big")]), alias("b", "dev", "dropped", [])] }));
  assert.equal(m.nodes[0].label, "✕ Y: too big");
  assert.equal(m.nodes[1].label, "✕ dropped");
});

test("the drawing names no check: any id and verdict a reply carries is a glyph on the node and a row in its popover, in order", () => {
  const r = reply({ members: [alias("inkling", "dev", "winner", [check("pace", "prefer", "behind Pace"), check("brand_new_rule", "fail", "a rule from the future"), check("odd", "mystery", "a verdict it does not know")])] });
  const html = graphHTML(r);
  const glyphs = [...html.matchAll(/<span class="cg v-(\w+)" title="([^"]*)">(.)<\/span>/g)].map((x) => [x[1], x[3]]);
  assert.deepEqual(glyphs, [["prefer", GLYPHS.prefer[0]], ["fail", GLYPHS.fail[0]], ["mystery", "·"]]);
  const rows = [...html.matchAll(/<li class="v-\w+" data-check="(\w+)">/g)].map((x) => x[1]);
  assert.deepEqual(rows, ["pace", "brand_new_rule", "odd"]);
  assert.match(html, /<b class="cstrat">Brand_new_rule<\/b><span class="cwhy">a rule from the future<\/span>/);
  assert.match(html, /<span class="sr">fails:<\/span>/, "a verdict has words as well as a glyph");
});

test("a Group links the members whose check says they load together, and only them", () => {
  const m = graphModel(reply());
  assert.equal(byKey(m, "inkling").group.text, "inkling ↔ coder-3d · Group");
  assert.equal(byKey(m, "coder-3d").group.text, "coder-3d ↔ inkling · Group");
  assert.equal(byKey(m, "glimmer").group, null);
  const alone = graphModel(reply({ members: [alias("x", "dev", "winner", [check("group", "prefer")])] }));
  assert.equal(alone.nodes[0].group.text, "in a Group");
  const info = graphModel(reply({ members: [alias("x", "dev", "winner", [check("group", "info", "not loaded in a Group")])] }));
  assert.equal(info.nodes[0].group, null);
});

test("a Role's Choice leads when it is a member of the Pool, even a Provider one the endpoint never answers with", () => {
  const choice = { harness: "omp", role: "plan", member: "max:claude-sonnet-5-5", model: "anthropic/claude-sonnet-5-5", why: "behind Pace", skipped: [] };
  const r = reply({ choice, members: reply().members.map((m) => (m.member === "max:claude-sonnet-5-5" ? { ...m, standing: "kept", dropped_by: undefined, checks: [check("pace", "pass")] } : m)) });
  assert.equal(litMember(r), "max:claude-sonnet-5-5");
  const m = graphModel(r);
  assert.equal(m.answer.title, "claude-sonnet-5-5");
  assert.deepEqual(m.answer.lines, ["called by omp, through plan max"]);
  assert.deepEqual(m.request.lines.slice(0, 1), ["omp · plan"]);
  assert.equal(byKey(m, "inkling").pill, "Endpoint answers");
  assert.equal(byKey(m, "inkling").edge, "standby");
  assert.match(m.sentence.endpoint, /A request that names auto gets inkling on dev from the endpoint/);
  // A Choice of another Pool's member is not this Pool's answer.
  assert.equal(litMember(reply({ choice: { ...choice, member: "elsewhere" } })), "inkling");
  assert.equal(litMember(reply({ choice: { ...choice, member: "" } })), "inkling");
});

test("when no member answers nothing is lit and the answer is the reason", () => {
  const r = reply({ endpoint: { winner: null, order: [], error: { status: 400, text: "pool \"auto\": no member takes images" } }, members: reply().members.slice(1) });
  const m = graphModel(r);
  assert.equal(m.lit, "");
  assert.equal(m.answer.tone, "bad");
  assert.deepEqual([m.answer.title, m.answer.lines], ["No answer", ["pool \"auto\": no member takes images"]]);
  const html = graphHTML(r);
  assert.doesNotMatch(html, /pg-edge lit/);
  assert.doesNotMatch(html, /pg-pulse/);
  assert.equal(sentence(r).text, "Nothing answers: pool \"auto\": no member takes images.");
});

test("how the endpoint reaches a member reads as a phrase", () => {
  assert.equal(reasonLine({ reason: "ready", host: "dev" }), "already loaded on dev");
  assert.equal(reasonLine({ reason: "first", host: "dev-peer", forward: true, load: true }), "first that fits on dev-peer, forwarded");
  assert.equal(reasonLine({ reason: "context", host: "dev", load: true }), "most context on dev, it loads first");
  assert.equal(reasonLine(null), "");
});

// The wide layout's width in pixels for these geometry tests: the graph is in percent of it.
const PX = 1100;
const px = (x) => (x / 100) * PX;
const bezier = (p0, p1, p2, p3, t) => {
  const u = 1 - t;
  return [0, 1].map((k) => u * u * u * p0[k] + 3 * u * u * t * p1[k] + 3 * u * t * t * p2[k] + t * t * t * p3[k]);
};
// edgePoints samples an edge in pixels: the S out of the request, then the flat run to its member.
const edgePoints = (n) => [
  ...Array.from({ length: 41 }, (_, i) => bezier(...n.curve.map(([x, y]) => [px(x), y]), i / 40)),
  ...Array.from({ length: 41 }, (_, i) => [px(n.curve[3][0]) + ((px(n.box.x) - px(n.curve[3][0])) * i) / 40, n.box.mid]),
];

function members(n, standing = (i) => (i === 0 ? "winner" : "dropped")) {
  return Array.from({ length: n }, (_, i) => alias(`m${i}`, "dev", standing(i), [check("context", standing(i) === "dropped" ? "fail" : "pass", `a reason that is long enough to take two lines in a pill, member ${i}`)], { dropped_by: "context" }));
}

test("wide: a drop label is centred on its own edge and no other edge runs through it, for any number of members", () => {
  for (const n of [2, 3, 4, 6, 8]) {
    for (const winner of [0, n - 1]) {
      const m = graphModel(reply({ members: members(n, (i) => (i === winner ? "winner" : "dropped")), endpoint: { winner: { member: `m${winner}`, host: "dev", reason: "first" }, order: [], error: null } }), "wide");
      for (const nd of m.nodes.filter((x) => x.label)) {
        const own = edgePoints(nd);
        const cx = px(nd.labelAt.x);
        assert.ok(own.some(([x, y]) => Math.abs(x - cx) < 6 && Math.abs(y - nd.labelAt.y) < 1), `${n} members: the label of ${nd.key} is on its edge`);
        // The label is at most 180 px wide (style.css) and three lines (about 56 px) tall.
        const rect = { l: cx - 90, r: cx + 90, t: nd.labelAt.y - 28, b: nd.labelAt.y + 28 };
        for (const other of m.nodes.filter((x) => x !== nd)) {
          const hit = edgePoints(other).find(([x, y]) => x > rect.l && x < rect.r && y > rect.t && y < rect.b);
          assert.equal(hit, undefined, `${n} members: the label of ${nd.key} does not touch the edge of ${other.key}`);
        }
        // Nor does it reach a node or the request.
        assert.ok(rect.r < px(m.nodes[0].box.x), `${n} members: the label of ${nd.key} ends before the nodes`);
        assert.ok(rect.l > px(nd.curve[3][0]), `${n} members: the label of ${nd.key} starts after the fan of edges`);
      }
    }
  }
});

test("wide: the number circles on the request do not overlap, the nodes do not overlap, and four members fit one screen", () => {
  for (const n of [1, 2, 4, 8]) {
    const m = graphModel(reply({ members: members(n) }), "wide");
    for (let i = 1; i < n; i++) {
      assert.ok(m.nodes[i].start.y - m.nodes[i - 1].start.y >= 24, `${n} members: circles ${i} and ${i + 1} are apart`);
      assert.ok(m.nodes[i].box.y >= m.nodes[i - 1].box.y + m.nodes[i - 1].box.h + 8, `${n} members: node ${i + 1} is below node ${i}`);
    }
    assert.ok(m.nodes[0].start.y >= m.req.y && m.nodes[n - 1].start.y <= m.req.y + m.req.h, `${n} members: the circles start on the request`);
    assert.ok(m.nodes[n - 1].box.y + m.nodes[n - 1].box.h <= m.h, `${n} members: every node is inside the graph`);
  }
  assert.ok(graphModel(reply({ members: members(4) }), "wide").h <= 420, "four members, the graph is about 400 px tall");
});

test("wide: the popover opens away from the winner, so it never covers the lit node, and its column is not the answer's", () => {
  for (let winner = 0; winner < 5; winner++) {
    const m = graphModel(reply({ members: members(5, (i) => (i === winner ? "winner" : "dropped")), endpoint: { winner: { member: `m${winner}`, host: "dev", reason: "first" }, order: [], error: null } }), "wide");
    m.nodes.forEach((nd, i) => {
      assert.equal(nd.pop, winner > i ? "up" : "down", `winner ${winner}, node ${i}`);
    });
    const col = m.nodes[0].box;
    assert.ok(col.x + col.w < m.ans.x, "the member column ends before the answer starts");
  }
  const none = graphModel(reply({ endpoint: { winner: null, order: [], error: null }, members: members(3, () => "dropped") }), "wide");
  assert.deepEqual(none.nodes.map((n) => n.pop), ["down", "down", "down"]);
});

test("tall: the request on top, the nodes stacked, the answer last; a drop label sits under its own node and makes room", () => {
  const m = graphModel(reply(), "tall");
  assert.equal(m.layout, "tall");
  assert.ok(m.req.y + m.req.h < m.nodes[0].box.y);
  m.nodes.forEach((nd, i) => {
    if (i) {
      const prev = m.nodes[i - 1];
      const room = prev.box.y + prev.box.h + (prev.label ? 36 : 0);
      assert.ok(nd.box.y >= room, `node ${i + 1} starts under node ${i} and its label`);
    }
    if (nd.label) {
      assert.equal(nd.labelAt.x, nd.box.x);
      assert.ok(nd.labelAt.y >= nd.box.y + nd.box.h, `the label of ${nd.key} is under its node`);
      assert.ok(nd.labelAt.y + 30 <= (m.nodes[i + 1]?.box.y ?? m.ans.y), `and above the next`);
    }
  });
  const last = m.nodes.at(-1);
  assert.ok(m.ans.y >= last.labelAt.y + 30, "the answer is below the last label");
  assert.ok(m.h >= m.ans.y + m.ans.h, "the graph holds the answer");
  assert.match(m.spine, /^M/);
  // The branches leave the spine at x 16 and the lit one goes in at the node; the others stop short of it, at a terminal.
  assert.ok(m.nodes.every((n) => n.start.x === 16));
  assert.ok(m.nodes.filter((n) => !n.lit).every((n) => n.term && n.term.x < n.box.x));
  assert.ok(byKey(m, "inkling").path && byKey(m, "inkling").out);
});

test("the markup draws both layouts: one svg for the paths that fail, one lit, a numbered circle, label and terminal for each edge", () => {
  for (const layout of ["wide", "tall"]) {
    const html = graphHTML(reply(), { layout, id: "pg0" });
    assert.match(html, new RegExp(`<div class="pg pg-${layout}" data-layout="${layout}"`));
    assert.equal(html.match(/<svg class="pg-svg"/g).length, 1);
    assert.equal(html.match(/<svg class="pg-svg lit"/g).length, 1);
    assert.equal(html.match(/class="pg-num /g).length, 4);
    assert.equal(html.match(/class="pg-term dropped"/g).length, 2, "a crossed terminal for each dropped member");
    assert.equal(html.match(/class="pg-term standby"/g).length, 1, "a hollow one for the one that waits");
    assert.equal(html.match(/class="pg-label /g).length, 3);
    assert.equal(html.match(/class="pg-edge dropped"/g).length, 2);
    assert.equal(html.match(/class="pg-edge standby"/g).length, 1);
    assert.match(html, /<path class="pg-pulse"/);
    assert.equal(html.includes("vector-effect"), layout === "wide", "a stretched graph keeps its strokes one width");
    assert.equal(html.includes("viewBox"), layout === "wide");
    assert.match(html, /<p class="pg-sentence" data-answer="inkling">inkling answers: already loaded on dev\.<\/p>/);
  }
});

test("a node's popover has every check with its verdict in words, the peer that said it, and the extra html; the pinned one is open", () => {
  const html = graphHTML(reply(), { id: "pg1", open: "glimmer", extra: (name) => `<i class="x">${name}</i>` });
  const node = html.split(`<div class="pg-node"`).find((s) => s.startsWith(` data-member="glimmer"`));
  assert.match(node, /data-open="1"/);
  assert.match(node, /aria-expanded="true" aria-controls="pgp-pg1-1"/);
  assert.match(node, /id="pgp-pg1-1" role="region"/);
  assert.match(node, /<p class="pg-popdrop">Dropped by Context\.<\/p>/);
  assert.match(node, /<span class="sr">fails:<\/span><b class="cstrat">Context<\/b><span class="cwhy">158k tokens over its 131k<\/span>/);
  assert.match(node, /<span class="sr">only another Host can say:<\/span>.*asked dev-peer/);
  assert.match(node, /<i class="x">glimmer<\/i>/);
  assert.equal((html.match(/data-open="1"/g) || []).length, 1, "one popover is pinned");
  assert.match(html, /aria-expanded="false"/);
});

test("names, hosts and reasons from a reply are escaped", () => {
  const r = reply({ pool: "<p>", members: [alias("a<b>", "h\"x", "winner", [check("c<d>", "pass", "<script>alert(1)</script>")])],
    endpoint: { winner: { member: "a<b>", host: "h\"x", reason: "ready" }, order: [], error: null } });
  const html = graphHTML(r, { id: "x\"y" });
  assert.doesNotMatch(html, /<script>|<b>|<p>[^<]|x"y/);
  assert.match(html, /a&lt;b&gt;/);
});

test("an edited Pool: every node has a handle, move up and down (the ends cannot) and remove, and a refused member is red with its sentence", () => {
  const html = graphHTML(reply(), { layout: "wide", id: "t", edit: { invalid: new Map([["glimmer", "pool \"auto\" mixes chat models (inkling) with image models (glimmer)"]]) } });
  assert.equal((html.match(/data-grip/g) || []).length, 4);
  assert.match(html, /aria-label="Drag inkling to reorder"/);
  assert.match(html, /data-move="-1" aria-label="Move inkling up" title="Move up" disabled/, "the first cannot move up");
  assert.doesNotMatch(html, /data-move="-1" aria-label="Move glimmer up" title="Move up" disabled/);
  assert.match(html, /data-move="1" aria-label="Move claude-sonnet-5-5 down" title="Move down" disabled/, "the last cannot move down");
  assert.match(html, /aria-label="Remove coder-3d from auto"/);
  assert.match(html, /data-member="glimmer" data-index="1"[^>]*data-invalid="1"/);
  assert.match(html, /<span class="pg-pill bad">Invalid<\/span>/);
  assert.match(html, /Invalid: pool &quot;auto&quot; mixes chat models/);
  assert.doesNotMatch(graphHTML(reply(), { id: "t" }), /data-grip|data-invalid|data-editing/);
});

test("a tall node of an edited Pool leaves room for its controls, and the edges still leave from the top of it", () => {
  const plain = graphModel(reply(), "tall");
  const edit = graphModel(reply(), "tall", { invalid: new Map() });
  const [a, b] = [plain.nodes[1], edit.nodes[1]];
  assert.equal(b.box.h - a.box.h, 48);
  assert.equal(b.box.mid - b.box.y, a.box.mid - a.box.y, "the edge meets the node where the content is");
  assert.ok(edit.h > plain.h);
  assert.equal(graphModel(reply(), "wide", { invalid: new Map() }).nodes[0].box.h, graphModel(reply(), "wide").nodes[0].box.h, "a wide node keeps its size: its controls sit in its margins");
});
