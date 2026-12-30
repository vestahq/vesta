import { test } from "node:test";
import assert from "node:assert/strict";
import { change, changedMembers, emptyWhatIf, harnessesOf, peerNote, posAt, realLoaded, resetMember, rolesOf, scenarioHTML, scenarioOf, setSwitch, SLIDER_MAX, switchesFor, tokensAt, whatIfBody, whatIfCount, whatIfHTML, whatIfNote, winnerLine } from "../assets/poolscenario.js";
import { graphSlotHTML, PRESETS } from "../assets/pools.js";

const check = (id, verdict, why = id) => ({ id, strategy: id, verdict, needs_request: false, why });
const alias = (member, host, checks = [], group = []) => ({ member, kind: "alias", host, standing: "next", checks, ...(group.length ? { group } : {}) });
const plan = (member) => ({ member, kind: "provider", plan: member.split(":")[0], standing: "kept", checks: [] });
const reply = (members) => ({ host: "dev", pool: "auto", needs: { tokens: 8000 }, endpoint: { winner: null, order: [], error: null }, members, peers: [] });
// The Pool of the design: inkling here, loaded with its Group partner; glimmer on a peer; a Provider member.
const real = reply([
  alias("inkling", "dev", [check("loaded", "prefer"), check("group", "prefer")], ["coder-3d-recipe"]),
  alias("glimmer", "dev-peer", [check("ready_on_peer", "info")]),
  plan("max:claude-sonnet-5-5"),
]);

test("the prompt-size slider is logarithmic from 1k to 256k, to three significant figures, and a size maps back to its position", () => {
  assert.equal(tokensAt(0), 1000);
  assert.equal(tokensAt(300), 8000);
  assert.equal(tokensAt(600), 64000);
  assert.equal(tokensAt(SLIDER_MAX), 256000);
  assert.equal(tokensAt(535), 40800, "a position between ticks is three figures, not 40,8xx");
  assert.equal(tokensAt(-5), 1000);
  assert.equal(tokensAt(9999), 256000);
  assert.deepEqual([1000, 8000, 64000, 256000, 150000].map(posAt), [0, 300, 600, 800, 723]);
  assert.equal(posAt(999999), SLIDER_MAX, "a size over the slider sits at its end");
  assert.equal(posAt(0), 0);
});

test("a control makes the scenario no preset's and changes only its own field; the Role goes with the Harness", () => {
  const omp = scenarioOf(PRESETS.find((p) => p.id === "omp-plan"));
  assert.equal(omp.preset, "omp-plan");
  const big = change(omp, "tokens", 90000);
  assert.deepEqual([big.preset, big.shape.prompt_tokens, big.shape.tools, big.client], ["", 90000, true, { harness: "omp", role: "plan" }]);
  assert.equal(omp.shape.prompt_tokens, 40000, "the scenario it came from is not changed");
  assert.equal(change(omp, "images", true).shape.images, 1);
  assert.equal(change(omp, "tools", false).shape.tools, false);
  assert.equal(change(omp, "effort", "high").shape.effort, "high");
  assert.equal("effort" in change(change(omp, "effort", "high"), "effort", "").shape, false, "no effort is none, not an empty string");
  assert.deepEqual(change(omp, "harness", "claude-code").client, { harness: "claude-code" }, "the Role of another Harness is not kept");
  assert.deepEqual(change(omp, "harness", "").client, {});
  assert.deepEqual(change(omp, "role", "smol").client, { harness: "omp", role: "smol" });
  assert.deepEqual(change(omp, "role", "").client, { harness: "omp" });
  assert.throws(() => change(omp, "nope", 1));
});

test("the Harnesses and Roles to pick are those the Pools' Roles name, and the scenario's own", () => {
  const pools = [{ roles: [{ harness: "omp", role: "plan" }, { harness: "omp", role: "smol" }] }, { roles: [{ harness: "claude-code", role: "sonnet" }, { harness: "omp", role: "plan" }] }, {}];
  const sc = scenarioOf(PRESETS[0]);
  assert.deepEqual(harnessesOf(pools, sc), ["omp", "claude-code"]);
  assert.deepEqual(harnessesOf(pools, change(sc, "harness", "codex")), ["omp", "claude-code", "codex"]);
  assert.deepEqual(rolesOf(pools, "omp", sc), ["plan", "smol"]);
  assert.deepEqual(rolesOf(pools, "omp", change(change(sc, "harness", "omp"), "role", "task")), ["plan", "smol", "task"]);
  assert.deepEqual(rolesOf(pools, "codex", sc), []);
});

