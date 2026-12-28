// The Fleet view: every Host's telemetry on one page (Fleet telemetry spec). Each Host is read on its own, through the
// Host serving the page, and painted as its replies arrive: a rail card per Host, the charts of all of them
// (activity.js), and one requests table.
// The exported helpers at the top are pure, for jstest.
import { ApiError, getOn, openStreamOn } from "./api.js";
import { createActivity } from "./activity.js";
import { colorVar } from "./colors.js";
import { clock, esc, gib, num, unixSec } from "./format.js";
import { STALE_SECONDS, createHold, needsLoad } from "./liveness.js";
import { chipOf } from "./models.js";
import { barHTML, barParts, memoryOf } from "./memory.js";
import { drillHTML, markPoolColumn, requestRow } from "./requests.js";

const $ = (id) => document.getElementById(id);
const TABLE_KEEP = 200; // the newest requests each Host keeps for the table, which GET /requests?limit= gives at most
const TABLE_PAGE = 20; // rows shown, and added by each press of Show more
const SKEW_SECONDS = 2; // a clock further off than this is corrected and named
const LIVE = new Set(["ready", "starting", "drained"]);

// mergeRequests is the newest n requests across Hosts: lists maps a Host name to its newest-first list. Rows keep
// their Host; ties in time go by Host name, then id.
export function mergeRequests(lists, n) {
  const all = [];
  for (const [host, list] of lists) for (const r of list) all.push({ host, r });
  all.sort((a, b) => b.r.t - a.r.t || a.host.localeCompare(b.host) || b.r.id - a.r.id);
  return all.slice(0, n);
}

// usersHTML lists who holds a Host's card memory outside Vesta, largest first, with the rest summed: u is the Host's
// vram_users from GET /status ({others: [{name, bytes, kind}], rest, rest_count}). "" when the Host cannot say.
export function usersHTML(u, label = "VRAM") {
  if (!u?.others?.length) return "";
  const size = (b) => (b >= 1024 ** 3 ? `${gib(b)} GiB` : `${Math.round(b / 1024 ** 2)} MiB`);
  const rows = u.others.map((p) => `<li><span class="uname" title="${esc(p.kind)}">${esc(p.name)}</span><span class="num">${size(p.bytes)}</span></li>`);
  if (u.rest_count) rows.push(`<li class="umore"><span class="uname">${u.rest_count} more</span><span class="num">${size(u.rest)}</span></li>`);
  return `<div class="fusers" data-users><p class="fsub">${esc(label)} held outside Vesta</p><ul>${rows.join("")}</ul></div>`;
}

// isProvider reports whether a request is a Provider call a Harness reported: Vesta never saw its tokens flow, so it has
// no decode speed.
const isProvider = (r) => r.api === "provider";

// skewNote says how far a Host's clock is off, or "" within SKEW_SECONDS.
export function skewNote(offset) {
  if (Math.abs(offset) <= SKEW_SECONDS) return "";
  const s = Math.round(Math.abs(offset));
  return `clock ${s} s ${offset > 0 ? "ahead" : "behind"}, corrected`;
}

let deps = { showHost: () => {}, bringTable: () => {} };
let charts = null; // activity.js, made by initFleet
const fv = {
  visible: false,
  paused: false, // the page is hidden: no Host holds a stream
  win: "1h",
  gen: 0, // bumped on every show and window change; replies for an older one are dropped
  self: "",
  hosts: [], // per-Host state, in Fleet order
  filter: { kind: "all", host: "", pool: "" }, // the requests table's filters
  filterSig: "",
  rowsShown: TABLE_PAGE,
  open: new Set(), // the requests opened to their detail, by Host:id
  tick: 0,
  drill: null, // what was picked on the charts, whose requests the table lists instead of the newest
};

function newHost(h, i) {
  return {
    name: h.name, self: h.self, peer: h.self ? "" : h.name, ui: h.ui, index: i, cards: h.cards || [],
    lastSeen: h.last_seen, state: h.status === "ok" ? "loading" : h.status, offset: 0, reply: null, sample: null,
    aliases: new Map(), speeds: new Map(), table: [], es: null, last: 0,
  };
}

const aliasOf = (h, label) => h.aliases.get(label) || label;
const shift = (h, t) => t - h.offset;

// toRequest is a stored request in page time, with its alias.
function toRequest(h, r) {
  return { ...r, t: shift(h, unixSec(r.at)), alias: aliasOf(h, r.deployment) || r.recipe };
}

