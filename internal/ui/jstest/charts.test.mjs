import { test } from "node:test";
import assert from "node:assert/strict";
import { claimSpans, groupGap, groupText, keyIndex, markerFor, markerGroups } from "../assets/charts.js";

test("claimSpans pairs claim_started with claim_ended and closes an open claim at now", () => {
  const events = [
    { t: 10, kind: "requested" },
    { t: 20, kind: "claim_started" },
    { t: 30, kind: "claim_ended" },
    { t: 40, kind: "claim_started" },
  ];
  assert.deepEqual(claimSpans(events, 50), [
    { from: 20, to: 30 },
    { from: 40, to: 50 },
  ]);
});

test("markerFor maps failed to a filled triangle and ignores unknown kinds", () => {
  assert.deepEqual(markerFor("failed"), { shape: "triangle", fill: true, color: "danger" });
  assert.equal(markerFor("bogus"), null);
});

test("keyIndex walks the rows: one step, ten, the ends; the latest is where an unset row starts", () => {
  assert.equal(keyIndex("ArrowLeft", null, 5), 3);
  assert.equal(keyIndex("ArrowRight", null, 5), 4);
  assert.equal(keyIndex("ArrowLeft", 0, 5), 0);
  assert.equal(keyIndex("ArrowRight", 2, 5), 3);
  assert.equal(keyIndex("PageUp", 12, 30), 2);
  assert.equal(keyIndex("PageDown", 25, 30), 29);
  assert.equal(keyIndex("Home", 3, 5), 0);
  assert.equal(keyIndex("End", 3, 5), 4);
  assert.equal(keyIndex("a", 3, 5), null);
  assert.equal(keyIndex("ArrowLeft", null, 0), null);
});

test("repeated failures become one group with a count; the starts that failed with them are left out", () => {
  const ev = (id, t, kind, extra = {}) => ({ id, t, kind, deployment: "coder-3d", cause: kind === "failed" ? "oom" : "client:omp", ...extra });
  const events = [ev(1, 100, "ready", { cause: "start" })];
  for (let i = 0; i < 5; i++) events.push(ev(10 + 2 * i, 200 + 13 * i, "requested"), ev(11 + 2 * i, 202 + 13 * i, "failed"));
  events.push(ev(30, 900, "failed"), ev(31, 910, "stopped"));
  const gap = groupGap("1h");
  assert.equal(gap, 30);
  const groups = markerGroups(events, gap);
  assert.deepEqual(groups.map((g) => [g.kind, g.n]), [["ready", 1], ["failed", 5], ["failed", 1], ["stopped", 1]], "five failures are one group; its five starts are gone; a failure far later stands alone");
  const run = groups[1];
  assert.deepEqual([run.t0, run.t1], [202, 254]);
  assert.match(groupText(run, "1h"), /^5 failures, .* to .*: coder-3d, oom$/);
  assert.match(groupText(groups[2], "1h"), /^Failure .*: coder-3d, oom$/);
});

test("two failures are two markers, and the starts between interleaved events do not end a run", () => {
  const ev = (id, t, kind) => ({ id, t, kind, deployment: "", cause: "" });
  assert.deepEqual(markerGroups([ev(1, 10, "failed"), ev(2, 20, "failed")], 30).map((g) => g.n), [1, 1]);
  const run = markerGroups([ev(1, 10, "failed"), ev(2, 15, "ready"), ev(3, 20, "failed"), ev(4, 30, "failed")], 30);
  assert.deepEqual(run.map((g) => [g.kind, g.n]), [["failed", 3], ["ready", 1]]);
  assert.equal(groupGap("24h"), 720);
});
