// The Fleet view: every Host's telemetry on one page (Fleet telemetry spec). Each Host is read on its own, through the
// Host serving the page, and painted as its replies arrive: a rail card per Host, a VRAM chart per Host with one
// crosshair, the speed charts with every Host's answers (colour is the alias, shape the Host), and one requests table.
// The exported helpers at the top are pure, for jstest.
/* global uPlot */
import { ApiError, getOn, openStreamOn } from "./api.js";
import { colorOf, colorVar } from "./colors.js";
import { attachMarkerTip, axes, claimSpans, drawMarkers, drawShape, eventsHTML, failureNote, groupGap, keyIndex, markerGroups, mix, palette, sampleRow, seriesRows, setHTML, setSlider, setText, sliderState, speedSummary, vramReadout, vramSummary } from "./charts.js";
import { WINDOW_SECONDS, clock, compact, esc, gib, num, seconds, stamp, unixSec } from "./format.js";
import { STALE_SECONDS, createHold, needsLoad } from "./liveness.js";
import { chipOf } from "./models.js";
import { barHTML, barParts, isUnified, memoryOf } from "./memory.js";
import { markPoolColumn, providerName, requestRow } from "./requests.js";

const $ = (id) => document.getElementById(id);
const STEP_SECONDS = { "1h": 1, "24h": 60, "7d": 300 }; // GET /series steps
const SHAPES = ["circle", "diamond", "triangle", "square"];
const TABLE_KEEP = 200; // the newest requests each Host keeps for the table, which GET /requests?limit= gives at most
const TABLE_PAGE = 20; // rows shown, and added by each press of Show more
const SKEW_SECONDS = 2; // a clock further off than this is corrected and named
const VRAM_HEIGHT = 170;
const VRAM_IDLE_HEIGHT = 96; // a Host that ran no model in the window has a flat line to show
const SPEED_HEIGHT = 150;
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

// seriesKey names one dot series of the speed charts: an alias on a Host.
export const seriesKey = (host, alias) => `${host}\u0000${alias}`;

// speedColumns builds uPlot columns from answers ({t, host, alias, tps, ttft}): x, then one column per key in keys
// with metric ("tps" or "ttft") where the answer is that key's, else null.
export function speedColumns(points, keys, metric) {
  const sorted = [...points].sort((a, b) => a.t - b.t);
  const cols = [sorted.map((p) => p.t)];
  for (const key of keys) cols.push(sorted.map((p) => (seriesKey(p.host, p.alias) === key ? p[metric] : null)));
  return cols;
}

// legendItems labels each key: the alias alone, or "host · alias" when the alias answered on two Hosts or more.
export function legendItems(keys) {
  const hostsOf = new Map();
  for (const key of keys) {
    const [host, alias] = key.split("\u0000");
    hostsOf.set(alias, (hostsOf.get(alias) || 0) + 1);
  }
  return keys.map((key) => {
    const [host, alias] = key.split("\u0000");
    return { key, host, alias, label: hostsOf.get(alias) > 1 ? `${host} · ${alias}` : alias };
  });
}

// isProvider reports whether a request is a Provider call a Harness reported: Vesta never saw its tokens flow, so it has
// no decode speed.
export const isProvider = (r) => r.api === "provider";

// providerSummary adds up Provider calls (requests, newest last) per model they went to: how many, how many failed, the
// median time to first token of the ones that measured it, the tokens in and out, and the Hosts that reported them.
// Busiest model first.
export function providerSummary(calls) {
  const by = new Map();
  for (const r of calls) {
    const name = r.recipe || r.alias;
    let g = by.get(name);
    if (!g) by.set(name, (g = { name, ...providerName(name), calls: 0, errors: 0, ttfts: [], tokensIn: 0, tokensOut: 0, hosts: new Set(), last: 0 }));
    g.calls++;
    if (r.outcome === "error") g.errors++;
    if (r.ttft_ms > 0 && r.outcome === "ok") g.ttfts.push(r.ttft_ms / 1000);
    g.tokensIn += r.prompt_tokens || 0;
    g.tokensOut += r.output_tokens || 0;
    if (r.host) g.hosts.add(r.host);
    g.last = Math.max(g.last, r.t || 0);
  }
  return [...by.values()].map((g) => {
    const sorted = g.ttfts.toSorted((a, b) => a - b);
    return { ...g, ttft: sorted.length ? sorted[Math.floor((sorted.length - 1) / 2)] : null, hosts: [...g.hosts].sort() };
  }).sort((a, b) => b.calls - a.calls || a.name.localeCompare(b.name));
}