function applyStatus(h, s) {
  h.reply = s;
  h.aliases = new Map((s.models || []).map((m) => [m.name, m.alias]));
  if (s.sample) {
    h.sample = s.sample;
    charts.sample(h.name, s.sample);
  }
}

// load reads one Host from scratch and opens its stream first, so a row written while the Host is read reaches the page
// either way: the stream's messages wait until the read is shown, and a row in both is kept once (one row per id). A
// browser's own reconnect of the stream continues from the last message's id. A failure marks only that Host.
async function load(h) {
  const gen = fv.gen;
  h.es?.close();
  h.es = null;
  h.state = "loading";
  paint();
  const hold = createHold();
  h.hold = hold;
  const current = () => gen === fv.gen && h.hold === hold;
  if (!fv.paused) {
    hold.start();
    openStream(h, gen, hold); // resumeFleet loads the Host again when the page is shown
  }
  try {
    const { data: status, offset } = await getOn(h.peer, "/status");
    if (!current()) return;
    h.offset = Math.abs(offset) > SKEW_SECONDS ? offset : 0;
    applyStatus(h, status);
    const [table, view] = await Promise.all([
      getOn(h.peer, `/requests?limit=${TABLE_KEEP}`),
      charts.read(h.name).catch((err) => {
        if (err instanceof ApiError && err.status === 401) throw err;
        return { failure: err.message }; // the rest of the Host is shown without its charts
      }),
    ]);
    if (!current()) return;
    h.table = table.data.map((r) => toRequest(h, r));
    h.state = "ok";
    h.last = Date.now();
    h.lastSeen = new Date().toISOString();
    paintCharts(h);
    if (view.failure) charts.fail(h.name, view.failure);
    else charts.show(h.name, view);
    hold.release();
  } catch (err) {
    if (!current()) return;
    h.es?.close();
    h.es = null;
    h.state = err instanceof ApiError && err.code ? err.code : "unreachable";
  }
  paint();
}

function openStream(h, gen, hold) {
  const touch = () => {
    h.last = Date.now();
    h.lastSeen = new Date().toISOString();
  };
  // The stream's messages wait while load reads the Host (see load).
  const held = (fn) => (data) => hold.run(() => fn(data));
  h.es = openStreamOn(h.peer, {
    open: touch,
    ping: () => {
      if (gen === fv.gen) touch();
    },
    state: held((s) => {
      if (gen !== fv.gen) return;
      touch();
      applyStatus(h, { ...h.reply, ...s });
      paintRail();
    }),
    sample: held((s) => {
      if (gen !== fv.gen) return;
      touch();
      h.sample = s;
      charts.sample(h.name, s);
      paintRail();
    }),
    event: held((ev) => {
      if (gen !== fv.gen) return;
      touch();
      charts.event(h.name, ev);
    }),
    request: held((r) => {
      if (gen !== fv.gen || h.table.some((a) => a.id === r.id)) return;
      touch();
      const q = toRequest(h, r);
      h.table = [q, ...h.table].slice(0, TABLE_KEEP);
      if (q.outcome === "ok" && q.decode_tps > 0) h.speeds.set(q.alias, q.decode_tps);
      charts.touch(h.name);
      if (!fv.drill) paintTable();
      paintRail();
    }),
  });
}

// ---- rail ----

function stateText(h) {
  switch (h.state) {
    case "loading":
      return ["info", "Connecting…"];
    case "ok": {
      const sec = Math.round((Date.now() - h.last) / 1000);
      return ["ok", `Live · ${sec} s`];
    }
    case "outdated":
      return ["warn", "Older vesta"];
    case "refused":
      return ["bad", "Key refused"];
    default:
      return ["bad", "No answer"];
  }
}

// downText is what a Host that does not answer says under its name; the state itself ("No answer") is said once, in the
// card's head.
function downText(h) {
  if (h.state === "outdated") return `Update vesta on ${h.name} to show it here.`;
  if (h.state === "refused") return `${h.name} refused ${fv.self}'s key.`;
  return h.lastSeen ? `Last answer ${clock(h.lastSeen)}.` : "Has not answered yet.";
}

// downLine is the same sentence for the Host's chart, which has the room to name the Host.
function downLine(h) {
  if (h.state === "outdated") return `Update vesta on ${h.name} to show it here`;
  if (h.state === "refused") return `${h.name} refused ${fv.self}'s key`;
  return `${h.name} did not answer${h.lastSeen ? `, last answer ${clock(h.lastSeen)}` : ""}`;
}

// liveHTML is the status at the right of a card's head.
function liveHTML(h) {
  const [tone, live] = stateText(h);
  return `<span class="dot ${tone}"></span>${esc(live)}`;
}

