import { test } from "node:test";
import assert from "node:assert/strict";
import {
  addMember, canSave, checkLine, conflictHTML, diffCounts, diffHTML, diffSummary, draftOf, editBarHTML, editBody, moveMember, orderMode, pickerHTML, poolOf,
  problemNodes, removeMember, rolloutDone, rolloutEntry, rolloutHTML, sameDraft, stepMode, withMinVerdicts, withOrderMode, withStepMode, withUnknown,
} from "../assets/pooledit.js";

const spec = { members: ["glimmer", "inkling", { plan: "max", model: "claude-sonnet-5-5", surplus: true }], strategies: [], min_verdicts: 0, unknown: "", reserve: false };

test("a draft is a copy: changing it never changes the Pool it came from", () => {
  const d = draftOf(spec);
  assert.deepEqual(d, spec);
  d.members[2].surplus = false;
  d.strategies.push("step");
  assert.equal(spec.members[2].surplus, true);
  assert.deepEqual(spec.strategies, []);
  assert.equal(sameDraft(draftOf(spec), draftOf(spec)), true);
  assert.equal(sameDraft(d, draftOf(spec)), false);
});

test("moving, removing and adding keep the rest of the list; a member is never listed twice", () => {
  const d = draftOf(spec);
  assert.deepEqual(moveMember(d, 0, 1).members.slice(0, 2), ["inkling", "glimmer"]);
  assert.equal(moveMember(d, 0, 0), d);
  assert.equal(moveMember(d, 0, 3), d, "past the end is no move");
  assert.equal(moveMember(d, -1, 1), d);
  assert.deepEqual(moveMember(d, 2, 0).members[0], { plan: "max", model: "claude-sonnet-5-5", surplus: true }, "a Provider member keeps what it says (surplus)");
  assert.deepEqual(removeMember(d, 1).members, ["glimmer", spec.members[2]]);
  assert.deepEqual(addMember(d, { alias: "coder-3d" }).members.at(-1), "coder-3d");
  assert.deepEqual(addMember(d, { plan: "max", model: "claude-opus-5-5" }).members.at(-1), { plan: "max", model: "claude-opus-5-5" });
  assert.equal(addMember(d, { alias: "inkling" }), d);
  assert.equal(addMember(d, { plan: "max", model: "claude-sonnet-5-5" }), d);
  assert.equal(d.members.length, 3, "the draft itself is untouched");
});

test("the step Strategy is Off, Shadow or On; Off forgets what only it reads, and other Strategies stay", () => {
  let d = draftOf(spec);
  assert.equal(stepMode(d), "off");
  d = withUnknown(withMinVerdicts(withStepMode(d, "shadow"), "7"), "drop");
  assert.deepEqual([stepMode(d), d.strategies, d.min_verdicts, d.unknown], ["shadow", ["step?"], 7, "drop"]);
  d = withStepMode(d, "on");
  assert.deepEqual([stepMode(d), d.strategies, d.min_verdicts, d.unknown], ["on", ["step"], 7, "drop"], "On keeps the settings");
  assert.equal(stepMode({ ...d, strategies: ["step?", "step"] }), "on", "step wins over step?, as the endpoint reads them");
  d = withStepMode(d, "off");
  assert.deepEqual([stepMode(d), d.strategies, d.min_verdicts, d.unknown], ["off", [], 0, ""]);
  assert.deepEqual(withStepMode({ ...d, strategies: ["other"] }, "on").strategies, ["other", "step"]);
  assert.equal(withMinVerdicts(d, "").min_verdicts, 0);
  assert.equal(withMinVerdicts(d, "-3").min_verdicts, 0);
  assert.equal(withUnknown(d, "keep").unknown, "", "keep is the Cookbook's default, written as nothing");
});

test("which member goes first is the order or the fleet Strategy; it and the step Strategy leave each other alone, and a save sends both", () => {
  let d = draftOf({ ...spec, strategies: ["order"] });
  assert.equal(orderMode(d), "order");
  assert.equal(orderMode(draftOf(spec)), "loaded");
  d = withStepMode(d, "on");
  assert.deepEqual(d.strategies, ["order", "step"], "a change of the step Strategy keeps the order");
  assert.deepEqual(editBody("local-smart", "sha256:aa", moveMember(d, 0, 1)).strategies, ["order", "step"], "and so does moving a member");
  assert.deepEqual(withOrderMode(d, "order").strategies, ["step", "order"], "it is never written twice");
  assert.deepEqual(withOrderMode(d, "loaded").strategies, ["step"]);
  const f = withOrderMode(d, "fleet");
  assert.deepEqual([orderMode(f), f.strategies], ["fleet", ["step", "fleet"]], "the fleet Strategy takes the place of the order one");
  assert.deepEqual(editBody("auto", "sha256:aa", withStepMode(f, "off")).strategies, ["fleet"], "and a save sends it");
  assert.match(editBarHTML(editing({ draft: f })), /data-edit-order="fleet" aria-pressed="true">First loaded in the Fleet/);
  assert.match(editBarHTML(editing({ draft: d })), /data-edit-order="order" aria-pressed="true">First in the list/);
  assert.match(editBarHTML(editing()), /data-edit-order="loaded" aria-pressed="true">The loaded one/);
});

