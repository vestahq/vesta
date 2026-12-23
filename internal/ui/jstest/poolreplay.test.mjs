import { test } from "node:test";
import assert from "node:assert/strict";
import { replayBody, replayKey, shapeText, stripHTML, vsHTML, whyText, thenOf, nowOf } from "../assets/poolreplay.js";

const pool = { name: "auto", recent: [] };
const rec = { at: "2026-12-23T01:52:00Z", request_id: "req_1", client: "omp", member: "inkling", reason: "first", why: "", prompt_tokens: 148000, effort: "high", class: "tool-long", images: null, held: "card/gpu-game" };
const reply = (winner, members = [], reason = "ready") => ({ pool: "auto", needs: { tokens: 1 }, members: winner ? [{ member: winner }, ...members] : members, endpoint: { winner: winner && { member: winner, host: "dev", reason }, order: winner ? [{ member: winner, host: "dev", reason }] : [], error: winner ? null : { status: 503, text: "nothing fits" } } });

test("a replay asks for the recorded shape, images only when recorded", () => {
  assert.deepEqual(replayBody(pool, rec), { model: "auto", shape: { prompt_tokens: 148000, reply_tokens: 1024, images: 0, tools: true, effort: "high" }, client: { harness: "omp" } });
  assert.equal(replayBody(pool, { ...rec, images: 2, class: "" }).shape.images, 2);
  assert.equal(replayBody(pool, { ...rec, images: 2, class: "" }).shape.tools, false);
  assert.equal(replayKey(rec), "2026-12-23T01:52:00Z|req_1");
});

test("Then vs now: same member and reason, a reason that changed with the card, a member that is dropped or gone", () => {
  const then = thenOf(rec);
  assert.equal(whyText(then, nowOf(reply("inkling", [], "first")), reply("inkling")), "Same member, same reason.");
  assert.equal(whyText(then, nowOf(reply("inkling")), reply("inkling")), "The card changed hands: gpu-game held it then, inkling is already loaded now.");
  const dropped = reply("glimmer", [{ member: "inkling", standing: "dropped", dropped_by: "fits", checks: [{ id: "fits", strategy: "fit", verdict: "fail", why: "needs 20 GiB" }] }]);
  assert.equal(whyText(then, nowOf(dropped), dropped), "inkling is dropped now: fit, needs 20 GiB, so glimmer answers.");
  assert.equal(whyText(thenOf({ ...rec, member: "x/old.stem" }), nowOf(reply("inkling")), reply("inkling")), "old.stem is not a member of auto now, so inkling answers.");
  assert.equal(whyText(then, nowOf(reply(null)), reply(null)), "Nothing answers now: nothing fits.");
});

test("the strip marks the replayed request and Then vs now waits for its reply", () => {
  const p = { name: "auto", recent: [rec] };
  assert.match(stripHTML(p, replayKey(rec)), /aria-pressed="true"/);
  assert.match(stripHTML(p, ""), /aria-pressed="false"/);
  assert.equal(stripHTML({ name: "auto", recent: [] }), "");
  assert.match(vsHTML(p, rec, null), /Replaying/);
  assert.match(vsHTML(p, rec, reply("inkling", [], "first")), /data-same="true"/);
  assert.equal(shapeText({ ...rec, images: 1 }), "148k tokens · high effort · tool-long · 1 image");
});