// cardBodyHTML is a Host card's text and bar: everything below its head, which paintRail keeps in place.
function cardBodyHTML(h) {
  let body = "";
  if (h.state === "ok" || (h.state === "loading" && h.reply)) {
    const s = h.sample;
    const total = s?.vram_total || 0;
    const used = Math.min(s?.vram_used || 0, total);
    const running = (h.reply?.models || []).filter((m) => LIVE.has(m.state));
    const runs = running.length
      ? running.map((m) => {
        const last = h.speeds.get(m.alias) || charts.lastSpeed(h.name, m.alias);
        return `<div class="frun"><i class="sw" style="background:${colorVar(m.alias)}"></i><b>${esc(m.alias)}</b><span class="fstate">${esc(m.state === "ready" ? "Running" : m.state === "starting" ? "Starting" : "Draining")}</span>${last ? `<span class="fsub num"><b>${num(last, 1)}</b> tok/s, latest answer</span>` : ""}</div>`;
      }).join("")
      : `<p class="fsub">Nothing is running.</p>`;
    const mem = memoryOf(h.reply);
    const parts = barParts(s, mem) || { modelPct: 0, otherPct: 0, lockedPct: 0 };
    body = `<div class="meter-top"><span class="label">${esc(mem.label)}</span><span class="num"><b>${gib(used)}</b> / ${gib(total)} GiB</span></div>
${barHTML(parts, mem, esc(h.name))}${runs}${usersHTML(h.reply?.vram_users, mem.label)}`;
  } else if (h.state !== "loading") {
    body = `<p class="fsub">${esc(downText(h))}</p>`;
  }
  return body;
}

// cardEl makes a Host's card: a head that is the button to show the Host, and a body paintRail rewrites. The head is
// built once, so a click or the keyboard focus on it survives the repaint that happens every second.
function cardEl(h) {
  const card = document.createElement("article");
  card.className = "card fcard";
  card.dataset.fleetHost = h.name;
  const chip = h.cards[0] ? `<span class="chip">${esc(chipOf(h.cards[0]))}</span>` : "";
  const who = h.self ? "This Host" : `via ${esc(fv.self)}`;
  card.innerHTML = `<button class="fhead" type="button" data-host="${esc(h.name)}" aria-label="Show ${esc(h.name)}">` +
    `<span class="fname"><span class="fname-l"><b>${esc(h.name)}</b>${chip}</span><span class="fsub">${who}</span></span>` +
    `<span class="live"></span><svg class="ico fgo" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 4 4 4-4 4"/></svg></button>` +
    `<div class="fbody"></div>`;
  return card;
}

// paintRail brings the rail in line with the Hosts, touching only what changed. The Live seconds change every tick, but
// a Host that stays keeps its card and button.
function paintRail() {
  const rail = $("fleet-rail");
  const cards = new Map([...rail.children].filter((c) => c.dataset.fleetHost).map((c) => [c.dataset.fleetHost, c]));
  let note = rail.querySelector(".cta-note");
  if (!note) {
    note = document.createElement("p");
    note.className = "cta-note";
    note.textContent = "To start or stop models, or free a GPU, show its Host.";
    rail.append(note);
  }
  fv.hosts.forEach((h, i) => {
    let card = cards.get(h.name);
    cards.delete(h.name);
    if (!card) card = cardEl(h);
    if (rail.children[i] !== card) rail.insertBefore(card, rail.children[i] || note);
    const live = liveHTML(h);
    if (card.flive !== live) {
      card.querySelector(".live").innerHTML = live;
      card.flive = live;
    }
    const html = cardBodyHTML(h);
    if (card.fbody !== html) {
      card.querySelector(".fbody").innerHTML = html;
      card.fbody = html;
    }
  });
  for (const stale of cards.values()) stale.remove();
  const live = fv.hosts.filter((h) => h.state === "ok").length;
  const dot = document.querySelector("#live .dot");
  dot.className = `dot ${live === fv.hosts.length ? "ok" : live ? "warn" : "bad"}`;
  $("live-text").textContent = live === fv.hosts.length ? "Live" : `${live} of ${fv.hosts.length} live`;
}

// ---- charts ----

