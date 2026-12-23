// Boot, pairing, the live stream, the Host on screen, the view and window selectors, and toasts. This module renders
// nothing itself: sidebar.js, charts.js, requests.js, models.js, hosts.js and fleet.js render what it feeds them.
import { ApiError, describeFailure, get, post, openStream, setHost, setUnauthorizedHandler } from "./api.js";
import { setAliases } from "./colors.js";
import { esc } from "./format.js";
import { isNone, memoryOf, setHostMemory } from "./memory.js";
import { initSidebar, renderState, renderSample, setHostLabel, clearRail, showFleetRail } from "./sidebar.js";
import { initCharts, fetchWindow, applyWindow, failWindow, setModels, addSample, addEvent, addRequest, restyleCharts } from "./charts.js";
import { REQUEST_CAP, initRequests, renderRequests, renderRequestsFailure, prependRequest, setRequestAliases } from "./requests.js";
import { initModels, showModels, hideModels, modelsNav, modelsStateChanged, setModelsHost, setModelsNav, setModelsKept } from "./models.js";
import { hidePools, initPools, poolsNav, setPoolsHost, setPoolsNav, showPools } from "./pools.js";
import { initRoles, showRoles, hideRoles, setRolesHost } from "./roles.js";
import { initExams, showExams, hideExams, setExamsHost } from "./exams.js";
import { FLEET, buildHash, hostNote, messageHTML, openList, pageHead, parseHash, renderHostNote, renderSwitcher, titleOf, unknownHostNote } from "./hosts.js";
import { initFleet, showFleet, hideFleet, pauseFleet, resumeFleet, setFleetWindow, restyleFleet } from "./fleet.js";
import { STALE_SECONDS, createHold, mergeCursor, quietSeconds, resumeFrom, rowsCursor, staleStep } from "./liveness.js";
import { initStart, loadStart, setStartHost, startModels } from "./getstarted.js";
import { initContours } from "./contours.js";
import { handoffOf, initPairing, paintPair } from "./pairing.js";
import { initTheme } from "./theme.js";

const WINDOWS = ["1h", "24h", "7d"];
const WINDOW_KEY = "vesta.window";
// How often the switcher's statuses are refreshed.
const HOSTS_MS = 15000;
const RETRY_MS = 3000; // before a Host whose load failed is loaded again
const requestsPath = `/requests?limit=${REQUEST_CAP}`;

const $ = (id) => document.getElementById(id);
// hold keeps a fresh stream's messages back while the page fetches its data (see createHold).
const hold = createHold();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const app = {
  view: parseHash(location.hash).view,
  win: readWindow(),
  booted: false,
  connected: false,
  lastMessage: 0,
  stream: null,
  openedAt: 0, // when the stream was opened (ms); a reopened stream is judged from here
  reopened: false, // the stream was replaced after a silence and has said nothing since
  parked: false, // the page is hidden: no stream is open, and openLive waits for it to be shown
  cursor: "", // the newest event and request ids the page has ("EVENT.REQUEST"), what a reopened stream continues from
  unsynced: false, // a stream was replaced while it held messages for a fetch not shown yet: its cursor covers rows the page never drew
  loaded: false, // a fetch of the Host's data has been shown, so the cursor says what the page has
  downSince: 0, // when the stream stopped (ms); 0 while it is up
  streamSeq: 0, // counts opened streams; a fetch started for an older one is not shown over a newer stream's rows
  toastTimer: 0,
  toastFrom: null, // the control that had focus when a toast with a button appeared
  self: "", // the Host serving the page
  host: "", // the peer on screen; "" for this Host
  hosts: [], // GET /hosts
  gen: 0, // bumped on every load; replies for an older one are dropped
  winSeq: 0, // counts window reads; a reply for an older one is dropped
  connecting: "", // the Host being loaded, for its "Connecting…" status
  viewLoad: Promise.resolve(), // the Models or Roles view's load for the Host being loaded
  message: "", // why the Host on screen cannot be shown (unreachable, outdated, refused), or ""
  evaluation: false, // the Host on screen is a CPU evaluation Host (GET /status evaluation)
};