test("what-if state goes in the body only when it sets something, and counts what it sets", () => {
  assert.equal(whatIfBody(undefined), undefined);
  assert.equal(whatIfBody(emptyWhatIf()), undefined);
  assert.equal(whatIfCount(emptyWhatIf()), 0);
  const s = setSwitch(setSwitch(emptyWhatIf(), "glimmer", "host_down", true, real), "max:claude-sonnet-5-5", "plan_over_pace", true, real);
  assert.deepEqual(whatIfBody(s), { members: { glimmer: { host_down: true }, "max:claude-sonnet-5-5": { plan_over_pace: true } } });
  assert.equal(whatIfCount(s), 2);
  const off = setSwitch(s, "glimmer", "host_down", false, real);
  assert.deepEqual(whatIfBody(off), { members: { "max:claude-sonnet-5-5": { plan_over_pace: true } } }, "a switch turned off leaves no empty member");
  assert.equal(whatIfCount(s), 2, "the state it came from is not changed");
});

test("a game that holds the card takes what Vesta had loaded on this Host: turning it on unloads the Host's members, off gives them back", () => {
  const on = setSwitch(emptyWhatIf(), "inkling", "card_taken", true, real);
  assert.deepEqual(whatIfBody(on), { card_taken: true, members: { inkling: { loaded: false } } }, "glimmer is on a peer: the game holds this Host's card, not its");
  const off = setSwitch(on, "inkling", "card_taken", false, real);
  assert.equal(whatIfBody(off), undefined);
  const kept = setSwitch(setSwitch(emptyWhatIf(), "glimmer", "loaded", true, real), "inkling", "card_taken", true, real);
  assert.deepEqual(whatIfBody(setSwitch(kept, "inkling", "card_taken", false, real)), { members: { glimmer: { loaded: true } } });
});

test("resetting a member takes it back to the real state, and a member of this Host also gives back the card", () => {
  let s = setSwitch(emptyWhatIf(), "inkling", "card_taken", true, real);
  s = setSwitch(s, "glimmer", "host_down", true, real);
  assert.deepEqual(whatIfBody(resetMember(s, "glimmer", real)), { card_taken: true, members: { inkling: { loaded: false } } }, "a member of a peer leaves the game alone");
  assert.deepEqual(whatIfBody(resetMember(s, "inkling", real)), { members: { glimmer: { host_down: true } } });
});

test("a member has the switches that mean something for it", () => {
  const keys = (m) => switchesFor(m, real).map((x) => x[0]);
  assert.deepEqual(keys(real.members[0]), ["loaded", "host_down", "card_taken", "group_partner_loaded"]);
  assert.deepEqual(keys(real.members[1]), ["loaded", "host_down"], "a game holds this Host's card only, and glimmer is in no Group, so a partner loaded means nothing for it");
  assert.deepEqual(keys(real.members[2]), ["plan_over_pace"]);
});

test("a switch shows the scenario's state, else the real one; the Group partner that really is loaded is fixed on", () => {
  const html = (state) => whatIfHTML(state, real.members[0], real, real, "auto");
  const on = (h, key) => new RegExp(`data-whatif="${key}"[^>]*checked`).test(h);
  const real_ = html(emptyWhatIf());
  assert.ok(on(real_, "loaded") && !on(real_, "host_down") && !on(real_, "card_taken"), "inkling is loaded for real");
  assert.match(real_, /data-whatif="group_partner_loaded"[^>]*checked disabled/);
  assert.match(real_, /data-whatif-reset data-pool="auto" data-member="inkling" disabled/, "nothing to reset");
  const gamed = html(setSwitch(emptyWhatIf(), "inkling", "card_taken", true, real));
  assert.ok(!on(gamed, "loaded") && on(gamed, "card_taken"), "the game took the card from inkling");
  assert.doesNotMatch(gamed, /data-whatif-reset [^>]*disabled/);
  assert.equal(whatIfHTML(emptyWhatIf(), { member: "x", kind: "alias", host: "dev", checks: [] }, real, real, "auto").includes("group_partner_loaded"), false);
});

test("a loaded member of a Pool that goes by its order counts as loaded, though its check only passes", () => {
  const m = (verdict) => ({ member: "qwen4", checks: [{ id: "loaded", verdict }] });
  assert.equal(realLoaded(m("pass")), true);
  assert.equal(realLoaded(m("prefer")), true);
  assert.equal(realLoaded(m("info")), false);
});

