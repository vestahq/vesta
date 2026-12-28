import { test } from "node:test";
import assert from "node:assert/strict";
import { colorToken, colorKey, setAliases } from "../assets/colors.js";
import { mergeRequests, usersHTML, skewNote } from "../assets/fleet.js";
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