function readWindow() {
  try {
    const saved = localStorage.getItem(WINDOW_KEY);
    if (WINDOWS.includes(saved)) return saved;
  } catch {
    // Storage can be blocked (private mode); use the default.
  }
  return "1h";
}

function saveWindow(win) {
  try {
    localStorage.setItem(WINDOW_KEY, win);
  } catch {
    // Not persisted; the selection still applies for this page.
  }
}

const TOAST_MS = 4000;
const TOAST_ACTION_MS = 12000;

// A toast is a visual note. Screen readers hear it from two hidden regions: failures from #toast-alert, which
// interrupts, everything else from #toast-status. The caller says which: notify for news, fail for a failure.

// say puts text in the hidden region id so a screen reader speaks it, again when the text repeats.
function say(id, text) {
  const el = $(id);
  el.textContent = "";
  setTimeout(() => {
    el.textContent = text;
  }, 30);
}

// findAgain returns el, or the control that replaced it when a redraw dropped it from the page.
function findAgain(el) {
  if (!el || el.isConnected) return el;
  if (!el.dataset?.model) return null;
  // The dashboard's cards (#models) or the Models view's detail (#mdetail): whichever is on screen has the control.
  const found = document.querySelectorAll(`:is(#models, #mdetail) button[data-model="${CSS.escape(el.dataset.model)}"]:not(:disabled)`);
  return [...found].find((b) => b.checkVisibility()) ?? null;
}

// hideToast fades the toast. Focus on its button goes back to the control that had it when the toast appeared.
function hideToast() {
  const t = $("toast");
  clearTimeout(app.toastTimer);
  const held = t.contains(document.activeElement);
  t.classList.remove("show");
  if (held) findAgain(app.toastFrom)?.focus({ preventScroll: true });
  app.toastFrom = null;
}

function armToast(ms) {
  clearTimeout(app.toastTimer);
  app.toastTimer = setTimeout(hideToast, ms);
}

// showToast shows message for a few seconds, announced in region (#toast-status or #toast-alert). action, {label, run},
// adds a button that runs run and closes the toast; the toast stays longer, so the button can be reached, and the button takes focus (Escape dismisses the toast and gives
// focus back) so a keyboard needs no search for it. The toast does not close while its button has focus.
function showToast(region, message, action) {
  const t = $("toast");
  const held = t.contains(document.activeElement);
  if (!held) app.toastFrom = action ? document.activeElement : null;
  t.textContent = message;
  t.classList.toggle("has-action", Boolean(action));
  let btn = null;
  if (action) {
    btn = document.createElement("button");
    btn.type = "button";
    btn.className = "toast-act";
    btn.textContent = action.label;
    btn.addEventListener("click", () => {
      if (btn.getAttribute("aria-disabled") === "true") return;
      btn.setAttribute("aria-disabled", "true");
      action.run();
    });
    t.append(" ", btn);
  }
  t.classList.add("show");
  say(region, message);
  armToast(action ? TOAST_ACTION_MS : TOAST_MS);
  if (btn) btn.focus({ preventScroll: true }); // its focusin stops the countdown
  else if (held) {
    findAgain(app.toastFrom)?.focus({ preventScroll: true });
    app.toastFrom = null;
  }
}

// notify tells the user something happened or is under way (a confirmation, a note); a screen reader hears it politely.
// fail tells the user something went wrong; a screen reader is interrupted. Both take (message, action), see showToast.
function notify(message, action) {
  showToast("toast-status", message, action);
}
function fail(message, action) {
  showToast("toast-alert", message, action);
}

// initToast wires the keys and focus moves of the toast: Escape closes it from its button, and leaving the button
// starts the countdown again, since the countdown stops while the button has focus.
function initToast() {
  const t = $("toast");
  t.addEventListener("keydown", (event) => {
    if (event.key === "Escape") hideToast();
  });
  t.addEventListener("focusout", (event) => {
    if (t.classList.contains("show") && !t.contains(event.relatedTarget)) armToast(TOAST_MS);
  });
  t.addEventListener("focusin", () => clearTimeout(app.toastTimer));
}

// The live status text changes every second ("Live · 7 s"), so it is not a live region. The hidden status below it
// speaks the state only when it changes ("Live", "Reconnecting…", "2 of 3 live").
let liveSaid = "";
function announceLive() {
  const state = $("live-text").textContent.replace(/ · \d+ s$/, "");
  if (state === liveSaid) return;
  liveSaid = state;
  $("live-status").textContent = state;
}

