import { test } from "node:test";
import assert from "node:assert/strict";
import { barText, bucketAt, clusterEvents, clusterText, folderNames, headline, layers, mergeProviders, rangeText, shareText, spanText, ticks, users, waitText, waitTop } from "../assets/activitydata.js";
import { drillHTML, folderName, requestRow } from "../assets/requests.js";

const GIB = 1024 ** 3;
const T0 = new Date(2026, 11, 28, 14, 0).getTime() / 1000; // local time, as the page writes it

// A GET /activity reply of four quarters of an hour: omp and exam on two models, a quarter without samples, and one
// where another program had the card.
function reply(over = {}) {
  return {
    from: T0, to: T0 + 3600, step: 900, t: [T0, T0 + 900, T0 + 1800, T0 + 2700],
    sampled: [900, 900, 0, 900], load: [80, 60, null, 50], power_w: [250, 200, null, 180], temp_c: [70, 66, null, 60],
    vram_used: [21 * GIB, 21 * GIB, null, 12 * GIB], vram_total: [24 * GIB, 24 * GIB, null, 24 * GIB],
    held: { "m-big": [20 * GIB, 18 * GIB, 0, 0], "m-small": [0, 2 * GIB, 0, 0] },
    outside: [0, 0, 0, 50],
    sampled_s: 2700, load_s: 1710, outside_s: 450,
    users: [
      { client: "omp", deployment: "m-big", requests: 7, running: 0, load_s: 900, load: [60, 40, 0, 0] },
      { client: "exam", deployment: "m-big", requests: 3, running: 0, load_s: 180, load: [20, 0, 0, 0] },
      { client: "omp", deployment: "m-small", requests: 2, running: 1, load_s: 180, load: [0, 20, 0, 0] },
    ],
    models: [], providers: [], trend_step: 3600, trend_t: [T0],
    ...over,
  };
}
const aliasOf = (name) => ({ "m-big": "big", "m-small": "small" }[name] ?? name);

test("users adds a Client's models up, ranks what no request explains among them, and shares add up", () => {
  const list = users(reply());
  assert.deepEqual(list.map((u) => [u.name, u.work, u.requests, u.running]), [["omp", 1080, 9, 1], ["Outside Vesta", 450, null, 0], ["exam", 180, 3, 0]]);
  assert.ok(Math.abs(list.reduce((s, u) => s + u.share, 0) - 1) < 1e-9);
  const [peer] = users(reply({ outside_s: 0, users: [{ client: "peer-vicuna/omp", deployment: "m-big", requests: 1, running: 0, load_s: 9, load: [1, 0, 0, 0] }] }));
  assert.deepEqual([peer.name, peer.via, peer.client], ["omp", "vicuna", "peer-vicuna/omp"]);
});

test("users of a picked range counts its bars only, and does not claim to know its requests", () => {
  const list = users(reply(), { from: T0, to: T0 + 900 });
  assert.deepEqual(list.map((u) => [u.name, u.work, u.requests, u.deployments]), [["omp", 540, null, ["m-big"]], ["exam", 180, null, ["m-big"]]], "omp's m-small did nothing then");
  const young = users(reply({ sampled: [60, 0, 0, 0] }), { from: T0, to: T0 + 900 });
  assert.equal(young[0].work, 36, "a bar still filling up counts the time it has samples for");
  assert.deepEqual(users(reply(), { from: T0 + 2700, to: T0 + 3600 }).map((u) => u.name), ["Outside Vesta"]);
});

test("a share is never rounded into nothing or into everything", () => {
  assert.equal(shareText(0.002), "<1%");
  assert.equal(shareText(0.998), ">99%");
  assert.equal(shareText(1), "100%");
  assert.equal(shareText(0), "0%");
  assert.equal(shareText(0.424), "42%");
});