test("the dry run and the save send the whole Pool; a dry run takes the file's uncommitted changes, a save only when told to", () => {
  const d = withStepMode(draftOf(spec), "shadow");
  assert.deepEqual(editBody("auto", "sha256:aa", d, { dry: true }), {
    pool: "auto", base: "sha256:aa", dry: true, include_local_changes: true, members: d.members, strategies: ["step?"], min_verdicts: 0, unknown: "", reserve: false });
  assert.equal(editBody("auto", "sha256:aa", d).include_local_changes, false);
  assert.equal(editBody("auto", "sha256:aa", d, { include: true }).include_local_changes, true);
  assert.equal(editBody("auto", "sha256:aa", d).dry, false);
  assert.deepEqual(poolOf(draftOf(spec)), { members: spec.members, strategies: [] }, "the explain route's Pool leaves out what is the default");
  assert.deepEqual(poolOf({ ...d, min_verdicts: 3, unknown: "drop", reserve: true }), { members: d.members, strategies: ["step?"], min_verdicts: 3, unknown: "drop", reserve: true });
});

test("a problem belongs to the member it names; a mix of Capabilities to the members that do not belong", () => {
  const members = ["inkling", "coder-3d", "flux-dev", { plan: "max", model: "claude-sonnet-5-5" }];
  const mixed = 'pool "gallery" (vesta/pools.json) mixes chat models (inkling, coder-3d) with image models (flux-dev)';
  assert.deepEqual([...problemNodes([mixed], members)], [["flux-dev", mixed]]);
  const tie = 'pool "g" (vesta/pools.json) mixes chat models (inkling) with image models (flux-dev)';
  assert.deepEqual([...problemNodes([tie], members).keys()], ["flux-dev"], "with equal groups the later ones are the odd ones");
  const three = 'pool "g" (vesta/pools.json) mixes chat models (a) with image models (b, c) with transcribe models (d)';
  assert.deepEqual([...problemNodes([three], ["a", "b", "c", "d"]).keys()], ["a", "d"]);
  const bad = 'pool "auto" (vesta/pools.json) member "max:claude-sonnet-5-5" names model "claude-sonnet-5-5", which plan "max" does not pay for';
  assert.deepEqual([...problemNodes([bad], members).keys()], ["max:claude-sonnet-5-5"]);
  assert.equal(problemNodes(['pool "auto" (vesta/pools.json) has no members'], []).size, 0);
  assert.equal(problemNodes(['member "inkling-2" is not an alias'], ["inkling"]).size, 0, "a name is a whole name, not a part of another");
  assert.equal(problemNodes([], members).size, 0);
});

test("a diff is counted, summed up in a line and drawn with its added and removed lines marked", () => {
  const diff = "--- a/vesta/pools.json\n+++ b/vesta/pools.json\n@@ -1,3 +1,3 @@\n {\n-  \"auto\": [\"a\"],\n+  \"auto\": [\"a\", \"<b>\"],\n }\n";
  assert.deepEqual(diffCounts(diff), { added: 1, removed: 1 });
  assert.equal(diffSummary(diff), "1 line changed in vesta/pools.json (+1 −1)");
  assert.equal(diffSummary("+a\n+b\n-c\n"), "2 lines changed in vesta/pools.json (+2 −1)");
  assert.equal(diffSummary(""), "");
  const html = diffHTML(diff);
  assert.match(html, /<span class="pe-dl add">\+  &quot;auto&quot;: \[&quot;a&quot;, &quot;&lt;b&gt;&quot;\],<\/span>/);
  assert.match(html, /<span class="pe-dl del">-/);
  assert.match(html, /<span class="pe-dl meta">@@ -1,3 \+1,3 @@<\/span>/);
  assert.doesNotMatch(html, /<b>/);
});