function setLive(kind, text) {
  document.querySelector("#live .dot").className = `dot ${kind}`;
  $("live-text").textContent = text;
}

// showPair shows the pairing page: message is the result (what happened), and what can be done about it (pairing.js)
// appears below it unless a pairing is under way.
function showPair(message, pending = false) {
  $("pair-msg").textContent = message;
  $("pair-body").hidden = true;
  $("pair-view").hidden = false;
  $("app-view").hidden = true;
  if (!pending) paintPair();
}

// handOff asks this Host, which the browser is paired with, to pair it with peer too, and goes to the peer's pairing
// link. It reports why it could not on the pairing page.
async function handOff(peer) {
  showPair(`Pairing this browser with ${peer}…`, true);
  try {
    const reply = await post("/handoff", { host: peer });
    location.assign(reply.url);
  } catch (err) {
    showPair(err instanceof ApiError && err.status === 401
      ? `This browser is not paired with this Host either, so it cannot be handed to ${peer}.`
      : `Could not pair this browser with ${peer}: ${err.message}.`);
  }
}

function showApp() {
  $("pair-view").hidden = true;
  $("app-view").hidden = false;
}

function touch() {
  app.lastMessage = Date.now();
  app.connected = true;
  app.reopened = false;
  app.downSince = 0;
}

function tickLive() {
  if (app.host === FLEET || app.parked) return; // fleet.js keeps each Host's live status; a hidden page has no stream
  const now = Date.now();
  const sec = Math.round((now - app.lastMessage) / 1000);
  if (app.lastMessage && !app.message) {
    const step = staleStep(quietSeconds(now, app.lastMessage, app.openedAt), app.reopened);
    if (step === "reopen") {
      // A half-open connection never errors: replace it, continuing from what the old one delivered.
      app.reopened = true;
      app.downSince = app.lastMessage;
      reopen(app.gen);
      return;
    }
    if (step === "give up" && app.host) {
      stopStream();
      showMessage("unreachable");
      return;
    }
  }
  if (!app.connected) return;
  if (sec > STALE_SECONDS) setLive("warn", "Reconnecting…");
  else setLive("ok", `Live · ${sec} s`);
}

// paintHost names the Host on screen in the rail ("vicuna · via alpaca" for a peer) and redraws the switcher.
function paintHost() {
  const name = app.host || app.self;
  if (app.host === FLEET) {
    $("host").textContent = `Fleet · ${app.hosts.length} Hosts`;
  } else {
    const evaluation = app.evaluation ? `<span class="eval" title="Every card of this Host is its CPU: models run slowly, to try Vesta"> · CPU evaluation</span>` : "";
    $("host").innerHTML = (app.host ? `${esc(app.host)}<span class="via"> · via ${esc(app.self)}</span>` : esc(name)) + evaluation;
  }
  paintTitle();
  renderSwitcher(app.hosts, name, app.connecting);
  paintNote();
}

// paintNote draws the quiet line under the top bar: how to add a Host, or what Models and Roles act on under Fleet.
function paintNote() {
  renderHostNote(app.message ? "" : hostNote(app.hosts, app.host, app.view, app.self));
}

// paintTitle names the view and the Host on screen in the tab's title, so a tab and a history entry say what they show.
function paintTitle() {
  document.title = titleOf(app.view, app.host || app.self);
  const head = pageHead(app.view, app.host, app.self);
  $("page-kicker").textContent = head.kicker;
  $("page-title").textContent = head.title;
  $("pagehead").hidden = Boolean(app.message);
}

// pageHash is the hash that says what is on screen: the Host, the view and, on Models, the selected model and sort, on
// Pools the Pool in focus.
function pageHash() {
  return buildHash(app.host, app.view, app.view === "models" ? modelsNav() : app.view === "pools" ? poolsNav() : undefined);
}

// setHash makes the URL say what is on screen. push adds a history entry, so Back returns to what was on screen
// before; without it the current entry is rewritten. A push that would repeat the current entry is dropped.
function setHash(push = false) {
  const hash = pageHash();
  if (push && hash === location.hash) return;
  (push ? history.pushState : history.replaceState).call(history, null, "", hash || location.pathname);
}