// paintCharts tells the charts how a Host is: its clock, how it calls its memory, its aliases, and, for a Host that does
// not answer, what to say in its place.
function paintCharts(h) {
  const down = h.state !== "ok" && h.state !== "loading";
  let html = "";
  if (down) {
    const own = h.state === "outdated" && h.ui ? `<a class="btn sm" href="${esc(h.ui)}" target="_blank" rel="noopener">Open its own UI ↗</a>` : "";
    const [tone, label] = stateText(h);
    const lead = h.state === "outdated" ? `<b>${esc(label)}</b> · ` : "";
    html = `<span><i class="dot ${tone}"></i>${lead}${esc(downLine(h))}. The charts leave it out.</span>${own}<button class="btn sm" type="button" data-k="retry" data-retry="${esc(h.name)}">Retry</button>`;
  }
  charts.host(h.name, { state: down ? "down" : h.state, offset: h.offset, mem: memoryOf(h.reply), aliases: h.aliases, note: skewNote(h.offset), down: html });
}

// ---- table ----

// rowKind is the filter's kind a request falls under.
const rowKind = (r) => (isProvider(r) ? "provider" : "local");

// filterRows is the merged table's rows through the filters: the Kind, the Host and the Pool ("-" is no Pool).
export function filterRows(rows, f) {
  return rows.filter(({ host, r }) =>
    (f.kind === "all" || rowKind(r) === f.kind) && (!f.host || host === f.host) &&
    (!f.pool || (f.pool === "-" ? !r.pool : r.pool === f.pool)));
}

function paintFilters(all) {
  const hosts = fv.hosts.map((h) => h.name);
  const pools = [...new Set(all.map(({ r }) => r.pool).filter(Boolean))].sort();
  const sig = `${hosts.join("|")}#${pools.join("|")}`;
  if (fv.filterSig !== sig) {
    fv.filterSig = sig;
    $("fr-host").innerHTML = `<option value="">All Hosts</option>${hosts.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`).join("")}`;
    $("fr-pool").innerHTML = `<option value="">Any Pool</option><option value="-">No Pool</option>${pools.map((n) => `<option value="${esc(n)}">${esc(n)}</option>`).join("")}`;
  }
  $("fr-host").value = fv.filter.host;
  $("fr-pool").value = fv.filter.pool;
  for (const b of $("fr-kind").querySelectorAll("button")) b.setAttribute("aria-pressed", String(b.dataset.kind === fv.filter.kind));
}

// tableRows is what the table lists: the requests behind what was picked on the charts, or the newest of every Host.
function tableRows() {
  const lists = new Map(fv.hosts.map((h) => [h.name, !fv.drill && h.state === "ok" ? h.table : []]));
  for (const { host, r } of fv.drill?.rows ?? []) {
    const h = fv.hosts.find((x) => x.name === host);
    if (h) lists.get(host).push(toRequest(h, r));
  }
  return mergeRequests(lists, Infinity);
}

function paintTable() {
  const drill = fv.drill;
  const all = tableRows();
  $("fr-h").textContent = drill ? "Requests behind the charts" : "Recent requests";
  $("fr-drill").hidden = !drill;
  if (drill) $("fr-drill").innerHTML = drillHTML(drill);
  $("fr-filters").hidden = Boolean(drill);
  paintFilters(all);
  const filtered = drill ? all : filterRows(all, fv.filter);
  const rows = filtered.slice(0, fv.rowsShown);
  $("fr-rows").innerHTML = rows
    .map(({ host, r }) => {
      const key = `${host}:${r.id}`;
      return requestRow(r, undefined, { host, time: r.t, model: r.alias, color: colorVar(r.alias), key, open: fv.open.has(key) });
    })
    .join("");
  markPoolColumn($("fr-rows"), rows.map(({ r }) => r));
  const empty = $("fr-empty");
  empty.hidden = rows.length > 0 || Boolean(drill?.loading);
  empty.querySelector(".empty-h").textContent = drill ? "No request ran then" : all.length ? "No request matches" : "No requests yet";
  empty.querySelector(".empty-p").textContent = drill ? "Load without a request came from outside Vesta, or from a request still running." : all.length ? "Loosen the filters above to see the others." : "Requests through any Host of the Fleet appear here as they finish.";
  $("fr-count").textContent = all.length ? (filtered.length === all.length ? `${rows.length} of ${all.length}${drill ? "" : " newest"}` : `${rows.length} of ${filtered.length} matching`) : "";
  const more = $("fr-more");
  more.hidden = filtered.length <= rows.length;
  more.textContent = `Show ${Math.min(TABLE_PAGE, filtered.length - rows.length)} more`;
}

function onTableClick(event) {
  if (event.target.closest("[data-undrill]")) {
    charts.reset();
    return;
  }
  const open = event.target.closest("[data-open]");
  if (open) {
    const key = open.dataset.open;
    if (!fv.open.delete(key)) fv.open.add(key);
    paintTable();
    document.querySelector(`#fr-rows [data-open="${CSS.escape(key)}"]`)?.focus();
    return;
  }
  const kind = event.target.closest("#fr-kind button");
  if (kind) {
    fv.filter.kind = kind.dataset.kind;
    fv.rowsShown = TABLE_PAGE;
    paintTable();
    return;
  }
  if (event.target.closest("#fr-more")) {
    fv.rowsShown += TABLE_PAGE;
    paintTable();
  }
}