test("each Host is told where it stands on the commit that was saved", () => {
  const head = "a1b2c3d4e5f6a7b8c9d0a1b2c3d4e5f6a7b8c9d0";
  const ok = (extra = {}) => ({ cookbook_head: head, catalog_error: null, cookbook_pull: null, ...extra });
  assert.deepEqual(rolloutEntry("dev", ok(), null, head), { name: "dev", state: "ok", tone: "ok", text: "dev: a1b2c3d", head });
  const waiting = rolloutEntry("dev-peer", ok({ cookbook_head: "77ee0f1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" }), null, head);
  assert.deepEqual([waiting.state, waiting.text], ["waiting", "dev-peer: waiting, on 77ee0f1"]);
  const pulling = rolloutEntry("dev-peer", ok({ cookbook_head: "77ee0f1", cookbook_pull: { diverged: true, error: "", at: "" } }), null, head);
  assert.match(pulling.text, /waiting, on 77ee0f1; its pull failed: its Cookbook has diverged/);
  const refused = rolloutEntry("dev-peer", ok({ cookbook_head: "77ee0f1", catalog_error: { error: "pool \"auto\" has no members\nmore", heads: [] } }), null, head);
  assert.deepEqual([refused.state, refused.tone, refused.text], ["refused", "bad", 'dev-peer: refuses the new Cookbook: pool "auto" has no members']);
  assert.equal(rolloutEntry("dev-down", null, { code: "unreachable", status: 502 }, head).text, "dev-down: not answering");
  assert.equal(rolloutEntry("dev-old", null, { code: "outdated", status: 502 }, head).text, "dev-old: older vesta, cannot say");
  assert.equal(rolloutEntry("dev-old", null, { status: 404 }, head).state, "outdated");
  assert.equal(rolloutEntry("x", null, { code: "refused", status: 502 }, head).text, "x: key refused");
  assert.equal(rolloutEntry("old", ok({ cookbook_head: "" }), null, head).state, "unknown");
  assert.equal(rolloutEntry("dev", ok({ cookbook_head: "abcdef0123" }), null, "").state, "ok", "a save that changed nothing has no commit to wait for");
  assert.equal(rolloutDone([{ state: "ok" }, { state: "silent" }, { state: "unknown" }]), true);
  assert.equal(rolloutDone([{ state: "ok" }, { state: "waiting" }]), false);
});

test("the strip says what was saved, and a push that failed in the words of the Host that saved", () => {
  const entries = [rolloutEntry("dev", { cookbook_head: "a1b2c3d4" }, null, "a1b2c3d4"), rolloutEntry("a<b", null, { code: "unreachable" }, "a1b2c3d4")];
  assert.match(rolloutHTML({ commit: "a1b2c3d4e5", pushError: "", entries, pending: true }), /Saved: a1b2c3d.*dev: a1b2c3d.*Checking the other Hosts/s);
  const pushed = rolloutHTML({ commit: "a1b2c3d4e5", pushError: "no upstream", entries, pending: false });
  assert.match(pushed, /Saved on this Host \(a1b2c3d\), not pushed: no upstream/);
  assert.doesNotMatch(pushed, /Checking/);
  assert.match(pushed, /data-host="a&lt;b"/);
  assert.match(rolloutHTML({ commit: "", pushError: "", entries: [], pending: false }), /the file already held this Pool/);
  assert.equal(rolloutHTML(null), "");
});

const editing = (over = {}) => ({ pool: "auto", base: "sha256:aa", spec: draftOf(spec), draft: draftOf(spec), candidates: null, picker: false, sheet: false, saving: false,
  check: { state: "idle", problems: [], diff: "", message: "" }, conflict: null, live: "", ...over });

test("the validation line says what the check found; Save is on only for a clean, changed Pool with nothing in the way", () => {
  const changed = (e) => ({ ...e, draft: removeMember(e.draft, 0) });
  assert.equal(checkLine({ state: "idle" }, false).text, "No change yet.");
  assert.equal(checkLine({ state: "checking" }, true).text, "Checking…");
  assert.deepEqual(checkLine({ state: "valid", diff: "-a\n+b\n" }, true), { tone: "ok", glyph: "✓", text: "vesta cookbook check is clean · 1 line changed in vesta/pools.json (+1 −1)" });
  assert.equal(checkLine({ state: "valid", diff: "" }, false).text, "No change yet.");
  assert.deepEqual(checkLine({ state: "invalid", problems: ["one", "two"] }, true), { tone: "bad", glyph: "✕", text: "one · two" });
  assert.equal(canSave(editing()), false, "nothing changed");
  assert.equal(canSave(changed(editing({ check: { state: "valid", problems: [], diff: "-a\n+b" } }))), true);
  assert.equal(canSave(changed(editing({ check: { state: "invalid", problems: ["x"], diff: "" } }))), false);
  assert.equal(canSave(changed(editing({ check: { state: "checking", problems: [], diff: "" } }))), false);
  assert.equal(canSave(changed(editing({ check: { state: "valid", problems: [], diff: "" }, conflict: { code: "stale" } }))), false);
  assert.equal(canSave(changed(editing({ check: { state: "valid", problems: [], diff: "" }, saving: true }))), false);
});