test("the headline says how much, who for, what came from elsewhere and what is missing", () => {
  assert.equal(headline(reply(), T0 + 3600), "At work 63% of the time: 29 min of 45 min. omp asked for 63% of that. 26% of that came from outside Vesta.");
  assert.match(headline(reply({ outside_s: 5000 }), T0 + 3600), /\. 80% of that came from outside Vesta\. omp asked for 17% of that\.$/, "the larger part first");
  const idle = reply({ load_s: 0, outside_s: 0, users: [], sampled_s: 3600 });
  assert.equal(headline(idle, T0 + 3600), "Idle for the 1 h measured.");
  const off = reply({ to: T0 + 7200, sampled_s: 3600 });
  assert.match(headline(off, T0 + 7200), /No samples for 1 h\.$/);
  assert.doesNotMatch(headline(off, T0 + 3700), /No samples/, "the future is not missing");
  assert.equal(headline(reply({ sampled_s: 0 }), T0), "");
});

test("the load's layers add up to the bar, keep a gap a gap, and put what is isolated whole at the bottom", () => {
  const d = reply();
  const all = layers(d, "load", aliasOf);
  assert.deepEqual(all.map((l) => [l.alias, Boolean(l.outside), l.dim]), [["big", false, false], ["small", false, false], ["", true, false]]);
  d.load.forEach((v, i) => {
    if (v == null) assert.ok(all.every((l) => l.vals[i] === null));
    else assert.equal(all.reduce((s, l) => s + l.vals[i], 0), v);
  });
  const omp = layers(d, "load", aliasOf, { client: "omp" });
  assert.deepEqual(omp.map((l) => [l.alias, l.dim, l.vals[0]]), [["big", false, 60], ["small", false, 0], ["big", true, 20], ["", true, 0]]);
  const small = layers(d, "load", aliasOf, { client: "exam", model: "big" });
  assert.deepEqual([small[0].alias, small[0].dim, small[0].vals], ["big", false, [20, 0, null, 0]]);
});

test("the memory's layers are each model's share and what is held outside, in GiB; power is one plain layer", () => {
  const vram = layers(reply(), "vram", aliasOf);
  assert.deepEqual(vram.map((l) => [l.alias, l.vals]), [["big", [20, 18, null, 0]], ["small", [0, 2, null, 0]], ["", [1, 1, null, 12]]]);
  assert.deepEqual(layers(reply(), "power", aliasOf).map((l) => [l.plain, l.vals]), [[true, [250, 200, null, 180]]]);
});

test("barText says a bar in words, and that a bar without samples has none", () => {
  assert.equal(barText(reply(), 0), "28 Dec, 14:00 to 14:15: load 80% (omp 75%, exam 25%), 250 W, 70 °C, 21.0 GiB held");
  assert.equal(barText(reply(), 2), "28 Dec, 14:30 to 14:45: no samples");
});

test("spans, waits and ranges read as a person says them", () => {
  assert.deepEqual([45, 900, 5400, 86400, 183600].map(spanText), ["45 s", "15 min", "1 h 30 min", "24 h", "2 d 3 h"]);
  assert.deepEqual([0.42, 6.24, 9.97, 24.4, 59.7, 96, 3600].map(waitText), ["0.42 s", "6.2 s", "10 s", "24 s", "1 min", "1 min 36 s", "1 h"]);
  assert.equal(rangeText(T0, T0 + 900), "28 Dec, 14:00 to 14:15");
  assert.equal(rangeText(T0 + 9 * 3600, T0 + 11 * 3600), "28 Dec, 23:00 to 29 Dec, 01:00");
  assert.equal(rangeText(T0, T0 + 10), "28 Dec, 14:00:00 to 14:00:10");
});

test("bucketAt finds the bucket of a time, and none outside", () => {
  const starts = [100, 160, 220];
  assert.deepEqual([99, 100, 159.9, 160, 279, 280].map((t) => bucketAt(starts, 60, t)), [-1, 0, 0, 1, 2, -1]);
  assert.equal(bucketAt([], 60, 100), -1);
});