// nearestRow is the row of rows (ascending by t) closest to t, or null when none is within three steps.
export function nearestRow(rows, t, step) {
  let best = null;
  for (const r of rows) {
    if (best === null || Math.abs(r.t - t) < Math.abs(best.t - t)) best = r;
    else if (r.t > t) break;
  }
  return best && Math.abs(best.t - t) <= 3 * step ? best : null;
}

// skewNote says how far a Host's clock is off, or "" within SKEW_SECONDS.
export function skewNote(offset) {
  if (Math.abs(offset) <= SKEW_SECONDS) return "";
  const s = Math.round(Math.abs(offset));
  return `clock ${s} s ${offset > 0 ? "ahead" : "behind"}, corrected`;
}

let deps = { showHost: () => {} };
const fv = {
  visible: false,
  paused: false, // the page is hidden: no Host holds a stream
  win: "1h",
  gen: 0, // bumped on every show and window change; replies for an older one are dropped
  self: "",
  hosts: [], // per-Host state, in Fleet order
  hoverT: null,
  pinT: null,
  tps: null,
  ttft: null,
  speedKey: "",
  showProvider: false, // the TTFT chart draws Provider calls too
  filter: { kind: "all", host: "", pool: "" }, // the requests table's filters
  filterSig: "",
  rowsShown: TABLE_PAGE,
  open: new Set(), // the requests opened to their detail, by Host:id
  tick: 0,
  observer: null,
};

const nowSec = () => Math.floor(Date.now() / 1000);
const windowStart = () => nowSec() - WINDOW_SECONDS[fv.win];

function newHost(h, i) {
  return {
    name: h.name, self: h.self, peer: h.self ? "" : h.name, ui: h.ui, index: i, cards: h.cards || [],
    lastSeen: h.last_seen, state: h.status === "ok" ? "loading" : h.status, offset: 0, reply: null, sample: null,
    aliases: new Map(), rows: [], events: [], answers: [], table: [], es: null, last: 0, chart: null, chartKey: "",
  };
}

const aliasOf = (h, label) => h.aliases.get(label) || label;
const shift = (h, t) => t - h.offset;

// eventOf is a stored event in page time, with what it was about for the tooltips.
function eventOf(h, e) {
  return { id: e.id, t: shift(h, unixSec(e.at)), kind: e.kind, deployment: aliasOf(h, e.deployment) || "", cause: e.cause || "" };
}

// toRequest is a stored request in page time, with its alias.
function toRequest(h, r) {
  return { ...r, t: shift(h, unixSec(r.at)), alias: aliasOf(h, r.deployment) || r.recipe };
}