function applyState(state) {
  renderState(state);
  setModels(state.models);
  setRequestAliases(state.models);
  setModelsKept(state.units);
  startModels(state.models);
  modelsStateChanged();
}

// paintRequests fills the Recent requests table, or says why it stays empty when /requests failed: the rest of the
// page still loads.
function paintRequests(requests, error) {
  if (error) {
    renderRequestsFailure(error.message);
    fail(`Could not load recent requests: ${error.message}`);
  } else renderRequests(requests);
}

// paintMemoryWords says "GPU memory" for a unified Host and "VRAM" for any other, in the headings the page prints once.
function paintMemoryWords(mem) {
  setHostMemory(mem);
  paintHostKind(mem);
  const h = $("vram-h");
  h.firstChild.textContent = `${mem.label} over time `;
  $("vram-chart").setAttribute("aria-label", `${mem.label} over time`);
  $("meter-k").textContent = `${mem.label} now`;
}

// paintHostKind shows a Host with no GPU as one: no memory meter, no Free the GPU, no VRAM chart, and a note saying why.
function paintHostKind(mem) {
  const none = isNone(mem);
  for (const id of ["meter-panel", "free-wrap", "vram-panel"]) $(id).hidden = none;
  $("host-kind").hidden = !none;
  $("rail-vram").hidden = none;
}

function applyStatus(status) {
  if (!app.host) app.self = status.host;
  app.evaluation = status.evaluation === true;
  setAliases(status.aliases);
  paintMemoryWords(memoryOf(status));
  paintHost();
  applyState(status);
  if (status.sample) renderSample(status.sample);
}

function stopStream() {
  app.stream?.close();
  app.stream = null;
  app.connected = false;
}

// snapshot reads what the page shows of the Host: its status, the window's series, events and requests, and the Recent
// requests table. The table is the newest rows of the window's requests when the window has enough of them to cover it;
// a window with fewer may leave out older rows that belong in it, so those come from GET /requests. The window and the
// table fail on their own (a toast says so); the status must succeed, and a 401 on anything is thrown.
async function snapshot() {
  const winName = app.win;
  const [status, win] = await Promise.allSettled([get("/status"), fetchWindow(winName)]);
  if (status.status === "rejected") throw status.reason;
  const unauthorized = (r) => r.status === "rejected" && r.reason instanceof ApiError && r.reason.status === 401;
  if (unauthorized(win)) throw win.reason;
  const snap = { status: status.value, winName, win: null, winError: null, requests: null, requestsError: null };
  if (win.status === "fulfilled") snap.win = win.value;
  else snap.winError = win.reason;
  if (snap.win && snap.win.requests.length >= REQUEST_CAP) {
    snap.requests = snap.win.requests;
    return snap;
  }
  try {
    snap.requests = await get(requestsPath);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    snap.requestsError = err;
  }
  return snap;
}

// showSnapshot draws a snapshot and moves the cursor to cover it.
function showSnapshot(snap) {
  app.connecting = "";
  applyStatus(snap.status);
  paintRequests(snap.requests, snap.requestsError);
  if (snap.winName === app.win) {
    if (snap.win) applyWindow(snap.winName, snap.win);
    else {
      failWindow(snap.winName);
      fail(`Could not load ${snap.winName} history: ${snap.winError.message}`);
    }
  }
  app.cursor = mergeCursor(app.cursor, rowsCursor(snap.win?.events ?? [], [...(snap.win?.requests ?? []), ...(snap.requests ?? [])]));
  app.loaded = true;
  app.unsynced = false;
}

// reopen opens the Host's stream again after it stopped. A short outage continues from the cursor: the server sends the
// events and requests written meanwhile, and nothing is fetched. After a long one (or before the first fetch was shown) the
// stream opens at the newest rows and the page reads the Host's data again while the stream's messages wait.
async function reopen(gen) {
  const seq = openLive(gen);
  if (hold.active()) await resync(gen, seq);
}