test("the edit bar has the settings of the step Strategy only when it is on, and Save disabled until there is something to save", () => {
  const off = editBarHTML(editing());
  assert.match(off, /data-edit-step="off" aria-pressed="true"/);
  assert.doesNotMatch(off, /data-edit-verdicts|data-edit-unknown/);
  assert.match(off, /data-edit-save disabled>Save/);
  const e = editing({ draft: withUnknown(withMinVerdicts(withStepMode(draftOf(spec), "shadow"), 7), "drop"), check: { state: "valid", problems: [], diff: "-a\n+b\n" } });
  const on = editBarHTML(e, { sentence: "glimmer answers: first that fits on dev-peer.", presets: `<div class="seg"></div>` });
  assert.match(on, /data-edit-step="shadow" aria-pressed="true"/);
  assert.match(on, /data-edit-unknown="drop" aria-pressed="true"/);
  assert.match(on, /data-edit-verdicts value="7"/);
  assert.match(on, /data-edit-save>Save/);
  assert.match(on, /Show the diff/);
  assert.match(on, /<p class="pe-sentence">glimmer answers: first that fits on dev-peer\.<\/p><div class="seg">/);
  assert.match(editBarHTML({ ...e, saving: true }), /data-edit-save disabled>Saving…/);
  assert.match(editBarHTML({ ...e, sheet: true }), /data-sheet="open"[^>]*>.*aria-expanded="true"/s);
  assert.match(editBarHTML(editing({ pool: "a<b>" })), /aria-label="Edit a&lt;b&gt;"/);
});

test("the picker disables what cannot join and says why, and escapes what it was told", () => {
  const html = pickerHTML({
    aliases: [{ alias: "coder-3d", host: "dev", capability: "chat", ctx: 65536, vision: false, can_add: true, why: "" },
      { alias: "flux<dev>", host: "dev-peer", capability: "image", ctx: 0, vision: false, can_add: false, why: "serves image models; auto (inkling) serves chat" }],
    models: [{ plan: "max", model: "claude-opus-5-5", holders: ["omp", "claude-code"], can_add: true, why: "" }, { plan: "pay", model: "glm", holders: [], can_add: false, why: "names plan \"pay\"" }],
  });
  assert.match(html, /<button type="button" class="pe-cand" data-add-alias="coder-3d"><b class="mono">coder-3d<\/b><span class="pe-meta">dev · chat · 66k ctx<\/span><\/button>/);
  assert.match(html, /data-add-alias="flux&lt;dev&gt;" disabled>.*serves image models; auto \(inkling\) serves chat/s);
  assert.match(html, /data-add-plan="max" data-add-model="claude-opus-5-5">.*plan max · held by omp, claude-code/s);
  assert.match(html, /data-add-plan="pay" data-add-model="glm" disabled>/);
  assert.match(pickerHTML(null), /Loading/);
  assert.match(pickerHTML({ error: "boom <b>" }), /Could not list what can join: boom &lt;b&gt;/);
});

test("a refused save leaves a panel: the uncommitted changes to include or leave, or the newer Pool to reload", () => {
  const local = conflictHTML({ code: "local_changes", diff: "-a\n+b\n" }, "auto", "sha256:aa");
  assert.match(local, /data-conflict="local_changes"/);
  assert.match(local, /data-conflict-include>Include them in this commit/);
  assert.match(local, /data-conflict-leave>Leave them, keep editing/);
  assert.match(local, /<span class="pe-dl add">\+b<\/span>/);
  const stale = conflictHTML({ code: "stale", pool: ["inkling", "atlas"], base: "sha256:bb" }, "default", "sha256:aa");
  assert.match(stale, /data-conflict="stale"/);
  assert.match(stale, /default changed since you opened it/);
  assert.match(stale, /It is now: <span class="mono">inkling, atlas<\/span>/, "a Pool of nothing but members comes as its list");
  assert.match(conflictHTML({ code: "stale", pool: { members: ["a", { plan: "max", model: "m" }] } }, "p", ""), /a, max:m/);
  assert.match(stale, /data-conflict-reload>Reload default/);
  assert.equal(conflictHTML(null, "auto", ""), "");
});