test("a dot goes on each member whose state differs from the real one, and on none while the scenario sets nothing or only what is real", () => {
  assert.equal(changedMembers(emptyWhatIf(), real, real).size, 0);
  assert.equal(changedMembers(setSwitch(emptyWhatIf(), "inkling", "loaded", true, real), real, real).size, 0, "loaded is what it really is");
  assert.deepEqual([...changedMembers(setSwitch(emptyWhatIf(), "inkling", "loaded", false, real), real, real)], ["inkling"]);
  assert.deepEqual([...changedMembers(setSwitch(emptyWhatIf(), "glimmer", "loaded", true, real), real, real)], ["glimmer"]);
  assert.deepEqual([...changedMembers(setSwitch(emptyWhatIf(), "max:claude-sonnet-5-5", "plan_over_pace", true, real), real, real)], ["max:claude-sonnet-5-5"]);
  assert.deepEqual([...changedMembers(setSwitch(emptyWhatIf(), "inkling", "card_taken", true, real), real, real)], ["inkling"], "the game is on this Host only");
  assert.deepEqual([...changedMembers(setSwitch(emptyWhatIf(), "inkling", "loaded", false, real), real, undefined)], ["inkling"], "without the real reply a loaded override counts as a change");
});

test("a Pool's graph with a what-if carries the switches in its popovers, a dot, and the way back to the real state", () => {
  const pool = { name: "auto", members: [{ alias: "inkling" }, { alias: "glimmer" }, { alias: "max:claude-sonnet-5-5" }] };
  const state = setSwitch(emptyWhatIf(), "inkling", "card_taken", true, real);
  const html = graphSlotHTML(pool, 0, { reply: real, real }, { layout: "wide", whatIf: state });
  assert.match(html, /class="pg-whatif-note"[^>]*>.*2 states set away from the real one.*data-whatif-reset-all data-pool="auto"/s);
  assert.equal(html.match(/<i class="pg-dot"/g).length, 1);
  assert.match(html, /data-member="inkling"[^>]*data-differs="1"/);
  assert.equal(html.match(/<fieldset class="pg-whatif">/g).length, 3, "every node has its switches");
  const plain = graphSlotHTML(pool, 0, { reply: real }, { layout: "wide" });
  assert.equal(plain.includes("pg-whatif-note") || plain.includes("pg-dot"), false, "no what-if, no note and no dot");
  assert.ok(whatIfNote(emptyWhatIf(), "auto") === "");
});

test("the scenario bar shows the preset pressed, the controls of the scenario, and escapes what it is given", () => {
  const sc = scenarioOf(PRESETS.find((p) => p.id === "long"));
  const pools = [{ roles: [{ harness: "omp", role: "plan" }] }];
  const html = scenarioHTML(sc, { pools, presets: PRESETS, open: false, win: "auto: <b>inkling</b> answers.", peers: "Peers asked just now." });
  assert.match(html, /data-preset="long" aria-pressed="true"/);
  assert.equal(html.match(/aria-pressed="true"/g).length, 1);
  assert.match(html, /data-open="false"/);
  assert.match(html, /<output id="pg-tokens-out"[^>]*>150k tokens<\/output>/);
  assert.match(html, /id="pg-tokens" data-sc="tokens" min="0" max="800" step="1" value="723"/);
  assert.match(html, /data-sc="tools" checked/);
  assert.doesNotMatch(html, /data-sc="images" checked/);
  assert.match(html, /no rule reads it yet/);
  assert.match(html, /auto: &lt;b&gt;inkling&lt;\/b&gt; answers\./);
  assert.match(html, /<select id="pg-role" class="pinput" data-sc="role" disabled>/, "Endpoint asks with no Role");
  assert.match(html, /Ask the peers again now/);
  assert.match(html, /nothing is started, loaded or recorded/);
  const custom = scenarioHTML(change(change(sc, "harness", "omp"), "role", "plan"), { pools, presets: PRESETS, open: true });
  assert.equal(custom.includes('aria-pressed="true"'), false, "a changed scenario is no preset");
  assert.match(custom, /<option value="omp" selected>/);
  assert.match(custom, /<option value="plan" selected>/);
  assert.match(custom, /data-open="true"[\s\S]*aria-expanded="true"/);
});

test("the winner line and the peers' note", () => {
  assert.equal(winnerLine("auto", "inkling answers."), "auto: inkling answers.");
  assert.equal(winnerLine("auto", ""), "");
  assert.equal(peerNote([]), "");
  assert.equal(peerNote([{ peers: [] }]), "");
  assert.equal(peerNote([{ peers: [{ answered: true, age_ms: 0 }] }]), "Peers asked just now.");
  assert.equal(peerNote([{ peers: [{ answered: true, age_ms: 4200 }, { answered: true, age_ms: 9100 }, { answered: false, age_ms: 60000 }] }]), "Peers' state is 9 s old.");
});