// resync shows a new snapshot and then the messages the stream held meanwhile, which may repeat rows of the snapshot:
// the page keeps one row per id. A newer stream (seq changed) has its own fetch or its own replay: this one is dropped.
async function resync(gen, seq) {
  try {
    const snap = await snapshot();
    if (gen !== app.gen || seq !== app.streamSeq) return;
    showSnapshot(snap);
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 401)) fail(`Could not resync: ${err.message}`);
  } finally {
    if (gen === app.gen && seq === app.streamSeq) hold.release();
  }
}

// openLive opens the Host's stream and returns its sequence number. When the stream opens at the newest rows, hold is
// active and the caller fetches (loadHost, resync) and releases it. A hidden page opens none: every tab holds one
// connection, a browser allows six per origin on HTTP/1.1, and a few forgotten tabs would starve the one on screen.
// onVisibility closes and reopens it as the page is hidden and shown.
function openLive(gen) {
  stopStream();
  if (hold.active()) app.unsynced = true;
  hold.drop();
  const seq = ++app.streamSeq;
  if (document.hidden) {
    app.parked = true;
    app.downSince ||= Date.now();
    return seq;
  }
  const after = app.loaded ? resumeFrom(app.cursor, app.downSince, Date.now(), app.unsynced) : "";
  if (!after) hold.start();
  setLive("info", "Connecting…");
  app.openedAt = Date.now();
  // Each message is applied once the fetch is shown; its id moves the cursor at once.
  const live = (apply) => (data, id) => {
    touch();
    app.cursor = mergeCursor(app.cursor, id);
    hold.run(() => apply(data));
  };
  app.stream = openStream(
    {
      open: () => {
        touch();
        setLive("ok", "Live · 0 s");
      },
      state: live(applyState),
      sample: live((sample) => {
        renderSample(sample);
        addSample(sample);
      }),
      event: live((ev) => {
        addEvent(ev);
        modelsStateChanged();
      }),
      request: live((req) => {
        prependRequest(req);
        addRequest(req);
      }),
      ping: touch,
      // The page reopens the stream itself, so the cursor decides what it fetches; the browser's own retry would not.
      error: () => {
        stopStream();
        app.downSince ||= Date.now();
        if (app.message) return; // the Host cannot be shown and the panel says why
        setLive("warn", "Reconnecting…");
        recoverStream(gen);
      },
    },
    after,
  );
  return seq;
}

// onVisibility closes the streams when the page is hidden and brings them back when it is shown: the reopened stream
// continues from the cursor, or fetches again after a long absence. Fleet reloads each Host.
function onVisibility() {
  if (!app.booted) return;
  if (document.hidden) {
    if (app.host === FLEET) pauseFleet();
    else if (app.stream) {
      stopStream();
      app.parked = true;
      app.downSince ||= Date.now();
    }
    return;
  }
  if (app.host === FLEET) resumeFleet();
  else if (app.parked) {
    app.parked = false;
    reopen(app.gen);
  }
}

// recoverStream runs when the stream failed (a dropped connection, or a 401 or a 500 on opening it). It retries until
// the stream opens, the page is no longer paired, or another Host is on screen.
async function recoverStream(gen) {
  for (;;) {
    await sleep(3000);
    if (!app.booted || gen !== app.gen || app.message || app.stream) return; // a stream is up again
    try {
      await get("/status"); // 401 here means the page is no longer paired; stop retrying
      if (gen !== app.gen || app.stream) return;
      reopen(gen);
      return;
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) return;
      if (app.host && err instanceof ApiError && err.code && gen === app.gen) {
        stopStream();
        showMessage(err.code); // the peer went away, or was replaced by an older vesta
        return;
      }
    }
  }
}

function onUnauthorized() {
  if (!app.booted) return; // the pairing step and boot report their own errors
  app.booted = false;
  stopStream();
  showPair("This browser is no longer paired.");
}

// refreshWindow reads the window on the picker for the Host on screen. A reply that arrives after another pick or
// another Host's load took over is dropped: it would draw one window's data under another's label.
async function refreshWindow() {
  const win = app.win;
  const seq = ++app.winSeq;
  const gen = app.gen;
  const current = () => seq === app.winSeq && gen === app.gen;
  try {
    const data = await fetchWindow(win);
    if (current()) applyWindow(win, data);
  } catch (err) {
    if (!current()) return;
    failWindow(win);
    fail(`Could not load ${win} history: ${err.message}`);
  }
}