function onFilterChange(event) {
  if (event.target.id === "fr-host") fv.filter.host = event.target.value;
  else if (event.target.id === "fr-pool") fv.filter.pool = event.target.value;
  else return;
  fv.rowsShown = TABLE_PAGE;
  paintTable();
}

// ---- view ----

function paint() {
  if (!fv.visible) return;
  paintRail();
  for (const h of fv.hosts) paintCharts(h);
  paintTable();
}

// tick reloads a Host whose stream went quiet (a half-open connection never errors), which opens a new stream; if the
// Host does not answer, load marks it unreachable.
function tick() {
  if (!fv.visible || fv.paused) return;
  for (const h of fv.hosts) {
    if (h.state === "ok" && Date.now() - h.last > STALE_SECONDS * 1000) load(h);
  }
  paintRail();
}

function onClick(event) {
  const retry = event.target.closest("[data-retry]");
  if (retry) {
    const h = fv.hosts.find((x) => x.name === retry.dataset.retry);
    if (h) load(h);
    return;
  }
  const show = event.target.closest("[data-host]");
  if (show) deps.showHost(show.dataset.host);
}

// initFleet wires the view. d.showHost(name) puts a Host on screen.
export function initFleet(d) {
  deps = d;
  $("fleet-rail").addEventListener("click", onClick);
  $("view-fleet").addEventListener("click", onClick);
  charts = createActivity($("act-fleet"), {
    onDrill: (drill) => {
      if (drill?.title !== fv.drill?.title) fv.rowsShown = TABLE_PAGE;
      fv.drill = drill;
      if (fv.visible) paintTable();
    },
    toTable: () => deps.bringTable("fr-h"),
  });
  const table = $("fr-rows").closest(".panel");
  table.addEventListener("click", onTableClick);
  table.addEventListener("change", onFilterChange);
}

// showFleet shows every Host of hosts (GET /hosts) for the window win, loading each on its own.
export function showFleet(hosts, self, win) {
  hideFleet();
  fv.visible = true;
  fv.paused = document.hidden;
  fv.self = self;
  fv.win = win;
  fv.gen++;
  fv.hosts = hosts.map(newHost);
  charts.setHosts(fv.hosts.map((h) => ({ name: h.name, label: h.name, peer: h.peer, chip: h.cards[0] ? chipOf(h.cards[0]) : "" })));
  charts.setWindow(win);
  paint();
  for (const h of fv.hosts) if (h.state === "loading") load(h);
  fv.tick = setInterval(tick, 1000);
}

// fleetHeading is the heading of the first chart, where the keyboard starts and a phone has the window picker.
export const fleetHeading = () => charts.heading();

// restyleFleet draws the charts again after a theme change.
export function restyleFleet() {
  if (fv.visible) charts.restyle();
}

// setFleetWindow puts win on the charts, and asks the Hosts that did not answer again.
export function setFleetWindow(win) {
  if (!fv.visible) return;
  fv.win = win;
  charts.setWindow(win);
  for (const h of fv.hosts) if (h.state === "unreachable") load(h);
}

// pauseFleet closes every Host's stream while the page is hidden: each tab's streams count against the browser's six
// connections per origin.
export function pauseFleet() {
  if (!fv.visible) return;
  fv.paused = true;
  for (const h of fv.hosts) {
    h.es?.close();
    h.es = null;
  }
}

// resumeFleet loads again every Host that was live or still loading when the page was hidden: its new stream starts at
// the newest event, so the history comes from load.
export function resumeFleet() {
  if (!fv.visible || !fv.paused) return;
  fv.paused = false;
  for (const h of fv.hosts) if (needsLoad(h.state, !!h.es)) load(h);
}

// hideFleet closes every stream and drops the charts.
export function hideFleet() {
  fv.visible = false;
  fv.paused = false;
  fv.gen++;
  clearInterval(fv.tick);
  for (const h of fv.hosts) h.es?.close();
  fv.hosts = [];
  charts.clear();
}
