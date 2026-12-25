import { test, beforeEach } from "node:test";
import assert from "node:assert/strict";
import { get, describeFailure, post, ApiError, setUnauthorizedHandler } from "../assets/api.js";

let calls;

function fakeFetch(respond) {
  globalThis.fetch = async (url, init) => {
    calls.push({ url, init });
    return respond(url, init);
  };
}

beforeEach(() => {
  calls = [];
  setUnauthorizedHandler(() => {});
});

test("GET goes to /ui/api without the UI header", async () => {
  fakeFetch(() => new Response(JSON.stringify({ host: "alpaca" }), { status: 200 }));
  const status = await get("/status");
  assert.equal(status.host, "alpaca");
  assert.equal(calls[0].url, "/ui/api/status");
  assert.equal(calls[0].init.headers["X-Vesta-UI"], undefined);
});

test("POST sends the UI header and a JSON body", async () => {
  fakeFetch(() => new Response(null, { status: 204 }));
  await post("/up", { model: "inkling" });
  assert.equal(calls[0].init.method, "POST");
  assert.equal(calls[0].init.headers["X-Vesta-UI"], "1");
  assert.equal(calls[0].init.body, '{"model":"inkling"}');
});

test("a non-2xx reply surfaces the server error message", async () => {
  fakeFetch(() => new Response(JSON.stringify({ error: "claim held" }), { status: 409 }));
  await assert.rejects(post("/up", { model: "inkling" }), (err) =>
    err instanceof ApiError && err.status === 409 && err.message === "claim held");
});

test("a refusal keeps its whole body: what a Pool edit's 409 and 400 carry besides the message", async () => {
  fakeFetch(() => new Response(JSON.stringify({ error: "stale", code: "stale", now: { base: "sha256:bb" }, problems: ["p"] }), { status: 409 }));
  const err = await get("/pools").catch((e) => e);
  assert.equal(err.code, "stale");
  assert.deepEqual(err.body.now, { base: "sha256:bb" });
  assert.deepEqual(err.body.problems, ["p"]);
});

test("401 calls the unauthorized handler and throws", async () => {
  let fired = 0;
  setUnauthorizedHandler(() => fired++);
  fakeFetch(() => new Response(JSON.stringify({ error: "not paired" }), { status: 401 }));
  await assert.rejects(get("/status"), (err) => err.status === 401 && err.message === "not paired");
  assert.equal(fired, 1);
});

test("a network failure becomes an ApiError with status 0", async () => {
  fakeFetch(() => { throw new TypeError("fetch failed"); });
  await assert.rejects(get("/status"), (err) => err.status === 0 && err.message === "Cannot reach vesta");
});

test("describeFailure keeps vesta's own error and names an unreachable one", () => {
  assert.equal(describeFailure(new ApiError(500, "store is locked")), "vesta answered: store is locked");
  assert.equal(describeFailure(new ApiError(0, "Cannot reach vesta")), "Cannot reach vesta");
  assert.equal(describeFailure(new TypeError("x")), "Cannot reach vesta");
});