function paintWindow() {
  for (const b of $("win").querySelectorAll("button[data-win]")) {
    b.setAttribute("aria-pressed", String(b.dataset.win === app.win));
  }
}

function onWindowClick(event) {
  const b = event.target.closest("button[data-win]");
  if (!b || b.dataset.win === app.win) return;
  app.win = b.dataset.win;
  saveWindow(app.win);
  paintWindow();
  if (app.host === FLEET) setFleetWindow(app.win);
  else refreshWindow();
}

// The window picker is the top bar's last control, except on a phone, where the bar is one row (the Host switcher and the
// view picker) and the picker sits in the head of the Telemetry card it applies to: the Host's, or the Fleet's.
const phone = typeof matchMedia === "function" ? matchMedia("(max-width: 560px)") : null;

function placeWindowPicker() {
  const win = $("win");
  if (phone?.matches) {
    const title = $(app.host === FLEET ? "fv-h" : "vram-h");
    if (win.previousElementSibling !== title) title.after(win);
  } else if (win.parentElement.id !== "topbar") {
    $("topbar").append(win);
  }
}

// paintView shows the active view; the time window applies to Telemetry only. A Host that cannot be shown shows its
// panel instead.
function paintView() {
  for (const b of $("views").querySelectorAll("button[data-view]")) {
    b.setAttribute("aria-pressed", String(b.dataset.view === app.view));
  }
  const msg = Boolean(app.message);
  const fleet = app.host === FLEET;
  $("view-message").hidden = !msg;
  $("views").hidden = msg;
  $("view-telemetry").hidden = msg || fleet || app.view !== "telemetry";
  $("view-fleet").hidden = !fleet || app.view !== "telemetry";
  $("view-models").hidden = msg || app.view !== "models";
  $("view-pools").hidden = msg || app.view !== "pools";
  $("view-roles").hidden = msg || app.view !== "roles";
  $("view-exams").hidden = msg || app.view !== "exams";
  $("win").hidden = msg || app.view !== "telemetry";
  $("host-rail").hidden = fleet;
  $("fleet-rail").hidden = !fleet;
  showFleetRail(fleet);
  placeWindowPicker();
  paintTitle();
  paintNote();
}

// enterView shows app.view. load is false when a Host load follows, which loads the Models or Roles view itself.
function enterView(load = true) {
  paintView();
  const on = load && !app.message;
  if (app.view === "models") {
    if (on) showModels();
  } else hideModels();
  if (app.view === "pools") {
    if (on) showPools();
  } else hidePools();
  if (app.view === "roles") {
    if (on) showRoles();
  } else hideRoles();
  if (app.view === "exams") {
    if (on) showExams();
  } else hideExams();
}

function onViewClick(event) {
  const b = event.target.closest("button[data-view]");
  if (!b || b.dataset.view === app.view) return;
  app.view = b.dataset.view;
  enterView();
  setHash(true); // after enterView: Models may name its own selection
}

// showMessage shows why the peer on screen cannot be shown (code), or hides the panel ("").
function showMessage(code) {
  app.message = code;
  paintView();
  if (!code) return;
  hideModels();
  hidePools();
  hideRoles();
  hideExams();
  const h = app.hosts.find((x) => x.name === app.host) || { name: app.host };
  $("view-message").innerHTML = messageHTML(h, app.self, code, Date.now());
  $("view-message").querySelector("h2")?.focus();
  setLive(code === "outdated" ? "warn" : "bad", code === "outdated" ? "Older vesta" : "No answer");
}

