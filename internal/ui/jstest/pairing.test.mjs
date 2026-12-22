import { test } from "node:test";
import assert from "node:assert/strict";
import { cleanName, handoffLink, handoffOf, pairCommand, suggestName } from "../assets/pairing.js";

test("suggestName names a browser after itself and its system", () => {
  assert.equal(suggestName("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0 Safari/537.36"), "chrome-linux");
  assert.equal(suggestName("Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"), "firefox-linux");
  assert.equal(suggestName("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1"), "safari-ios");
  assert.equal(suggestName("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/150.0 Safari/537.36 Edg/150.0"), "edge-mac");
  assert.equal(suggestName("Mozilla/5.0 (Linux; Android 15) AppleWebKit/537.36 Chrome/150.0 Mobile Safari/537.36"), "chrome-android");
  assert.equal(suggestName(""), "browser");
});

test("cleanName keeps what a client name may hold", () => {
  assert.equal(cleanName("Genar's Laptop"), "genar-s-laptop");
  assert.equal(cleanName("  deck  "), "deck");
  assert.equal(cleanName("---"), "browser");
  assert.equal(cleanName(""), "browser");
  assert.equal(cleanName("a".repeat(80)), "a".repeat(64));
  assert.equal(cleanName("a".repeat(63) + " b"), "a".repeat(63), "no dash is left hanging at the cut");
});

test("pairCommand is the command to copy, with a name the Host accepts", () => {
  assert.equal(pairCommand("chrome-linux"), "vesta ui pair chrome-linux");
  assert.equal(pairCommand("My Phone"), "vesta ui pair my-phone");
});

test("handoffOf reads the Host a paired browser is to be handed to, and handoffLink builds the way there", () => {
  assert.equal(handoffOf("#handoff=kelymaster"), "kelymaster");
  assert.equal(handoffOf("#host=a&handoff=b"), "b");
  assert.equal(handoffOf("#code=abc"), "");
  assert.equal(handoffOf(""), "");
  assert.equal(handoffLink("http://100.64.0.1:7700/ui/", "kelymaster"), "http://100.64.0.1:7700/ui/#handoff=kelymaster");
});
