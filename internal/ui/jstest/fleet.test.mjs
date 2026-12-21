import { test } from "node:test";
import assert from "node:assert/strict";
import { colorToken, colorKey, setAliases } from "../assets/colors.js";
import { isProvider, legendItems, mergeRequests, nearestRow, providerSummary, seriesKey, usersHTML, skewNote, speedColumns } from "../assets/fleet.js";
import { clockOffset } from "../assets/api.js";
import { fleetEntry, statusText } from "../assets/hosts.js";

test("an alias keeps one colour, its place among the sorted aliases, whatever runs", () => {
  const aliases = ["caveling", "inkling", "oculus", "qwen"];
  assert.equal(colorToken("caveling", aliases), "--series-inkling");
  assert.equal(colorToken("qwen", aliases), "--series-4");
  assert.equal(colorToken("coder-3d", aliases), "--series-other", "not an alias of the Cookbook");
  const ten = ["a", "b", "c", "d", "e", "f", "g", "h", "i", "j"];
  assert.equal(colorToken("e", ten), "--series-5");
  assert.equal(colorToken("i", ten), "--series-9");
  assert.equal(colorToken("j", ten), "--series-other", "past the ninth");
  setAliases(["qwen", "inkling", "qwen"]);
  assert.equal(colorKey(), "inkling|qwen");
  assert.equal(colorToken("qwen"), "--series-coder");
});

test("mergeRequests keeps the newest across Hosts, ties by Host then id", () => {
  const lists = new Map([
    ["alpaca", [{ id: 9, t: 300 }, { id: 8, t: 100 }]],
    ["vicuna", [{ id: 9, t: 300 }, { id: 4, t: 200 }]],
  ]);
  const got = mergeRequests(lists, 3).map(({ host, r }) => `${host}:${r.id}`);
  assert.deepEqual(got, ["alpaca:9", "vicuna:9", "vicuna:4"]);
});

test("speedColumns puts each answer in its Host and alias column", () => {
  const pts = [
    { t: 20, host: "b", alias: "qwen", tps: 143, ttft: 4.2 },
    { t: 10, host: "a", alias: "qwen", tps: 171, ttft: 0.1 },
    { t: 15, host: "a", alias: "inkling", tps: 342, ttft: 2.7 },
  ];
  const keys = [seriesKey("a", "inkling"), seriesKey("a", "qwen"), seriesKey("b", "qwen")];
  assert.deepEqual(speedColumns(pts, keys, "tps"), [[10, 15, 20], [null, 342, null], [171, null, null], [null, null, 143]]);
  assert.deepEqual(legendItems(keys).map((i) => i.label), ["inkling", "a · qwen", "b · qwen"]);
});

test("nearestRow snaps within three steps, else nothing", () => {
  const rows = [{ t: 100 }, { t: 160 }, { t: 220 }];
  assert.equal(nearestRow(rows, 170, 60).t, 160);
  assert.equal(nearestRow(rows, 400, 60).t, 220, "three steps away still counts");
  assert.equal(nearestRow(rows, 401, 60), null);
  assert.equal(nearestRow([], 100, 1), null);
});

test("a Host's clock offset comes from its Date header, and is named only past 2 s", () => {
  const sent = Date.parse("2026-12-02T14:20:00.000Z");
  assert.equal(clockOffset("Wed, 02 Dec 2026 14:20:05 GMT", sent, sent + 1000), 5);
  assert.equal(clockOffset(null, sent, sent), 0);
  assert.equal(skewNote(1.5), "");
  assert.equal(skewNote(5), "clock 5 s ahead, corrected");
  assert.equal(skewNote(-3.2), "clock 3 s behind, corrected");
});

test("the Fleet entry counts the Hosts that answer", () => {
  const ok = { name: "a", self: true, status: "ok" };
  const down = { name: "b", status: "unreachable" };
  assert.equal(statusText(fleetEntry([ok, { ...down, status: "ok" }]), "", "a", false), "2 Hosts");
  assert.equal(statusText(fleetEntry([ok, down]), "", "a", false), "1 of 2 answering");
});

test("Provider calls are summed per model, busiest first, with the median TTFT of those that measured it", () => {
  const call = (recipe, host, t, o = {}) => ({ api: "provider", recipe, host, t, outcome: "ok", ttft_ms: 1000, prompt_tokens: 100, output_tokens: 10, ...o });
  const calls = [
    call("max:claude-sonnet-5-5", "a", 1, { ttft_ms: 3000 }), call("max:claude-sonnet-5-5", "b", 2, { ttft_ms: 1000 }),
    call("max:claude-sonnet-5-5", "a", 3, { ttft_ms: 2000 }), call("max:claude-sonnet-5-5", "a", 4, { outcome: "error", ttft_ms: 0 }),
    call("anthropic/claude-opus-5-5", "a", 5),
  ];
  const [sonnet, opus] = providerSummary(calls);
  assert.deepEqual([sonnet.model, sonnet.via, sonnet.plan, sonnet.calls, sonnet.errors, sonnet.ttft], ["claude-sonnet-5-5", "max", true, 4, 1, 2]);
  assert.deepEqual([sonnet.tokensIn, sonnet.tokensOut, sonnet.hosts], [400, 40, ["a", "b"]]);
  assert.deepEqual([opus.model, opus.via, opus.plan, opus.calls, opus.ttft], ["claude-opus-5-5", "anthropic", false, 1, 1]);
  assert.equal(isProvider({ api: "provider" }), true);
  assert.equal(isProvider({ api: "chat" }), false);
});

test("usersHTML lists the processes outside Vesta with the rest summed, and nothing when the Host cannot say", () => {
  const html = usersHTML({
    others: [{ name: "gnome-shell", bytes: 7.4 * 1024 ** 3, kind: "graphics" }, { name: "<b>x</b>", bytes: 200 * 1024 ** 2, kind: "graphics" }],
    rest: 10 * 1024 ** 2, rest_count: 3,
  });
  assert.match(html, /gnome-shell<\/span><span class="num">7\.4 GiB/);
  assert.match(html, /200 MiB/);
  assert.match(html, /3 more/);
  assert.ok(!html.includes("<b>x"), "names are escaped");
  assert.equal(usersHTML(null), "");
  assert.equal(usersHTML({ others: [] }), "");
});