// loadHost loads the Host on screen from scratch: the rail clears at once, so nothing can act on the Host shown
// before, then status, requests, Models and the time window load and the live stream reconnects.
async function loadHost() {
  const gen = ++app.gen;
  stopStream();
  hideFleet();
  app.lastMessage = 0;
  app.parked = false; // openLive parks again when the page is hidden
  app.reopened = false;
  app.loaded = false;
  app.unsynced = false;
  app.cursor = "";
  app.downSince = 0;
  app.evaluation = false; // until the Host's status says
  if (app.host === FLEET) {
    await loadFleet(gen);
    return;
  }
  setHost(app.host);
  setHostLabel(app.host);
  setModelsHost(app.self, app.host);
  setRolesHost();
  setExamsHost();
  setPoolsHost();
  setStartHost();
  clearRail();
  showMessage("");
  setLive("info", "Connecting…");
  app.connecting = app.host;
  paintHost();
  const seq = openLive(gen); // the stream first: a row written while the fetch runs reaches the page either way
  let snap;
  try {
    snap = await snapshot();
  } catch (err) {
    if (gen !== app.gen) return;
    stopStream();
    hold.drop();
    app.connecting = "";
    paintHost();
    if (app.host && err instanceof ApiError && err.status !== 401) {
      showMessage(err.code || "unreachable");
      return;
    }
    throw err;
  }
  if (gen !== app.gen) return;
  // A newer stream that already showed its own snapshot is not overwritten with this older one.
  if (!app.loaded || seq === app.streamSeq) showSnapshot(snap);
  loadStart().catch(() => {});
  if (app.view === "models") app.viewLoad = showModels();
  if (app.view === "pools") app.viewLoad = showPools();
  if (app.view === "roles") app.viewLoad = showRoles();
  if (app.view === "exams") app.viewLoad = showExams();
  if (seq === app.streamSeq) hold.release();
}

// loadFleet shows every Host together (Fleet telemetry spec). Models stays This Host's.
async function loadFleet(gen) {
  setHost("");
  setHostLabel("");
  setModelsHost(app.self, "");
  setRolesHost();
  setExamsHost();
  setPoolsHost();
  setStartHost();
  showMessage("");
  paintHost();
  const status = await get("/status"); // this Host's: the colour map and its name
  if (gen !== app.gen) return;
  app.self = status.host;
  setAliases(status.aliases);
  paintHost();
  if (app.view === "models") app.viewLoad = showModels();
  if (app.view === "pools") app.viewLoad = showPools();
  if (app.view === "roles") app.viewLoad = showRoles();
  if (app.view === "exams") app.viewLoad = showExams();
  showFleet(app.hosts, app.self, app.win);
}

// switchHost puts name on screen (this Host's own name means this Host).
function switchHost(name) {
  openList(false);
  const peer = name === app.self ? "" : name;
  if (peer === app.host && !app.message) return;
  if (peer === FLEET && app.hosts.length < 2) return;
  app.host = peer;
  setHash(true);
  showHostOnScreen();
}

// showHostOnScreen loads app.host and puts focus on its heading once it is there.
function showHostOnScreen(retrying = false) {
  app.viewLoad = Promise.resolve();
  const load = loadHost();
  const gen = app.gen; // loadHost took a new generation before its first await
  load
    .then(() => app.viewLoad.catch(() => {}))
    .then(() => {
      if (gen === app.gen) focusHeading();
    })
    .catch((err) => {
      if (!retrying) fail(err.message);
      retryLoad(gen, err);
    });
}

// retryLoad tries the Host on screen again in a few seconds after its load failed (a restart answers 503 for a while),
// unless the page was moved on or is no longer paired. Until then the status says the Host does not answer.
function retryLoad(gen, err) {
  if (gen !== app.gen || (err instanceof ApiError && err.status === 401)) return;
  setLive("bad", describeFailure(err));
  setTimeout(() => {
    if (gen === app.gen && app.booted) showHostOnScreen(true);
  }, RETRY_MS);
}

// onNavigate follows the URL when it changes under the page: Back and Forward, or a hash typed into the address bar.
// What the page itself wrote is already on screen and is skipped.
function onNavigate() {
  if (!app.booted || location.hash === pageHash()) return;
  const to = parseHash(location.hash);
  if (to.code) return;
  let host = to.host === app.self ? "" : to.host;
  if (host === FLEET ? app.hosts.length < 2 : host && !app.hosts.some((h) => h.name === host)) {
    notify(unknownHostNote(host, app.self));
    host = "";
  }
  const hostChanged = host !== app.host;
  app.host = host;
  app.view = to.view;
  setModelsNav(to);
  setPoolsNav(to);
  enterView(!hostChanged);
  if (hostChanged) showHostOnScreen();
  setHash(); // the URL names the model and sort the view settled on
}