test("ticks are few and round, on the clock's steps for a wait", () => {
  assert.deepEqual(ticks(128), [0, 50, 100]);
  assert.deepEqual(ticks(24.9), [0, 10, 20]);
  assert.deepEqual(ticks(0), [0]);
  assert.deepEqual(ticks(200, 4, [1, 15, 30, 60, 120]), [0, 60, 120, 180]);
});

test("one bucket's long waits do not flatten the others, but every median stays on the chart", () => {
  const calm = Array.from({ length: 20 }, () => ({ mid: 1, high: 4 }));
  assert.ok(waitTop([...calm, { mid: 3, high: 300 }]) < 6);
  assert.ok(waitTop([...calm, { mid: 200, high: 300 }]) >= 200);
  assert.equal(waitTop([]), 1);
});

test("events closer than a finger become one marker, named by the gravest, and no two markers overlap", () => {
  const g = (t, kind, n = 1) => ({ t, t0: t, t1: t, kind, n, events: [{ id: t, t, kind, deployment: "big", cause: "cli" }] });
  const groups = [g(0, "requested"), g(5, "stopped"), g(20, "ready"), g(200, "ready"), g(230, "failed", 36)];
  const got = clusterEvents(groups, (t) => t, 44);
  assert.deepEqual(got.map((c) => [c.n, c.top]), [[3, "stopped"], [37, "failed"]]);
  for (let i = 1; i < got.length; i++) assert.ok(got[i].x - got[i - 1].x >= 44);
  assert.match(clusterText(got[1], "24h"), /^37 events, /);
  assert.match(clusterText(clusterEvents([g(T0, "ready")], (t) => t, 44)[0], "24h"), /^Ready 28 Dec, 14:00: big, cli$/);
});

test("Provider models of several Hosts add up, and a median is the busier Host's, not a sum", () => {
  const p = (recipe, calls, ttft) => ({ recipe, calls, failed: 1, ttft, tokens_in: 10, tokens_out: 1 });
  const got = mergeProviders([["a", [p("max:x", 2, 9), p("y/z", 5, 1)]], ["b", [p("max:x", 8, 3)]]]);
  assert.deepEqual(got.map((g) => [g.recipe, g.calls, g.failed, g.ttft, g.tokens_in, g.hosts]), [["max:x", 10, 2, 3, 20, ["a", "b"]], ["y/z", 5, 1, 1, 10, ["a"]]]);
});

test("the table's line says what it lists, escaped, and when it is not all of it", () => {
  const d = { title: "28 Dec · <b>", rows: [1, 2], more: false, loading: false, error: "" };
  assert.match(drillHTML(d), /28 Dec · &lt;b&gt;<\/b> <span class="num">2 requests</);
  assert.match(drillHTML({ ...d, more: true }), /the newest 2 requests/);
  assert.match(drillHTML({ ...d, rows: [], error: "gone" }), /Could not read them: gone/);
});

const A = "/home/me/src/atlas";
const use = (cwd, deployment, load_s, load, requests = 1) => ({ client: "omp", cwd, deployment, requests, running: 0, load_s, load });
// omp from two folders and one not known, exam beside it.
const placed = (over = {}) => reply({
  outside_s: 0, outside: [0, 0, 0, 0],
  users: [use(A, "m-big", 900, [60, 40, 0, 0], 5), use(A, "m-small", 90, [0, 10, 0, 0], 2), use("/home/me/w/atlas/login", "m-big", 180, [20, 0, 0, 0], 4), use("", "m-big", 30, [0, 3.3, 0, 0], 3),
    { client: "exam", deployment: "m-big", requests: 1, running: 0, load_s: 300, load: [0, 0, 0, 33.3] }],
  folders: [{ client: "omp", cwd: A, sessions: 3 }, { client: "omp", cwd: "/home/me/w/atlas/login", sessions: 1 }],
  ...over,
});

