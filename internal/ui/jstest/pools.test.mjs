import { test } from "node:test";
import assert from "node:assert/strict";
import { examTags, clientShares, explainBody, presetsHTML, graphSlotHTML, memberExtraHTML, memberUse, poolHTML, orderHTML, PRESETS, stepHTML, keptText, poolSummary, reasonCounts, recentMember, signalsText, totalRequests } from "../assets/pools.js";

const local = (alias, host, now, extra = {}) => ({ alias, plan: "", host, recipe: `r/${alias}`, now, requests: {}, checks: [], ...extra });
const provider = (alias, plan, now, extra = {}) => ({ alias, plan, host: "", recipe: "", now, requests: {}, calls: 0, tokens: 0, checks: [], ...extra });

test("a member's use reads as reasons and counts for a Local one and calls and tokens for a Provider one", () => {
  assert.equal(reasonCounts({ ready: 12, first: 3, context: 0 }), "12 already loaded · 3 first that fits");
  assert.equal(reasonCounts({}), "");
  assert.equal(memberUse(local("a", "h", "idle", { requests: { first: 1 } })), "1 first that fits");
  assert.equal(memberUse(local("a", "h", "idle")), "no requests through the Pool");
  assert.equal(memberUse(local("a", "", "dropped", { recipe: "" })), "");
  assert.equal(memberUse(provider("max:opus", "max", "kept", { calls: 1, tokens: 1800000 })), "1 call · 1.8M tokens");
  assert.equal(memberUse(provider("max:opus", "max", "kept")), "no calls reported");
});

test("a Pool's requests add its Local members' counts and its Provider members' calls", () => {
  const pool = { members: [local("a", "h", "ready", { requests: { ready: 4, first: 1 } }), provider("max:opus", "max", "kept", { calls: 7 })] };
  assert.equal(totalRequests(pool), 12);
  assert.equal(poolSummary(pool), "2 members · 12 requests in 7 days");
  assert.equal(poolSummary({ members: [local("a", "h", "idle")] }), "1 member · no requests in 7 days");
});

test("a request resolved to a Provider member or a Harness's own call shows the model and what it went through", () => {
  assert.deepEqual(recentMember({ member: "max:claude-sonnet-5-5", api: "provider" }), { model: "claude-sonnet-5-5", via: "max", plan: true, provider: true });
  assert.deepEqual(recentMember({ member: "inkling", api: "chat" }), { model: "inkling", via: "", plan: false, provider: false });
  assert.equal(recentMember({ member: "gone:model", api: "chat" }).provider, true, "a recipe that is plan:model is a Provider member even after it left the Pool");
});

test("clients carry their share of the busiest one and who forwarded them", () => {
  const got = clientShares([{ client: "omp", requests: 8 }, { client: "peer-vicuna/omp", requests: 2 }]);
  assert.deepEqual(got.map((c) => [c.name, c.via, c.share]), [["omp", "", 1], ["omp", "vicuna", 0.25]]);
  assert.deepEqual(clientShares([]), []);
});

test("a Pool's section holds its graph and names the Roles and Clients that send to it, escaped", () => {
  const html = poolHTML({
    name: "au<to>", reserve: true, advice: ["a <b> advice"], members: [],
    roles: [{ harness: "omp", role: "plan", model: "vesta/inkling", change: true, current: "anthropic/claude-opus-5-5", why: "a Fleet model", skipped: [{ member: "max:claude-opus-5-5", why: "give-way" }] }],
    clients: [{ client: "omp", requests: 7 }],
    recent: [{ at: "2026-12-01T10:00:00Z", client: "omp", member: "inkling", reason: "ready", why: "", outcome: "ok", status: 200, api: "chat", host: "alpaca" }],
  }, "au<to>", "", `<div class="pg">the graph</div>`);
  assert.match(html, /<h2 id="pool-h-au&lt;to&gt;" tabindex="-1" class="mono">au&lt;to&gt;<\/h2>/);
  assert.match(html, /reserve/);
  assert.match(html, /<div class="pg-slot" data-pool="au&lt;to&gt;"><div class="pg">the graph<\/div><\/div>/);
  assert.match(html, /omp · plan<\/span> → <b class="mono">vesta\/inkling<\/b> <span class="tag need">change<\/span>/);
  assert.match(html, /Skipped claude-opus-5-5: ahead of Pace, so it goes last/);
  assert.match(html, /already loaded/);
  assert.match(html, /a &lt;b&gt; advice/);
  assert.doesNotMatch(html, /<to>/);
  assert.match(html, /class="card panel pool focus"/);
});