// focusHeading puts focus on the heading of the view on screen, so after a pick the keyboard and a screen reader
// start at the new Host's content, not at the page. A message panel has focused its own heading already.
function focusHeading() {
  if (app.message) return;
  const target = {
    telemetry: app.host === FLEET ? "fv-h" : "vram-h",
    models: "", // its heading is the selected model's, or the filter when none is picked
    pools: "", // the Pool in focus takes it itself when it loads; else the page's heading
    roles: "roles-h",
    exams: "exams-h",
  }[app.view];
  if (app.view === "pools") return;
  const el = target ? $(target) : $("mdetail").querySelector("h2") || $("mfilter");
  el?.focus();
}

async function pollHosts() {
  if (!app.booted) return;
  try {
    app.hosts = await get("/hosts");
    paintHost();
  } catch {
    // The next poll tries again; the switcher keeps the last statuses.
  }
}

function onHostClick(event) {
  const t = event.target;
  if (t.closest("#hostbtn")) {
    openList(!$("hostsw").classList.contains("open"));
    return;
  }
  const pick = t.closest("[data-host]");
  if (pick) switchHost(pick.dataset.host);
  else if (t.closest("[data-retry]")) loadHost().catch((err) => fail(err.message));
}

async function boot() {
  const wanted = parseHash(location.hash).host;
  const hosts = get("/hosts").then((list) => {
    app.hosts = list;
    app.self = list.find((h) => h.self)?.name || app.self;
    paintHost();
  });
  if (wanted) {
    try {
      await hosts;
    } catch {
      // Handled below: loading this Host reports it.
    }
    const known = wanted === FLEET ? app.hosts.length > 1 : app.hosts.some((h) => h.name === wanted);
    if (wanted !== app.self && known) app.host = wanted;
    else if (wanted !== app.self) notify(unknownHostNote(wanted, app.self));
    setHash();
  } else {
    hosts.catch(() => {});
  }
  try {
    await loadHost();
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) {
      showPair("This browser is not paired.");
      return;
    }
    showApp();
    setLive("bad", describeFailure(err));
    setTimeout(boot, 3000);
    return;
  }
  app.booted = true;
  showApp();
}

async function start() {
  initContours();
  initTheme({ changed: () => { restyleCharts(); restyleFleet(); } });
  initToast();
  initPairing({ notify, fail, paired: boot });
  new MutationObserver(announceLive).observe($("live-text"), { childList: true, characterData: true, subtree: true });
  initSidebar({ notify, fail });
  initCharts();
  initRequests();
  initModels({ notify, fail, showHost: switchHost, navigated: setHash });
  initFleet({ showHost: switchHost });
  initPools({ notify, fail });
  initRoles({ notify, fail });
  initExams({ notify, fail });
  initStart({ notify, fail });
  setUnauthorizedHandler(onUnauthorized);
  paintWindow();
  paintView();
  $("win").addEventListener("click", onWindowClick);
  phone?.addEventListener("change", placeWindowPicker);
  $("views").addEventListener("click", onViewClick);
  $("hostsw").addEventListener("click", onHostClick);
  document.addEventListener("visibilitychange", onVisibility);
  window.addEventListener("popstate", onNavigate);
  window.addEventListener("hashchange", onNavigate);
  $("view-message").addEventListener("click", onHostClick);
  document.addEventListener("click", (event) => {
    if (!event.target.closest("#hostsw")) openList(false);
  });
  document.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || !$("hostsw").classList.contains("open")) return;
    openList(false);
    $("hostbtn").focus();
  });
  setInterval(tickLive, 1000);
  setInterval(pollHosts, HOSTS_MS);

  const handoff = handoffOf(location.hash);
  const { code, ...nav } = parseHash(location.hash);
  setModelsNav(nav);
  setPoolsNav(nav);
  if (code) {
    history.replaceState(null, "", "/ui/");
    showPair("Pairing this browser…", true);
    try {
      const reply = await post("/pair", { code });
      notify(`Paired as ${reply.name}`);
    } catch (err) {
      showPair(`Pairing failed: ${err.message}.`);
      return;
    }
  }
  if (handoff && !code) {
    history.replaceState(null, "", "/ui/");
    await handOff(handoff);
    return;
  }
  await boot();
}

start();
