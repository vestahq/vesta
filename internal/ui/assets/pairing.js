// The screen a browser sees when it is not paired: which Host this is, the command that pairs it, a button when the page
// is open on the Host itself, a link per other Host of the Fleet that can hand the browser over (ADR 0023), and, on the
// Host itself, a link and QR code for another device. The exported helpers at the top are pure, for jstest.
import { get, post } from "./api.js";
import { esc } from "./format.js";

const $ = (id) => document.getElementById(id);

// cleanName turns what was typed into a client name: lowercase letters, digits and dashes, 64 at most; "browser" when
// nothing is left.
export function cleanName(text) {
  const s = String(text || "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 64).replace(/-+$/g, "");
  return s || "browser";
}

// suggestName names a browser after itself and its system: chrome-linux, safari-ios. The Host makes it unique.
export function suggestName(ua) {
  const s = String(ua || "").toLowerCase();
  const browser = /edg\//.test(s) ? "edge" : /opr\/|opera/.test(s) ? "opera" : /firefox|fxios/.test(s) ? "firefox"
    : /chrome|crios|chromium/.test(s) ? "chrome" : /safari/.test(s) ? "safari" : "browser";
  const os = /android/.test(s) ? "android" : /iphone|ipad|ipod/.test(s) ? "ios" : /cros/.test(s) ? "chromeos"
    : /mac os|macintosh/.test(s) ? "mac" : /windows/.test(s) ? "windows" : /linux|x11/.test(s) ? "linux" : "";
  return os ? `${browser}-${os}` : browser;
}

// pairCommand is the command that makes a pairing link for a browser named name.
export function pairCommand(name) {
  return `vesta ui pair ${cleanName(name)}`;
}

// handoffOf reads #handoff=<Host>, which another Host's not-paired screen sends a paired browser to: the Host to pair
// this browser with.
export function handoffOf(hash) {
  return new URLSearchParams((hash || "").replace(/^#/, "")).get("handoff") || "";
}

// handoffLink is where the not-paired screen of host sends a browser to be handed over by the peer whose own UI is at
// peerUI.
export function handoffLink(peerUI, host) {
  return `${peerUI}#handoff=${encodeURIComponent(host)}`;
}

let deps = { notify: () => {}, fail: () => {}, paired: () => {} };
let info = null;

// paintPair fills the not-paired screen for this Host: who it is and what can be done about it. The text of the
// first lines shows at once; the rest comes with the Host's answer, which needs no pairing.
export async function paintPair() {
  const typed = $("pair-name");
  const base = typed.dataset.touched ? cleanName(typed.value) : suggestName(navigator.userAgent);
  try {
    const [here, other] = await Promise.all([get(`/pair?name=${encodeURIComponent(base)}`), get("/pair?name=phone")]);
    info = here;
    $("pair-other-name").value = other.suggested;
  } catch {
    $("pair-body").hidden = true;
    return;
  }
  $("pair-host").textContent = info.host;
  $("pair-addr").textContent = info.address;
  if (!typed.dataset.touched) typed.value = info.suggested;
  paintCommand();
  $("pair-local").hidden = !info.local;
  $("pair-term-h").textContent = info.local ? "Or in a terminal on the Host" : `In a terminal on ${info.host}`;
  $("pair-hostname").textContent = info.host;
  const peers = $("pair-peers");
  peers.hidden = info.peers.length === 0;
  $("pair-peer-list").innerHTML = info.peers
    .map((p) => `<a class="btn sm" href="${esc(handoffLink(p.ui, info.host))}">${esc(p.name)} <span aria-hidden="true">↗</span></a>`)
    .join("");
  $("pair-body").hidden = false;
}

function paintCommand() {
  $("pair-cmd").textContent = pairCommand($("pair-name").value);
}

async function pairHere() {
  const btn = $("pair-here");
  btn.disabled = true;
  try {
    const reply = await post("/pair/local", { name: cleanName($("pair-name").value) });
    deps.notify(`Paired as ${reply.name}`);
    await deps.paired();
  } catch (err) {
    deps.fail(`Could not pair this browser: ${err.message}`);
  } finally {
    btn.disabled = false;
  }
}

async function makeLink() {
  const btn = $("pair-make");
  btn.disabled = true;
  try {
    const reply = await post("/pair/link", { name: cleanName($("pair-other-name").value) });
    $("pair-link").innerHTML = `<div class="pair-qr" aria-hidden="false">${reply.qr}</div>
      <div class="pair-urls"><p class="fine">Open it on the other device within 10 minutes; it works once, as ${esc(reply.name)}.</p>
      ${reply.urls.map((u) => `<code class="pair-url">${esc(u)}</code>`).join("")}
      ${reply.loopback_only ? `<p class="fine">This Host listens on loopback only, so no other device reaches these links; add a LAN or Tailscale address to <code>listen</code>.</p>` : ""}</div>`;
    $("pair-link").hidden = false;
  } catch (err) {
    deps.fail(`Could not make a link: ${err.message}`);
  } finally {
    btn.disabled = false;
  }
}

function onClick(event) {
  const t = event.target;
  if (t.closest("#pair-here")) pairHere();
  else if (t.closest("#pair-make")) makeLink();
  else if (t.closest("#pair-copy")) {
    navigator.clipboard?.writeText($("pair-cmd").textContent).then(
      () => deps.notify("Copied"),
      () => deps.fail("Could not copy: select the command and copy it"),
    );
  }
}

// initPairing wires the screen. deps.paired runs after the page paired itself, to load the app; notify and fail show
// messages.
export function initPairing(d) {
  deps = d;
  $("pair-view").addEventListener("click", onClick);
  $("pair-name").addEventListener("input", () => {
    $("pair-name").dataset.touched = "1";
    paintCommand();
  });
}