test("a Client's folders are its own load split again, with what is not known named so", () => {
  const [omp, exam] = users(placed());
  assert.deepEqual(omp.folders.map((f) => [f.name, f.cwd, f.work, f.requests, f.sessions]), [
    ["~/src/atlas", A, 990, 7, 3], ["…/atlas/login", "/home/me/w/atlas/login", 180, 4, 1], ["folder not known", "", 30, 3, null]]);
  assert.ok(Math.abs(omp.folders.reduce((s, f) => s + f.share, 0) - omp.share) < 1e-9, "shares of the same whole");
  assert.deepEqual(exam.folders, [], "a Harness that says nothing stays named by its Client");
  assert.deepEqual(users(reply())[0].folders, [], "as does every Client of a Host on an older vesta");
  const [then] = users(placed(), { from: T0, to: T0 + 900 });
  assert.deepEqual(then.folders.map((f) => [f.name, f.work, f.requests, f.sessions]), [["~/src/atlas", 540, null, null], ["…/atlas/login", 180, null, null]]);
});

test("the headline names the folder most of the first Client's load came from, when one did", () => {
  assert.match(headline(placed(), T0 + 3600), /omp asked for 80% of that, mostly from ~\/src\/atlas\./);
  assert.match(headline(placed({ users: [use(A, "m-big", 900, [60, 40, 0, 0])] }), T0 + 3600), /omp asked for nearly all of that, all from ~\/src\/atlas\./);
  assert.match(headline(placed({ users: [use(A, "m-big", 400, [60, 0, 0, 0]), use("", "m-big", 500, [60, 0, 0, 0])] }), T0 + 3600), /omp asked for nearly all of that\./, "not a smaller part");
});

test("a folder alone brings its load to the bottom whole and fades the rest of its Client", () => {
  const at = (cwd) => layers(placed(), "load", aliasOf, { client: "omp", cwd }).map((l) => [l.alias, l.dim, l.vals[0], l.vals[1]]);
  assert.deepEqual(at(A), [["big", false, 60, 40], ["small", false, 0, 10], ["big", true, 20, 3.3]]);
  assert.deepEqual(at("")[0], ["big", false, 0, 3.3]);
  assert.deepEqual(at(null)[0], ["big", false, 80, 43.3], "null is any folder");
});

test("a folder's name is short, and whole where two would read the same", () => {
  assert.deepEqual(["/home/me/src/atlas", "/Users/me", "/root/x", "/home/me/w/atlas/login", "/srv/app", "/srv/a/b/c", "/homework/a", ""].map(folderName),
    ["~/src/atlas", "~", "~/x", "…/atlas/login", "/srv/app", "…/b/c", "/homework/a", "folder not known"]);
  const names = folderNames(["/home/me/w/atlas/login", "/home/me/old/atlas/login", "/home/me/src"]);
  assert.deepEqual([...names.values()], ["/home/me/w/atlas/login", "/home/me/old/atlas/login", "~/src"]);
});

test("a request's row says the folder it came from, escaped, and nothing when it is not known", () => {
  const r = { id: 1, at: "2026-12-28T14:00:00Z", client: "omp", deployment: "m", recipe: "c/m", api: "chat", status: 200, outcome: "ok", prompt_tokens: 1, cached_tokens: 0, output_tokens: 1 };
  const row = requestRow({ ...r, session: "s-1", cwd: "/home/me/src/<b>" }, new Map(), { key: "h:1", open: true });
  assert.match(row, /<span class="folder" title="\/home\/me\/src\/&lt;b&gt;\nSession s-1">~\/src\/&lt;b&gt;<\/span>/);
  assert.match(row, /<dt>Folder<\/dt><dd class="mono sel">\/home\/me\/src\/&lt;b&gt;<\/dd>.*<dt>Session<\/dt><dd class="mono sel">s-1</);
  assert.doesNotMatch(requestRow({ ...r, session: "", cwd: "" }, new Map(), { key: "h:1", open: true }), /folder|Folder|Session/);
});