test("a Pool nobody sends to and nothing keeps says so", () => {
  const html = poolHTML({ name: "idle", members: [local("ghost", "", "dropped", { recipe: "" })], roles: [], clients: [], recent: [], advice: [] });
  assert.match(html, /No Role points at this Pool/);
  assert.match(html, /Nobody asked for this Pool's name in 7 days/);
  assert.match(html, /No request named this Pool in 7 days/);
});

test("a Pool's graph is the dry run's, a notice when it failed, and a wait before it answered", () => {
  const pool = { name: "au<to>", members: [] };
  assert.match(graphSlotHTML(pool, 0, undefined), /Resolving…/);
  const bad = graphSlotHTML(pool, 0, { error: "the Cookbook claims no Role plan of omp" });
  assert.match(bad, /Could not try this request on au&lt;to&gt;: the Cookbook claims no Role plan of omp/);
  const reply = { pool: "auto", needs: { tokens: 9000, class: "reply-short" }, endpoint: { winner: { member: "inkling", host: "dev", reason: "ready" }, order: [], error: null },
    members: [{ member: "inkling", kind: "alias", host: "dev", standing: "winner", checks: [] }] };
  const html = graphSlotHTML({ name: "auto", members: [local("inkling", "dev", "ready", { requests: { ready: 3 } })] }, 2, { reply }, { layout: "tall" });
  assert.match(html, /class="pg pg-tall"/);
  assert.match(html, /id="pgp-pg2-0"/, "each Pool's graph has ids of its own");
  assert.match(html, /3 already loaded/, "the popover of a node carries what the view knows of the member");
});

test("each preset asks a Role only of a Pool the Role points at", () => {
  const omp = PRESETS.find((p) => p.id === "omp-plan");
  assert.deepEqual(explainBody({ name: "default", roles: [{ harness: "omp", role: "plan" }] }, omp).client, { harness: "omp", role: "plan" });
  assert.deepEqual(explainBody({ name: "auto", roles: [{ harness: "claude-code", role: "sonnet" }] }, omp).client, { harness: "omp" }, "the Harness asks, with no Role the Pool has");
  const short = PRESETS[0];
  assert.deepEqual(explainBody({ name: "auto", roles: [] }, short), { model: "auto", shape: short.shape, client: {} });
  assert.notEqual(explainBody({ name: "auto" }, short).shape, short.shape, "the body holds a copy of the shape");
  assert.deepEqual(explainBody({ name: "auto" }, short, { whatIf: { card_taken: true }, fresh: true }),
    { model: "auto", shape: short.shape, client: {}, what_if: { card_taken: true }, fresh: true }, "the what-if state and asking the peers again go in the body");
  assert.equal("what_if" in explainBody({ name: "auto" }, short), false);
  assert.equal(explainBody({ name: "auto" }, { shape: { ...short.shape, effort: "high" }, client: {} }).shape.effort, "high");
});

test("a member's signals name its steps and only the signals that happened", () => {
  assert.equal(signalsText({ steps: 40, overrides: 6, cancels: 1, retries: 0, errors: 2 }), "40 steps · 6 overrides · 1 cancel · 2 errors");
  assert.equal(signalsText({ steps: 1, overrides: 1, cancels: 0, retries: 1, errors: 0 }), "1 step · 1 override · 1 retry");
  assert.equal(signalsText({ steps: 0, overrides: 3, cancels: 0, retries: 0, errors: 0 }), "3 overrides", "a member that was always replaced has overrides and no steps");
  assert.equal(signalsText({ steps: 0, overrides: 0 }), "");
  assert.equal(signalsText(undefined), "");
});

test("a Role's headline is the share Vesta chose and the owner kept, and no share without steps", () => {
  assert.deepEqual(keptText({ steps: 60, kept: 50, share: 50 / 60 }), ["83%", "50 of 60 steps chosen by Vesta and kept in 7 days"]);
  assert.equal(keptText({ steps: 0, kept: 0, share: 0 }), null);
  assert.equal(keptText(undefined), null);
});

test("what the view knows of a member goes in its popover: requests, speed, steps, Exams; nothing for a member it does not know", () => {
  const extra = memberExtraHTML(local("inkling", "alpaca", "ready", { requests: { ready: 5 }, decode_tps: 74.2, signals: { steps: 9, overrides: 2, cancels: 1, retries: 0, errors: 0 } }));
  assert.match(extra, /<div class="muse fsub">5 already loaded · <span class="num">74 tok\/s<\/span><\/div>/);
  assert.match(extra, /<div class="msig fsub"[^>]*>9 steps · 2 overrides · 1 cancel<\/div>/);
  assert.equal(memberExtraHTML(local("atlas", "alpaca", "idle", { recipe: "" })).includes("msig"), false, "a member with no steps has no line");
  assert.equal(memberExtraHTML(undefined), "");
  const html = poolHTML({
    name: "default", advice: [], clients: [], recent: [], members: [],
    roles: [{ harness: "omp", role: "default", model: "vesta/inkling", skipped: [] }, { harness: "omp", role: "plan", model: "", skipped: [] }],
    kept: [{ harness: "omp", role: "default", steps: 12, kept: 9, share: 0.75 }, { harness: "omp", role: "plan", steps: 0, kept: 0, share: 0 }],
  });
  assert.match(html, /<b class="num">75%<\/b> kept/);
  assert.match(html, /no steps/);
});

test("a member's Exam status shows per Role, escaped, with the why in the title", () => {
  assert.equal(examTags([]), "");
  assert.equal(examTags(undefined), "");
  const html = examTags([{ harness: "omp", role: "default", exam: "main", status: "failed", why: "under <the> bar" },
    { harness: "omp", role: "task", exam: "main", status: "reference", why: "the model the Role uses now" }]);
  assert.ok(html.includes("default: exam failed") && html.includes("task: exam reference") && html.includes("under &lt;the&gt; bar"));
  assert.ok(html.includes(`class="tag need"`) && html.includes(`class="tag "`));
  const extra = memberExtraHTML(local("inkling", "dev", "ready", { exams: [{ role: "default", exam: "main", status: "passed", why: "ok" }] }));
  assert.ok(extra.includes("default: exam passed") && extra.includes("mexam"));
});

test("a Pool with a proposal offers to write it, and asks with the change in view before it does", () => {
  const pool = { name: "auto", members: [{ alias: "a" }, { alias: "b" }], proposal: ["b", "a"] };
  assert.match(orderHTML(pool), /data-order-ask data-pool="auto"/);
  const ask = orderHTML(pool, true);
  assert.match(ask, /Now: <b class="mono">a, b<\/b>/);
  assert.match(ask, /Proposed: <b class="mono">b, a<\/b>/);
  assert.match(ask, /data-order-write data-pool="auto"/);
  assert.equal(orderHTML({ name: "auto", members: [] }), "", "no proposal, no button");
});

test("the step Strategy shows its evidence per member and class and what it rerouted", () => {
  const pool = {
    name: "auto", members: [{ alias: "a" }],
    step: { mode: "shadow", min_verdicts: 5, unknown: "keep", evidence: { a: { "tool-short": "unfit" } },
      classes: [{ class: "tool-short", requests: 9, rerouted: 4, ok: 7, errors: 1, cancelled: 1, rerouted_ok: 3, rerouted_errors: 1, rerouted_cancelled: 0 }] },
  };
  const html = stepHTML(pool);
  assert.match(html, /Shadow: it records what it would drop and drops nothing/);
  assert.match(html, /<span class="tag need">unfit<\/span>/);
  assert.match(html, /<span class="tag q">unknown<\/span>/, "a class with no evidence reads unknown");
  assert.match(html, /9 requests, 4 rerouted/);
  assert.equal(stepHTML({ name: "plain", members: [] }), "");
});

test("a Pool as edited is sent with the request to try, and the dry run decides over it", () => {
  const short = PRESETS[0];
  const draft = { members: ["glimmer", { plan: "max", model: "claude-sonnet-5-5", surplus: true }], strategies: ["step?"], min_verdicts: 0, unknown: "", reserve: false };
  const body = explainBody({ name: "auto", roles: [] }, short, { draft });
  assert.deepEqual(body.pool, { members: draft.members, strategies: ["step?"] });
  assert.equal(body.model, "auto");
  assert.equal("pool" in explainBody({ name: "auto", roles: [] }, short), false, "a Pool as saved sends no override");
});

test("a Pool of the Cookbook has an Edit button; one that is being edited says so and holds the bar; one that cannot be says why", () => {
  const pool = { name: "auto", members: [], roles: [], clients: [], recent: [], advice: [] };
  const plain = poolHTML(pool, "", "", "", "", { can: true });
  assert.match(plain, /<button type="button" class="btn sm pe-start" data-edit-start data-pool="auto">Edit auto<\/button>/);
  assert.match(plain, /<div class="pe-slot" data-pool="auto"><\/div>/);
  const busy = poolHTML(pool, "", "", "", "", { can: true, busy: "small" });
  assert.match(busy, /data-edit-start data-pool="auto" disabled title="Finish editing small first"/);
  const editing = poolHTML({ ...pool, proposal: ["a"] }, "", "", "", "", { editing: true, slot: `<div class="pe">bar</div>` });
  assert.match(editing, /data-editing-chip>Editing<\/span>/);
  assert.match(poolHTML({ name: "local-smart", members: [], order: true }), /<span class="chip" title="[^"]*">in list order<\/span>/);
  assert.doesNotMatch(poolHTML({ name: "auto", members: [] }), /in list order/);
  assert.match(editing, /data-editing="1"/);
  assert.match(editing, /<div class="pe-slot" data-pool="auto"><div class="pe">bar<\/div><\/div>/);
  assert.doesNotMatch(editing, /data-edit-start|Apply proposed order/, "the proposed order waits until the editing is done");
  const registry = poolHTML(pool, "", "", "", "", { why: "Not in this Host's vesta/pools.json: it comes from a Registry. Copy it." });
  assert.match(registry, /data-edit-why>Not in this Host&#39;s vesta\/pools.json/);
  assert.doesNotMatch(poolHTML(pool), /data-edit-start|data-edit-why/, "a view that never edits shows neither");
});

test("the graph of a Pool being edited has the controls of a node, and the request row is one place's html", () => {
  const reply = { host: "dev", pool: "auto", kind: "pool", scope: "fleet", needs: { tokens: 1000 }, endpoint: { winner: { member: "inkling", host: "dev", reason: "ready" }, order: [], error: null },
    members: [{ member: "inkling", kind: "alias", host: "dev", standing: "winner", checks: [] }, { member: "flux-dev", kind: "alias", host: "dev", standing: "next", checks: [] }], peers: [], notes: [] };
  const html = graphSlotHTML({ name: "auto", members: [] }, 0, { reply }, { edit: { invalid: new Map([["flux-dev", "it is an image model"]]) } });
  assert.equal((html.match(/data-grip/g) || []).length, 2);
  assert.match(html, /data-editing="1"/);
  assert.match(html, /data-member="flux-dev"[^>]*data-invalid="1"/);
  assert.doesNotMatch(graphSlotHTML({ name: "auto", members: [] }, 0, { reply }), /data-grip/);
  assert.match(presetsHTML("long"), /^<div class="seg"[^>]*>.*data-preset="long" aria-pressed="true"/);
});