function applyStatus(h, s) {
  h.reply = s;
  h.aliases = new Map((s.models || []).map((m) => [m.name, m.alias]));
  if (s.sample) h.sample = s.sample;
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
    const [series, events, answers] = await Promise.all(
      [`/series?window=${fv.win}`, `/events?window=${fv.win}`, `/requests?window=${fv.win}`]
        .map((p) => getOn(h.peer, p).then((r) => r.data)),
    );
    // The table is the newest rows of the window's requests when the window has enough to cover it; a window with fewer
    // may leave out older rows that belong in it.
    const table = answers.length >= TABLE_KEEP
      ? answers.toSorted((a, b) => b.id - a.id).slice(0, TABLE_KEEP)
      : (await getOn(h.peer, `/requests?limit=${TABLE_KEEP}`)).data;
    if (!current()) return;
    h.rows = seriesRows(series).map((r) => ({ ...r, t: shift(h, r.t) }));
    h.events = events.map((e) => eventOf(h, e)).sort((a, b) => a.t - b.t || a.id - b.id);
    h.answers = answers.map((r) => toRequest(h, r)).sort((a, b) => a.t - b.t);
    h.table = table.map((r) => toRequest(h, r));
    h.state = "ok";
    h.last = Date.now();
    h.lastSeen = new Date().toISOString();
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
      const row = sampleRow(s);
      row.t = shift(h, row.t);
      if (!h.rows.length || h.rows.at(-1).t < row.t) h.rows.push(row);
      paintRail();
      paintVram(h);
    }),
    event: held((ev) => {
      if (gen !== fv.gen || h.events.some((e) => e.id === ev.id)) return;
      touch();
      h.events.push(eventOf(h, ev));
      paintVram(h);
    }),
    request: held((r) => {
      if (gen !== fv.gen || h.answers.some((a) => a.id === r.id)) return;
      touch();
      const q = toRequest(h, r);
      h.answers.push(q);
      h.table = [q, ...h.table].slice(0, TABLE_KEEP);
      paintSpeed();
      paintTable();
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

// downLine is the same sentence for the Host's VRAM block, which has the room to name the Host.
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
        const last = h.answers.findLast((a) => a.alias === m.alias && a.outcome === "ok" && a.decode_tps > 0);
        return `<div class="frun"><i class="sw" style="background:${colorVar(m.alias)}"></i><b>${esc(m.alias)}</b><span class="fstate">${esc(m.state === "ready" ? "Running" : m.state === "starting" ? "Starting" : "Draining")}</span>${last ? `<span class="fsub num"><b>${num(last.decode_tps, 1)}</b> tok/s, latest answer</span>` : ""}</div>`;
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

// ---- VRAM ----

function rowAliases(h) {
  return [...new Set(h.rows.filter((r) => r.label).map((r) => aliasOf(h, r.label)))].sort();
}

function vramColumns(h, aliases) {
  const cols = [h.rows.map((r) => r.t), h.rows.map((r) => (r.used == null ? null : r.used / 2 ** 30)),
    h.rows.map((r) => (r.total == null ? null : r.total / 2 ** 30))];
  for (const a of aliases) cols.push(h.rows.map((r) => (r.label && aliasOf(h, r.label) === a ? r.dep / 2 ** 30 : null)));
  return cols;
}

function onCursor(u) {
  const left = u.cursor.left;
  fv.hoverT = left == null || left < 0 ? null : u.posToVal(left, "x");
  paintReadouts();
}

// syncSlider puts h's chart slider on the row the shared readout is at (the pinned time or the hovered one, else the
// latest): the keys move it, a sample arriving does not while the chart has focus.
function syncSlider(h) {
  const el = document.querySelector(`[data-fv="${CSS.escape(h.name)}"] .fv-chart`);
  if (!el) return;
  const t = fv.pinT ?? fv.hoverT;
  const row = t == null ? null : nearestRow(h.rows, t, STEP_SECONDS[fv.win]);
  setSlider(el, sliderState(h.rows, fv.win, row ? h.rows.indexOf(row) : h.rows.length - 1, fv.pinT != null));
}

// hostOfChart is the Host whose VRAM chart el is (or holds).
function hostOfChart(el) {
  const box = el.closest?.("[data-fv]");
  return box ? fv.hosts.find((h) => h.name === box.dataset.fv) : undefined;
}

// moveTo puts the crosshair and the readouts of every Host on row i of h, as the mouse would. uPlot picks the time by
// pixel, which is off a row when a pixel spans several, so the time is set after the cursor moved. A pinned chart moves
// its pin with the keys.
function moveTo(h, i) {
  const row = h.rows[i];
  h.chart.setCursor({ left: h.chart.valToPos(row.t, "x"), top: 0 });
  fv.hoverT = row.t;
  if (fv.pinT != null) fv.pinT = row.t;
  paintReadouts();
  syncSlider(h);
}

// onChartKey is a Host's VRAM chart keyboard: left and right (PageUp, PageDown, Home, End) move along its samples,
// Enter or Space pins the readouts to that time, Escape lifts the pin.
function onChartKey(event) {
  if (event.ctrlKey || event.metaKey || event.altKey || !event.target.classList?.contains("fv-chart")) return;
  const h = hostOfChart(event.target);
  if (!h?.chart || !h.rows.length) return;
  const at = fv.pinT ?? fv.hoverT;
  const near = at == null ? null : nearestRow(h.rows, at, STEP_SECONDS[fv.win]);
  const cur = near ? h.rows.indexOf(near) : null;
  if (event.key === "Enter" || event.key === " ") {
    event.preventDefault();
    if (fv.pinT != null) {
      fv.pinT = null;
      paintReadouts();
      syncSlider(h);
      return;
    }
    const i = cur ?? h.rows.length - 1;
    moveTo(h, i);
    fv.pinT = fv.hoverT;
    paintReadouts();
    syncSlider(h);
    return;
  }
  if (event.key === "Escape" && fv.pinT != null) {
    event.preventDefault();
    fv.pinT = null;
    paintReadouts();
    syncSlider(h);
    return;
  }
  const i = keyIndex(event.key, cur, h.rows.length);
  if (i == null) return;
  event.preventDefault();
  moveTo(h, i);
}

// onChartBlur takes the crosshair off the charts when the keyboard leaves one.
function onChartBlur(event) {
  if (!event.target.classList?.contains("fv-chart")) return;
  const h = hostOfChart(event.target);
  h?.chart?.setCursor({ left: -10, top: -10 });
  if (h) syncSlider(h);
}

// onChartFocus brings a chart's slider up to date when the keyboard arrives, since it kept its value while unfocused only
// until the next sample.
function onChartFocus(event) {
  if (!event.target.classList?.contains("fv-chart")) return;
  const h = hostOfChart(event.target);
  if (h) syncSlider(h);
}

// vramHeight is a Host's chart height: short while no model held its card in the window.
const vramHeight = (h) => (h.rows.some((r) => r.label) ? VRAM_HEIGHT : VRAM_IDLE_HEIGHT);

function buildVram(h, aliases, el) {
  const p = palette();
  const total = () => Math.max(...h.rows.map((r) => (r.total || 0) / 2 ** 30), 1);
  return new uPlot({
    width: el.clientWidth || 320,
    height: vramHeight(h),
    legend: { show: false },
    cursor: { drag: { x: false, y: false }, points: { show: false }, sync: { key: "fleet-vram" } },
    scales: { x: { time: true, range: () => [windowStart(), nowSec()] }, y: { range: (u, lo, hi) => [0, Math.max(total(), hi || 0)] } },
    axes: axes(p),
    series: [
      {},
      { label: "used", stroke: p.other, width: 1.5, fill: mix(p.other, 18), points: { show: false } },
      { label: "card", stroke: p.muted, width: 1, dash: [6, 4], points: { show: false } },
      ...aliases.map((a) => ({ label: a, stroke: colorOf(a), width: 1.5, fill: mix(colorOf(a), 32), points: { show: false } })),
    ],
    hooks: {
      ready: [(u) => u.over.addEventListener("click", () => {
        fv.pinT = fv.pinT == null && fv.hoverT != null ? fv.hoverT : null;
        paintReadouts();
      }), (u) => attachMarkerTip(u, () => markerGroups(h.events, groupGap(fv.win)), () => fv.win)],
      drawClear: [(u) => {
        const { ctx, bbox } = u;
        ctx.fillStyle = mix(palette().warn, 14);
        for (const s of claimSpans(h.events, nowSec())) {
          const x0 = u.valToPos(Math.max(s.from, u.scales.x.min), "x", true);
          const x1 = u.valToPos(Math.min(s.to, u.scales.x.max), "x", true);
          if (x1 > x0) ctx.fillRect(x0, bbox.top, x1 - x0, bbox.height);
        }
      }],
      draw: [(u) => {
        const dpr = window.devicePixelRatio || 1;
        const pal = palette();
        const y = u.bbox.top + u.bbox.height - 9 * dpr;
        drawMarkers(u, markerGroups(h.events, groupGap(fv.win)), y, 4 * dpr, pal);
      }],
      setCursor: [onCursor],
    },
  }, vramColumns(h, aliases), el);
}

function blockHTML(h, i) {
  const chip = h.cards[0] ? `<span class="chip">${esc(chipOf(h.cards[0]))}</span>` : "";
  return `<div class="fv-host" data-fv="${esc(h.name)}">
  <div class="fv-h"><b>${esc(h.name)}</b>${chip}<span class="fsub fv-note"></span></div>
  <div class="readout num fv-ro"></div>
  <div class="chart-wrap"><div class="chart fv-chart" role="slider" tabindex="0" aria-label="${esc(h.name)} ${esc(memoryOf(h.reply).label)} over time" aria-valuemin="0" aria-valuemax="0" aria-valuenow="0" aria-valuetext="No samples in this window" aria-describedby="fv-sum-${i} fv-help"></div><div class="chart-state fv-state" hidden></div></div>
  <p class="sr fv-summary" id="fv-sum-${i}"></p>
  <ul class="sr fv-events" aria-label="Events on ${esc(h.name)}"></ul>
  <p class="ev-note fv-fails" hidden></p>
  <div class="fv-down" hidden></div>
</div>`;
}

function paintVram(h) {
  const box = document.querySelector(`[data-fv="${CSS.escape(h.name)}"]`);
  if (!box) return;
  const ok = h.state === "ok";
  box.querySelector(".fv-note").textContent = skewNote(h.offset);
  const down = box.querySelector(".fv-down");
  down.hidden = ok || h.state === "loading";
  if (!down.hidden) {
    const own = h.state === "outdated" && h.ui ? `<a class="btn sm" href="${esc(h.ui)}" target="_blank" rel="noopener">Open its own UI ↗</a>` : "";
    const [tone, label] = stateText(h);
    const lead = h.state === "outdated" ? `<b>${esc(label)}</b> · ` : "";
    down.innerHTML = `<span><i class="dot ${tone}"></i>${lead}${esc(downLine(h))}</span>${own}<button class="btn sm" type="button" data-retry="${esc(h.name)}">Retry</button>`;
  }
  const chartEl = box.querySelector(".fv-chart");
  chartEl.setAttribute("aria-label", `${h.name} ${memoryOf(h.reply).label} over time`);
  box.querySelector(".chart-wrap").hidden = !ok && !h.rows.length;
  box.querySelector(".fv-ro").hidden = !ok;
  setText(box.querySelector(".fv-summary"), vramSummary(h.rows, fv.win, `${h.name} ${memoryOf(h.reply).label} over time`));
  if (document.activeElement !== chartEl) syncSlider(h);
  setHTML(box.querySelector(".fv-events"), eventsHTML(h.events, fv.win));
  const note = failureNote(markerGroups(h.events, groupGap(fv.win)), fv.win);
  const fails = box.querySelector(".fv-fails");
  fails.hidden = !note;
  setText(fails, note);
  // A Host that went down keeps the chart of the rows it had, so it is rebuilt too after a theme change.
  if (!ok && !h.chart) return;
  const state = box.querySelector(".fv-state");
  state.hidden = h.rows.length > 0;
  state.textContent = "No samples in this window.";
  const aliases = rowAliases(h);
  const key = `${aliases.join("|")}#${vramHeight(h)}`;
  if (!h.chart || h.chartKey !== key) {
    h.chart?.destroy();
    h.chart = buildVram(h, aliases, chartEl);
    h.chartKey = key;
  } else {
    h.chart.setData(vramColumns(h, aliases));
  }
  if (!ok) return;
  paintReadouts();
  paintVramLegend();
}

// paintVramLegend names every alias the VRAM charts draw, then other processes.
function paintVramLegend() {
  const aliases = [...new Set(fv.hosts.filter((h) => h.state === "ok").flatMap(rowAliases))].sort();
  $("fv-legend").innerHTML = [...aliases.map((a) => `<span><i class="sw" style="background:${colorVar(a)}"></i>${esc(a)}</span>`),
    `<span><i class="sw" style="background:var(--series-other)"></i>Other processes</span>`].join("");
}

function paintReadouts() {
  const t = fv.pinT ?? fv.hoverT;
  $("fv-when").textContent = t == null ? "Latest" : `${fv.pinT != null ? "Pinned at" : ""} ${stamp(Math.round(t), fv.win)}`.trim();
  $("fv-reset").hidden = fv.pinT == null;
  for (const h of fv.hosts) {
    const el = document.querySelector(`[data-fv="${CSS.escape(h.name)}"] .fv-ro`);
    if (!el || h.state !== "ok") continue;
    const row = t == null ? h.rows.at(-1) : nearestRow(h.rows, t, STEP_SECONDS[fv.win]);
    el.innerHTML = row ? vramReadout(row, memoryOf(h.reply)) : `<div><div class="ro-k">${esc(memoryOf(h.reply).label)}</div><div class="ro-val">—</div></div>`;
  }
}

// ---- speed ----

const PROVIDER_KEY = "Provider"; // the alias the chart gives a Host's Provider calls: no model colour, an open mark

function speedPoints() {
  const since = windowStart();
  const out = [];
  for (const h of fv.hosts) {
    if (h.state !== "ok") continue;
    for (const a of h.answers) {
      if (a.outcome !== "ok" || a.t < since) continue;
      const provider = isProvider(a);
      out.push({ t: a.t, host: h.name, alias: provider ? PROVIDER_KEY : a.alias, provider,
        tps: a.decode_tps > 0 ? a.decode_tps : null, ttft: a.ttft_ms > 0 ? a.ttft_ms / 1000 : null });
    }
  }
  return out;
}

function shapeOf(host) {
  const i = fv.hosts.findIndex((h) => h.name === host);
  return SHAPES[Math.max(0, i) % SHAPES.length];
}

function buildSpeed(el, keys, metric, yScale) {
  const p = palette();
  const items = legendItems(keys);
  return new uPlot({
    width: el.clientWidth || 320,
    height: SPEED_HEIGHT,
    legend: { show: false },
    cursor: { points: { show: false }, sync: { key: "fleet-speed" } },
    scales: { x: { time: true, range: () => [windowStart(), nowSec()] }, y: yScale },
    axes: axes(p),
    series: [{}, ...items.map((it) => ({ label: it.label, stroke: colorOf(it.alias), width: 0, points: { show: false } }))],
    hooks: {
      draw: [(u) => {
        const dpr = window.devicePixelRatio || 1;
        for (let s = 1; s < u.series.length; s++) {
          const it = items[s - 1];
          const open = it.alias === PROVIDER_KEY;
          const colour = open ? p.muted : colorOf(it.alias);
          const m = { shape: shapeOf(it.host), fill: !open };
          const ys = u.data[s];
          for (let i = 0; i < ys.length; i++) {
            if (ys[i] == null) continue;
            drawShape(u.ctx, u.valToPos(u.data[0][i], "x", true), u.valToPos(ys[i], "y", true), (open ? 2.5 : 3) * dpr, m, colour);
          }
        }
      }],
    },
  }, speedColumns(speedPointsCache, keys, metric), el);
}

let speedPointsCache = [];

function shapeSVG(shape) {
  const d = {
    circle: '<circle cx="5" cy="5" r="4" fill="currentColor"/>',
    diamond: '<path d="M5 0.5 9.5 5 5 9.5 0.5 5Z" fill="currentColor"/>',
    triangle: '<path d="M5 0.5 9.5 9.5H0.5Z" fill="currentColor"/>',
    square: '<rect x="1" y="1" width="8" height="8" fill="currentColor"/>',
  }[shape];
  return `<svg viewBox="0 0 10 10" aria-hidden="true">${d}</svg>`;
}

// tileHTML is one Local series' latest answer: the model and, under it, the Host (its shape is the one on the charts),
// then the decode speed as the figure and the time to first token beside it.
function tileHTML(it, last) {
  const tps = last?.tps ? num(last.tps, 1) : "—";
  const ttft = last?.ttft ? `TTFT ${last.ttft.toFixed(2)} s` : "TTFT —";
  return `<div class="tile" title="${esc(`${it.alias} on ${it.host}`)}"><div class="tile-k"><i class="sw round" style="background:${colorVar(it.alias)}"></i><b>${esc(it.alias)}</b></div>` +
    `<div class="tile-h"><span class="tile-shape" style="color:${colorVar(it.alias)}">${shapeSVG(shapeOf(it.host))}</span>${esc(it.host)}</div>` +
    `<div class="tile-v num">${tps}<small>tok/s</small></div><div class="tile-t num">${ttft}</div></div>`;
}

// providerHTML lists the Provider models the Hosts reported calls to. No speed: Vesta never sees the tokens flow.
function providerHTML(list) {
  if (!list.length) return "";
  const rows = list.map((g) => {
    const via = g.plan ? `<span class="chip" title="${esc(`through plan ${g.via}`)}">${esc(g.via)}</span>` : `<span class="fsub">${esc(g.via)}</span>`;
    return `<tr><td class="p-model"><i class="sw round hollow"></i>${esc(g.model)} ${via}</td><td class="r num" data-l="calls">${g.calls}</td>` +
      `<td class="r num${g.errors ? " bad" : " nm"}" data-l="failed">${g.errors || "—"}</td>` +
      `<td class="r num" data-l="median TTFT">${g.ttft == null ? "—" : seconds(g.ttft, 2)}</td><td class="r num" data-l="tokens in / out">${compact(g.tokensIn)} / ${compact(g.tokensOut)}</td>` +
      `<td class="p-hosts" data-l="from">${g.hosts.map((h) => esc(h)).join(", ")}</td></tr>`;
  }).join("");
  return `<table class="prov-table"><thead><tr><th scope="col">Provider model</th><th scope="col" class="r">Calls</th><th scope="col" class="r">Failed</th>` +
    `<th scope="col" class="r">Median TTFT</th><th scope="col" class="r">Tokens in / out</th><th scope="col">Reported by</th></tr></thead><tbody>${rows}</tbody></table>`;
}

function paintSpeed() {
  const pts = speedPoints();
  speedPointsCache = pts;
  const local = pts.filter((p) => !p.provider);
  const withProvider = pts.some((p) => p.provider);
  const keys = [];
  if (fv.showProvider) {
    for (const h of fv.hosts) if (pts.some((p) => p.provider && p.host === h.name)) keys.push(seriesKey(h.name, PROVIDER_KEY));
  }
  for (const h of fv.hosts) {
    const aliases = [...new Set(local.filter((p) => p.host === h.name).map((p) => p.alias))].sort();
    for (const a of aliases) keys.push(seriesKey(h.name, a));
  }
  const items = legendItems(keys);
  const localItems = items.filter((it) => it.alias !== PROVIDER_KEY);
  $("fs-legend").innerHTML = localItems
    .map((it) => `<span><i class="sw round" style="background:${colorVar(it.alias)}"></i>${esc(it.label)}</span>`)
    .join("");
  const shown = fv.hosts.filter((h) => h.state === "ok");
  $("fs-shapes").innerHTML = shown.length > 1
    ? `<span class="shapes-k">Shape is the Host</span>${shown.map((h) => `<span>${shapeSVG(shapeOf(h.name))}${esc(h.name)}</span>`).join("")}`
    : "";
  const missing = fv.hosts.filter((h) => h.state !== "ok" && h.state !== "loading");
  $("fs-notice").hidden = !missing.length || !shown.length;
  $("fs-notice").textContent = `The charts leave out ${missing.map((h) => h.name).join(", ")}.`;
  $("fs-state").hidden = local.length > 0;
  $("fs-state").textContent = pts.length ? "No Local answers in this window." : "No finished requests in this window.";
  const shownTtft = fv.showProvider ? pts : local;
  const noTtft = shownTtft.length > 0 && !shownTtft.some((p) => p.ttft > 0);
  $("fs-ttft-state").hidden = shownTtft.length > 0 && !noTtft;
  $("fs-ttft-state").textContent = shownTtft.length ? "No time to first token measured in this window." : "No finished Local answers in this window.";
  const toggle = $("fs-prov-show");
  toggle.closest("label").hidden = !withProvider;
  toggle.checked = fv.showProvider;
  const key = keys.join("|");
  if (!fv.tps || fv.speedKey !== key) {
    fv.tps?.destroy();
    fv.ttft?.destroy();
    fv.tps = buildSpeed($("fs-tps"), keys, "tps", { range: (u, lo, hi) => [0, Math.max(hi || 0, 1) * 1.08] });
    fv.ttft = buildSpeed($("fs-ttft"), keys, "ttft", { distr: 3, log: 10 });
    fv.speedKey = key;
  } else {
    fv.tps.setData(speedColumns(pts, keys, "tps"));
    fv.ttft.setData(speedColumns(pts, keys, "ttft"));
  }
  const names = items.map((it) => (it.alias === PROVIDER_KEY ? `${it.host} · Provider calls` : it.label.includes("·") ? it.label : `${it.host} · ${it.alias}`));
  $("fs-tps").setAttribute("aria-label", speedSummary("Decode speed per Local request, all Hosts", speedColumns(pts, keys, "tps"), names, "tokens per second", 1));
  $("fs-ttft").setAttribute("aria-label", speedSummary("Time to first token per request, all Hosts", speedColumns(pts, keys, "ttft"), names, "seconds", 2));
  $("fs-ro").innerHTML = localItems.map((it) => tileHTML(it, local.findLast((p) => seriesKey(p.host, p.alias) === it.key))).join("");
  $("fs-ro-bar").hidden = !localItems.length;
  const calls = [];
  for (const h of fv.hosts) {
    if (h.state !== "ok") continue;
    for (const a of h.answers) if (isProvider(a) && a.t >= windowStart()) calls.push({ ...a, host: h.name });
  }
  const prov = $("fs-prov");
  prov.hidden = !calls.length;
  setHTML(prov.querySelector(".prov-body"), providerHTML(providerSummary(calls)));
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

function paintTable() {
  const all = mergeRequests(new Map(fv.hosts.map((h) => [h.name, h.state === "ok" ? h.table : []])), Infinity);
  paintFilters(all);
  const filtered = filterRows(all, fv.filter);
  const rows = filtered.slice(0, fv.rowsShown);
  $("fr-rows").innerHTML = rows
    .map(({ host, r }) => {
      const key = `${host}:${r.id}`;
      return requestRow(r, undefined, { host, time: r.t, model: r.alias, color: colorVar(r.alias), key, open: fv.open.has(key) });
    })
    .join("");
  markPoolColumn($("fr-rows"), rows.map(({ r }) => r));
  const empty = $("fr-empty");
  empty.hidden = rows.length > 0;
  empty.querySelector(".empty-h").textContent = all.length ? "No request matches" : "No requests yet";
  empty.querySelector(".empty-p").textContent = all.length ? "Loosen the filters above to see the others." : "Requests through any Host of the Fleet appear here as they finish.";
  $("fr-count").textContent = all.length ? (filtered.length === all.length ? `${rows.length} of ${all.length} newest` : `${rows.length} of ${filtered.length} matching`) : "";
  const more = $("fr-more");
  more.hidden = filtered.length <= rows.length;
  more.textContent = `Show ${Math.min(TABLE_PAGE, filtered.length - rows.length)} more`;
}

function onTableClick(event) {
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
  const word = fv.hosts.some((h) => isUnified(memoryOf(h.reply))) ? "GPU memory" : "VRAM";
  $("fv-h").firstChild.textContent = `${word} over time `;
  for (const h of fv.hosts) paintVram(h);
  paintSpeed();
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

function resize() {
  for (const h of fv.hosts) {
    const el = document.querySelector(`[data-fv="${CSS.escape(h.name)}"] .fv-chart`);
    if (h.chart && el && el.clientWidth > 0 && h.chart.width !== el.clientWidth) h.chart.setSize({ width: el.clientWidth, height: vramHeight(h) });
  }
  for (const [chart, id] of [[fv.tps, "fs-tps"], [fv.ttft, "fs-ttft"]]) {
    const w = $(id).clientWidth;
    if (chart && w > 0 && chart.width !== w) chart.setSize({ width: w, height: SPEED_HEIGHT });
  }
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
  $("fv-reset").addEventListener("click", () => {
    fv.pinT = null;
    paintReadouts();
  });
  fv.observer = new ResizeObserver(resize);
  for (const id of ["view-fleet"]) fv.observer.observe($(id));
  $("fs-prov-show").addEventListener("change", (e) => {
    fv.showProvider = e.target.checked;
    paintSpeed();
  });
  const table = $("fr-rows").closest(".panel");
  table.addEventListener("click", onTableClick);
  table.addEventListener("change", onFilterChange);
  $("fv-hosts").addEventListener("keydown", onChartKey);
  $("fv-hosts").addEventListener("focusin", onChartFocus);
  $("fv-hosts").addEventListener("focusout", onChartBlur);
}

// showFleet shows every Host of hosts (GET /hosts) for the window win, loading each on its own.
export function showFleet(hosts, self, win) {
  hideFleet();
  fv.visible = true;
  fv.paused = document.hidden;
  fv.self = self;
  fv.win = win;
  fv.gen++;
  fv.pinT = null;
  fv.hoverT = null;
  fv.hosts = hosts.map(newHost);
  $("fv-hosts").innerHTML = fv.hosts.map(blockHTML).join("");
  paint();
  for (const h of fv.hosts) if (h.state === "loading") load(h);
  fv.tick = setInterval(tick, 1000);
}

// restyleFleet builds the charts again after a theme change: they take their colours when they are built.
export function restyleFleet() {
  if (!fv.visible) return;
  for (const h of fv.hosts) h.chartKey = null; // no key matches, so paint builds them again
  fv.speedKey = null;
  paint();
}

// setFleetWindow reloads every Host for win.
export function setFleetWindow(win) {
  if (!fv.visible) return;
  fv.win = win;
  fv.gen++;
  fv.pinT = null;
  for (const h of fv.hosts) {
    h.chart?.destroy();
    h.chart = null;
    if (h.state !== "outdated" && h.state !== "refused") load(h);
  }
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
  for (const h of fv.hosts) {
    h.es?.close();
    h.chart?.destroy();
  }
  fv.hosts = [];
  fv.tps?.destroy();
  fv.ttft?.destroy();
  fv.tps = null;
  fv.ttft = null;
  fv.speedKey = "";
}
