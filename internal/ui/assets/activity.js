// The Telemetry charts, one component for the Host view (one Host) and the Fleet view (all of them). Each chart answers
// the question in its heading from GET /activity, which the Host has already cut into at most a hundred buckets:
// whether the GPU is busy and who for, how fast the models answer, and how long the first word takes. One crosshair
// runs through all of them; a drag zooms, a click on a bar, a Client, a model or a Host narrows the page to it, and the
// view that owns the component lists the requests behind what was picked (onDrill).
/* global uPlot */
import { ApiError, getOn } from "./api.js";
import { colorVar } from "./colors.js";
import { drawBars, drawPicked, drawTrend } from "./activitydraw.js";
import { axes, claimSpans, groupGap, groupText, keyIndex, markerFor, markerGroups, setHTML, setSlider, setText } from "./charts.js";
import { WAIT_STEPS, barText, bucketAt, clusterEvents, clusterText, headline, layers, mergeProviders, rangeText, shareText, spanText, ticks, users, waitText, waitTop } from "./activitydata.js";
import { WINDOW_SECONDS, compact, esc, num, seconds, unixSec } from "./format.js";
import { DEDICATED, isNone } from "./memory.js";
import { clientLabel, folderName, providerName } from "./requests.js";

const GPU_HEIGHT = 190;
const TREND_HEIGHT = 190;
const DRAG_PX = 8; // a press that moves less is a click
const EVENT_GAP = 44; // pixels between event markers: each is a touch target
const DRILL_LIMIT = 200; // as GET /requests?limit= gives at most
const USERS_SHOWN = 4;
const FOLDERS_SHOWN = 3; // under each Client
const MIN_ZOOM = 120; // seconds
const SHAPES = ["circle", "diamond", "triangle", "square"]; // a Host's, on the trends
// How often a window on screen is read again, and how soon after a request finishes, in ms.
const POLL_MS = { "1h": 15000, "24h": 60000, "7d": 300000 };
const SOON_MS = { "1h": 4000, "24h": 20000, "7d": 120000 };
const WINDOW_NAMES = { "1h": "1 h", "24h": "24 h", "7d": "7 d" };

// METRICS are what a Host's chart can show; load is the one that answers the heading.
const METRICS = {
  load: { label: "Load", about: (step) => `Each bar is ${step}. Its height is how much of the time the GPU was at work, its color the model.` },
  power: { label: "Power", about: (step) => `Each bar is the mean power draw over ${step}.` },
  temp: { label: "Temp", about: (step) => `Each bar is the mean temperature over ${step}.` },
  vram: { label: "Memory", about: () => "Memory held, not work: a loaded model keeps its share while idle. The dashed line is what the card has." },
};

const TRENDS = {
  tps: {
    of: (m) => m.tps, at: (m) => m.tps_at,
    value: (v) => `${num(v, v < 10 ? 1 : 0)}<small>tok/s</small>`, text: (v) => `${num(v, 1)} tok/s`,
    axis: (v) => String(v), ticks: (hi) => ticks(hi),
    top: (spreads) => Math.max(...spreads.map((s) => s.high), 1) * 1.08,
  },
  ttft: {
    of: (m) => m.ttft, at: (m) => m.ttft_at,
    value: (v) => waitText(v).replace(/ ([a-z]+)/g, "<small>$1</small>"), text: waitText,
    axis: (v) => (v === 0 ? "0" : v < 60 ? `${v} s` : `${v / 60} min`), ticks: (hi) => ticks(hi, 4, WAIT_STEPS),
    top: waitTop,
  },
};

function shapeSVG(shape, fill = true) {
  const d = {
    circle: '<circle cx="6" cy="6" r="4"',
    diamond: '<path d="M6 1 11 6 6 11 1 6Z"',
    triangle: '<path d="M6 1.5 11 10.5H1Z"',
    square: '<rect x="2" y="2" width="8" height="8"',
  }[shape];
  return `<svg class="shape" viewBox="0 0 12 12" aria-hidden="true">${d} fill="${fill ? "currentColor" : "none"}" stroke="currentColor" stroke-width="1.5"/></svg>`;
}

const PANELS = `
<div class="act-bar" role="group" aria-label="What the charts show"></div>
<section class="card panel act-gpu">
  <div class="panel-head"><h2 tabindex="-1" class="act-h"></h2></div>
  <p class="act-about"></p>
  <div class="act-hosts"></div>
  <p class="act-foot fine">The load of each moment is split evenly over the requests running then: a card has one load, so this is worked out, not measured. A folder is where omp said its session runs; other Harnesses do not say.</p>
</section>
<div class="act-trends">
  <section class="card panel" data-trend="tps">
    <div class="panel-head"><h2>How fast do the models answer?</h2></div>
    <p class="act-about">Tokens per second once an answer has started. Higher is faster.</p>
    <div class="tiles"></div>
    <div class="chart-wrap"><div class="chart" tabindex="0" role="slider" aria-label="Answer speed over time"></div><div class="tip" hidden></div><div class="chart-state" hidden></div></div>
    <p class="act-key"></p>
  </section>
  <section class="card panel" data-trend="ttft">
    <div class="panel-head"><h2>How long until the first word?</h2></div>
    <p class="act-about">From asking to the first token, the prompt being read included. Lower is better.</p>
    <div class="tiles"></div>
    <div class="chart-wrap"><div class="chart" tabindex="0" role="slider" aria-label="Wait for the first word over time"></div><div class="tip" hidden></div><div class="chart-state" hidden></div></div>
    <p class="act-key"></p>
  </section>
</div>
<p class="sr act-help" id="act-help">Left and right arrow keys move along the chart, Page Up and Page Down jump ten, Home and End go to the ends. Enter lists the requests of the bar, Shift with an arrow key takes in more bars, Enter again zooms in, and Escape goes back.</p>
<section class="card panel act-prov" hidden>
  <div class="panel-head"><h2>What went to Providers?</h2></div>
  <p class="act-about">Calls the Harnesses reported. They use no GPU here, and Vesta does not see their speed.</p>
  <div class="table-wrap prov-body" role="region" tabindex="0" aria-label="Provider calls by model"></div>
</section>`;

function hostHTML(h, many) {
  const name = many ? `<button type="button" class="act-host" data-iso-host="${esc(h.name)}" aria-pressed="false"><b>${esc(h.name)}</b></button>` : `<b class="act-host">${esc(h.name)}</b>`;
  return `<div class="ah" data-ah="${esc(h.name)}">
  <div class="ah-head"${many ? "" : " hidden"}>${name}${h.chip ? `<span class="chip">${esc(h.chip)}</span>` : ""}<span class="fsub ah-note"></span></div>
  <div class="ah-down" hidden></div>
  <div class="ah-body">
    <p class="ah-say"></p>
    <div class="ah-reads"><span class="ah-when"></span><div class="ah-metrics" role="group" aria-label="What the chart shows"></div></div>
    <div class="chart-wrap"><div class="chart ah-chart" tabindex="0" role="slider" aria-describedby="act-help"></div><div class="tip" hidden></div><div class="chart-state" hidden></div></div>
    <div class="ah-lane" role="group" aria-label="Events" hidden></div>
    <ul class="ah-events" hidden></ul>
    <div class="legend ah-legend"></div>
    <div class="ah-users"></div>
  </div>
</div>`;
}

function providersHTML(list) {
  const rows = list.map((g) => {
    const p = providerName(g.recipe);
    const via = p.plan ? `<span class="chip" title="${esc(`through plan ${p.via}`)}">${esc(p.via)}</span>` : `<span class="fsub">${esc(p.via)}</span>`;
    return `<tr><td class="p-model"><i class="sw round hollow"></i>${esc(p.model)} ${via}</td><td class="r num" data-l="calls">${num(g.calls)}</td>` +
      `<td class="r num${g.failed ? " bad" : " nm"}" data-l="failed">${g.failed || "—"}</td>` +
      `<td class="r num" data-l="to the first word">${g.ttft > 0 ? seconds(g.ttft, 2) : "—"}</td><td class="r num" data-l="tokens in / out">${compact(g.tokens_in)} / ${compact(g.tokens_out)}</td>` +
      `<td class="p-hosts" data-l="from">${g.hosts.map(esc).join(", ")}</td></tr>`;
  }).join("");
  return `<table class="prov-table"><thead><tr><th scope="col">Provider model</th><th scope="col" class="r">Calls</th><th scope="col" class="r">Failed</th>` +
    `<th scope="col" class="r">First word, median</th><th scope="col" class="r">Tokens in / out</th><th scope="col">Reported by</th></tr></thead><tbody>${rows}</tbody></table>`;
}

// put writes html into el when it changed and gives the focus back to the control that had it, found by its data-k.
function put(el, html) {
  const held = el.contains(document.activeElement) ? document.activeElement.dataset.k : null;
  setHTML(el, html);
  if (held && !el.contains(document.activeElement)) el.querySelector(`[data-k="${CSS.escape(held)}"]`)?.focus({ preventScroll: true });
}

// createActivity builds the charts in root. onDrill(drill) hears what the requests table should list: null for the
// newest requests, else {title, rows: [{host, r}], more, loading, error}. toTable is called to bring the table on screen.
export function createActivity(root, { onDrill, toTable }) {
  root.innerHTML = PANELS;
  const $ = (sel) => root.querySelector(sel);
  const st = {
    win: "1h",
    hosts: [],
    metric: "load",
    zoom: null, // {from, to}: the range on screen, null for the whole window
    sel: null, // {from, to}: the bars picked within it
    iso: { host: "", client: "", cwd: null, model: "" }, // cwd is a folder of client's, "" the ones not known, null any
    hoverT: null,
    still: false, // a chart is being drawn again: its cursor hook is not the pointer
    drill: null,
    drillSeq: 0,
    trends: { tps: null, ttft: null }, // the uPlots
  };
  const nowSec = () => Date.now() / 1000;
  const aliasOn = (h) => (name) => h.aliases.get(name) || name;
  const byName = (name) => st.hosts.find((h) => h.name === name);
  const shownHosts = () => st.hosts.filter((h) => !st.iso.host || h.name === st.iso.host);
  const live = () => st.hosts.filter((h) => h.state === "ok" && h.data);

  // xRange is the time every chart spans: the zoom, or the window up to the newest reply's end.
  function xRange() {
    if (st.zoom) return [st.zoom.from, st.zoom.to];
    const to = Math.max(0, ...live().map((h) => h.data.to - h.offset)) || nowSec();
    return [to - WINDOW_SECONDS[st.win], to];
  }

  // patternsOf gives each model of a Host's chart its pattern, by alias: plain for the one that worked the most.
  function patternsOf(h) {
    const work = new Map();
    const add = (name, v) => work.set(aliasOn(h)(name), (work.get(aliasOn(h)(name)) || 0) + v);
    for (const u of h.data.users) add(u.deployment, u.load_s);
    for (const name of Object.keys(h.data.held)) add(name, 0);
    const order = [...work].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
    return new Map(order.map(([alias], i) => [alias, i % 4]));
  }
  const swatch = (h, alias) => `<i class="sw pat-${h.patterns.get(alias) ?? 0}" style="--c:${colorVar(alias)}"></i>`;
  const OUTSIDE = '<i class="sw pat-out"></i>';

  // ---- reading ----

  const queryOf = () => (st.zoom ? null : `window=${st.win}`);
  const viewKey = () => [st.win, st.zoom?.from, st.zoom?.to, st.iso.client, st.iso.cwd].join("|") + (st.iso.cwd === null);

  // read asks a Host for what is on screen; show draws the reply unless the view moved on meanwhile.
  async function read(name) {
    const h = byName(name);
    const key = viewKey();
    const range = queryOf() ?? `from=${Math.floor(st.zoom.from + h.offset)}&to=${Math.ceil(st.zoom.to + h.offset)}`;
    const client = (st.iso.client ? `&client=${encodeURIComponent(st.iso.client)}` : "") + (st.iso.cwd === null ? "" : `&cwd=${encodeURIComponent(st.iso.cwd)}`);
    const [data, events] = await Promise.all([
      getOn(h.peer, `/activity?${range}${client}`).then((r) => r.data, (err) => {
        if (err.status === 404 || err.code === "outdated") throw new ApiError(err.status, `${h.label} runs an older vesta, update it to see its charts`, err.code);
        throw err;
      }),
      getOn(h.peer, `/events?window=${st.win}`).then((r) => r.data),
    ]);
    return { key, data, events };
  }

  function show(name, got) {
    const h = byName(name);
    if (!h) return;
    if (got.key !== viewKey()) {
      reload(h);
      return;
    }
    h.seq++;
    h.data = got.data;
    h.patterns = patternsOf(h);
    if (!st.iso.client) h.speeds = new Map(h.data.models.map((m) => [m.deployment, m.last_tps]));
    h.events = got.events.map((e) => eventOf(h, e)).sort((a, b) => a.t - b.t || a.id - b.id);
    h.error = "";
    h.readAt = Date.now();
    h.dirty = false;
    h.busy = false;
    paint();
    if (st.drill && xRange()[1] >= nowSec() - h.data.step) drill();
  }

  function fail(name, message) {
    const h = byName(name);
    if (!h) return;
    Object.assign(h, { data: null, patterns: new Map(), speeds: new Map(), events: [], error: message, busy: false, readAt: Date.now() });
    paint();
  }

  async function reload(h) {
    const seq = ++h.seq;
    h.busy = true;
    paintBusy();
    try {
      const got = await read(h.name);
      if (seq === h.seq && st.hosts.includes(h)) show(h.name, got);
    } catch (err) {
      if (seq === h.seq && st.hosts.includes(h)) fail(h.name, err.message);
    }
  }
  const reloadAll = () => { for (const h of st.hosts) if (h.state === "ok") reload(h); };

  const eventOf = (h, e) => ({ id: e.id, t: unixSec(e.at) - h.offset, kind: e.kind, deployment: aliasOn(h)(e.deployment) || "", cause: e.cause || "" });

  // tick reads a window again when it is old, or sooner once a request finished in it. A zoom into the past is left.
  function tick() {
    if (!root.offsetParent || document.hidden) return;
    for (const h of st.hosts) {
      if (h.state !== "ok" || h.busy || !h.readAt) continue;
      if (st.zoom && st.zoom.to < nowSec() - 60) continue;
      if (Date.now() - h.readAt > (h.dirty ? SOON_MS : POLL_MS)[st.win]) reload(h);
    }
  }
  setInterval(tick, 1000);

  // ---- what is picked ----

  // drill reads the requests behind the picked range and names, and tells the owner of the table.
  async function drill() {
    const seq = ++st.drillSeq;
    const { host, client, cwd, model } = st.iso;
    const range = st.sel ?? st.zoom;
    if (!range && !host && !client && !model) {
      st.drill = null;
      onDrill(null);
      paintBar();
      return;
    }
    const [from, to] = range ? [range.from, range.to] : xRange();
    const names = [client && clientName(client), cwd !== null && folderName(cwd), model, host].filter(Boolean).join(" · ");
    const title = [range ? rangeText(from, to) : `Last ${WINDOW_NAMES[st.win]}`, names].filter(Boolean).join(" · ");
    st.drill = { title, rows: st.drill?.title === title ? st.drill.rows : [], more: false, loading: true, error: "" };
    paintBar();
    onDrill(st.drill);
    const asks = [];
    for (const h of live()) {
      if (host && h.name !== host || cwd !== null && !h.data.folders) continue; // an older vesta knows no folders
      const alias = aliasOn(h);
      const deps = model ? [...new Set(h.data.users.map((u) => u.deployment))].filter((d) => alias(d) === model) : [""];
      for (const d of deps) {
        const q = new URLSearchParams({ from: Math.floor(from + h.offset), to: Math.ceil(to + h.offset), limit: DRILL_LIMIT });
        if (client) q.set("client", client);
        if (cwd !== null) q.set("cwd", cwd);
        if (d) q.set("deployment", d);
        asks.push(getOn(h.peer, `/requests?${q}`).then((r) => r.data.map((r) => ({ host: h.name, r }))));
      }
    }
    try {
      const lists = await Promise.all(asks);
      if (seq !== st.drillSeq) return;
      st.drill = { title, rows: lists.flat(), more: lists.some((l) => l.length >= DRILL_LIMIT), loading: false, error: "" };
    } catch (err) {
      if (seq !== st.drillSeq) return;
      st.drill = { title, rows: [], more: false, loading: false, error: err.message };
    }
    paintBar();
    onDrill(st.drill);
  }

  function pick(sel) {
    st.sel = sel;
    paint();
    drill();
  }

  // unhover takes the crosshair off every chart: the range under it is about to change.
  function unhover() {
    st.hoverT = null;
    for (const c of charts()) c.setCursor({ left: -10, top: -10 }, false);
    paintHover();
  }

  function zoomTo(range) {
    let { from, to } = range;
    if (to - from < MIN_ZOOM) {
      const mid = (from + to) / 2;
      [from, to] = [Math.floor(mid - MIN_ZOOM / 2), Math.ceil(mid + MIN_ZOOM / 2)];
    }
    st.zoom = { from, to: Math.min(to, Math.ceil(nowSec())) };
    st.sel = null;
    unhover();
    reloadAll();
    paint();
    drill();
  }

  function zoomOut() {
    const was = st.zoom;
    st.zoom = st.sel = null;
    unhover();
    if (was) reloadAll();
    paint();
    drill();
  }

  function isolate(what) {
    for (const [k, v] of Object.entries(what)) st.iso[k] = st.iso[k] === v ? "" : v;
    paint();
    drill();
  }

  // showClient leaves a Client's requests alone on the page, or the ones of its folder cwd; "" is every Client.
  function showClient(client, cwd = null) {
    st.iso.client = client;
    st.iso.cwd = cwd;
    reloadAll(); // the trends are of its answers only then
    paint();
    drill();
  }

  // isolateClient is a press on a Client or a folder in the list. One that is alone already goes a step back: a folder to
  // its whole Client, a Client to everyone.
  function isolateClient(client, cwd = null) {
    if (st.iso.client !== client || st.iso.cwd !== cwd) showClient(client, cwd);
    else showClient(cwd === null ? "" : client);
  }

  function reset() {
    const again = st.zoom || st.iso.client;
    st.zoom = st.sel = null;
    unhover();
    st.iso = { host: "", client: "", cwd: null, model: "" };
    if (again) reloadAll();
    paint();
    drill();
  }

  // ---- the bar over the charts ----

  const clientName = (client) => {
    const { name, via } = clientLabel(client);
    return via ? `${name} via ${via}` : name;
  };

  function paintBar() {
    const { host, client, cwd, model } = st.iso;
    const range = st.sel ?? st.zoom;
    const chips = [];
    const chip = (k, v, label) => chips.push(`<button type="button" class="act-chip" data-k="iso-${k}" data-drop="${k}" title="Show the others again">${esc(label)}<span aria-hidden="true">×</span><span class="sr">, show the others again</span></button>`);
    if (client) chip("client", client, clientName(client));
    if (cwd !== null) chip("cwd", cwd, folderName(cwd));
    if (model) chip("model", model, model);
    if (host) chip("host", host, host);
    const on = Boolean(range || chips.length);
    let html = `<p class="act-hint">Drag along a chart to zoom in. Press a bar, a model or a Client to see its requests.</p>`;
    if (on) {
      const d = st.drill;
      const n = d ? d.rows.length : 0;
      const see = !d || d.loading && !n ? "Reading the requests…" : d.error ? "Could not read the requests" : n ? `See ${d.more ? `the newest ${n}` : n} request${n === 1 ? "" : "s"}` : "No requests then";
      html = (range ? `<span class="act-range"><span class="label">${st.sel ? "Picked" : "Zoomed to"}</span> <b class="num">${esc(rangeText(range.from, range.to))}</b> <span class="fsub">${spanText(range.to - range.from)}</span></span>` : "") +
        chips.join("") +
        `<span class="act-do"><button type="button" class="btn sm" data-k="see" data-act="see"${n ? "" : " disabled"}>${see}</button>` +
        (st.sel ? `<button type="button" class="btn sm" data-k="zoom" data-act="zoom">Zoom in</button>` : "") +
        `<button type="button" class="btn sm act-reset" data-k="reset" data-act="reset">${st.zoom ? `Back to ${WINDOW_NAMES[st.win]}` : "Show all"}</button></span>`;
    }
    const bar = $(".act-bar");
    bar.classList.toggle("on", on);
    put(bar, html);
  }

  // ---- drawing ----

  // plot makes a uPlot that gives this module the axes, the scales and the cursor; draw paints the data itself.
  function plot(el, height, ax, draw, hooks) {
    const u = new uPlot({
      width: el.clientWidth || 320,
      height,
      legend: { show: false },
      cursor: { drag: { x: false, y: false, setScale: false }, points: { show: false }, y: false, move: (self, left, top) => [hooks.snap(self, left), top] },
      scales: { x: { time: true, range: () => xRange() }, y: { range: () => [0, hooks.top()] } },
      axes: ax,
      series: [{}, { points: { show: false }, width: 0 }],
      hooks: { draw: [(self) => { draw(self); drawPicked(self, st.sel); }], setCursor: [(self) => hooks.hover(self)] },
    }, hooks.data(), el);
    wirePointer(u, hooks);
    return u;
  }

  // wirePointer makes a press on the plot pick the bar under it and a drag along it zoom in, with a mouse, a pen or a
  // finger (the chart leaves vertical moves to the page: touch-action).
  function wirePointer(u, hooks) {
    const band = document.createElement("div");
    band.className = "act-drag";
    band.hidden = true;
    u.over.append(band);
    let from = null;
    const at = (e) => Math.min(Math.max(e.clientX - u.over.getBoundingClientRect().left, 0), u.over.clientWidth);
    const end = () => {
      from = null;
      band.hidden = true;
    };
    const moved = (x) => from !== null && Math.abs(x - from) >= DRAG_PX;
    u.over.addEventListener("pointerdown", (e) => {
      if (e.button === 0 && e.isPrimary) from = at(e);
    });
    u.over.addEventListener("pointermove", (e) => {
      const x = at(e);
      if (!moved(x)) return;
      if (!u.over.hasPointerCapture(e.pointerId)) u.over.setPointerCapture(e.pointerId);
      band.hidden = false;
      band.style.left = `${Math.min(x, from)}px`;
      band.style.width = `${Math.abs(x - from)}px`;
      if (e.pointerType !== "mouse") u.setCursor({ left: x, top: 0 });
    });
    u.over.addEventListener("pointerup", (e) => {
      if (from === null) return;
      const x = at(e);
      const [a, b] = [Math.min(x, from), Math.max(x, from)].map((px) => hooks.bucket(u.posToVal(px, "x")));
      const drag = moved(x);
      end();
      if (drag) {
        if (a && b) zoomTo({ from: a.from, to: b.to });
        return;
      }
      const hit = a ?? b;
      if (!hit) return;
      if (st.sel && st.sel.from === hit.from && st.sel.to === hit.to) pick(null);
      else pick(hit);
    });
    u.over.addEventListener("pointercancel", end);
  }

  const layersOf = (h) => (h.data ? layers(h.data, st.metric, aliasOn(h), st.iso) : []);

  function gpuTop(h) {
    if (st.metric === "load" || !h.data) return 100;
    const col = { power: h.data.power_w, temp: h.data.temp_c }[st.metric];
    if (col) return Math.max(...col.map((v) => v ?? 0), st.metric === "temp" ? 90 : 50) * 1.05;
    return Math.max(...h.data.vram_total.map((v) => (v ?? 0) / 1024 ** 3), 1) * 1.04;
  }

  function paintBars(u, h) {
    if (!h.data) return;
    const total = st.metric === "vram" ? Math.max(...h.data.vram_total.map((v) => v ?? 0)) / 1024 ** 3 : null;
    drawBars(u, { d: h.data, offset: h.offset, stack: layersOf(h), patterns: h.patterns, games: claimSpans(h.events, nowSec()), total });
  }

  // series is what the trend charts can draw: each model on each Host that answered.
  function series() {
    const out = [];
    for (const h of shownHosts()) {
      if (h.state !== "ok" || !h.data) continue;
      const shape = SHAPES[st.hosts.indexOf(h) % SHAPES.length];
      for (const m of h.data.models) out.push({ h, m, alias: aliasOn(h)(m.deployment), shape });
    }
    return out.sort((a, b) => a.alias.localeCompare(b.alias) || st.hosts.indexOf(a.h) - st.hosts.indexOf(b.h));
  }
  const drawn = () => series().filter((s) => !st.iso.model || s.alias === st.iso.model);
  // Bands of more than two series lie over each other and say nothing; the tooltip and the picked series still have them.
  const banded = (list) => list.length <= 2;

  function trendTop(kind) {
    return TRENDS[kind].top(drawn().flatMap((s) => TRENDS[kind].at(s.m).filter(Boolean)));
  }

  // ---- hover ----

  // refresh draws u again over the range on screen. The crosshair stays on its moment: uPlot would leave it on its pixel,
  // which is another moment once the window has moved on.
  function refresh(u) {
    st.still = true;
    u.batch(() => u.setData([xRange(), [0, 0]]));
    st.still = false;
    if (st.hoverT != null) u.setCursor({ left: u.valToPos(st.hoverT, "x"), top: 0 }, false);
  }

  // hover moves the crosshair of every other chart to where u's is, and the readouts with it.
  function hover(u) {
    if (st.still) return;
    const left = u.cursor.left;
    const t = left == null || left < 0 ? null : u.posToVal(left, "x");
    if (t === st.hoverT) return;
    st.hoverT = t;
    for (const c of charts()) {
      if (c !== u) c.setCursor({ left: t == null ? -10 : c.valToPos(t, "x"), top: 0 }, false);
    }
    paintHover(u);
  }
  const charts = () => [...st.hosts.map((h) => h.chart), st.trends.tps, st.trends.ttft].filter(Boolean);

  // barAt is the index of h's bar at page time t, -1 for none.
  const barAt = (h, t) => (h.data && t != null ? bucketAt(h.data.t, h.data.step, t + h.offset) : -1);
  const trendAt = (h, t) => (h.data && t != null ? bucketAt(h.data.trend_t, h.data.trend_step, t + h.offset) : -1);

  function placeTip(tip, u, html) {
    tip.hidden = !html;
    if (!html) return;
    tip.innerHTML = html;
    const left = u.over.offsetLeft + u.cursor.left;
    const room = u.root.clientWidth;
    const w = tip.offsetWidth;
    const right = left + 14 + w <= room;
    tip.style.left = `${right ? left + 14 : Math.max(0, left - 14 - w)}px`;
  }

  function gpuTip(h, i) {
    const d = h.data;
    const when = `<b>${esc(rangeText(d.t[i] - h.offset, d.t[i] + d.step - h.offset))}</b>`;
    if (d.load[i] == null) return d.t[i] < nowSec() + h.offset ? `${when}<br>No samples: the Host was off or Vesta was not running` : "";
    const rows = [];
    if (st.metric === "vram") {
      for (const l of layersOf(h)) if (l.vals[i] >= 0.05) rows.push(`${l.outside ? OUTSIDE : swatch(h, l.alias)}${esc(l.outside ? "Outside Vesta" : l.alias)} <b>${l.vals[i].toFixed(1)} GiB</b>`);
    } else {
      const alias = aliasOn(h);
      const by = d.users.filter((u) => u.load[i] >= 0.5).sort((a, b) => b.load[i] - a.load[i]);
      for (const u of by.slice(0, 5)) rows.push(`${swatch(h, alias(u.deployment))}${esc(clientName(u.client))} <span class="fsub">${u.cwd ? `${esc(folderName(u.cwd))} · ` : ""}${esc(alias(u.deployment))}</span> <b>${Math.round(u.load[i])}%</b>`);
      if (d.outside[i] >= 0.5) rows.push(`${OUTSIDE}Outside Vesta <b>${Math.round(d.outside[i])}%</b>`);
      if (!rows.length) rows.push("Idle");
    }
    if (claimSpans(h.events, nowSec()).some((s) => s.from < d.t[i] + d.step - h.offset && s.to > d.t[i] - h.offset)) rows.push("A game had the card");
    return [when, ...rows].join("<br>");
  }

  function trendTip(kind) {
    const rows = [];
    let when = "";
    for (const { h, m, alias, shape } of drawn()) {
      const i = trendAt(h, st.hoverT);
      if (i < 0) continue;
      const t = h.data.trend_t[i] - h.offset;
      when ||= `<b>${esc(rangeText(t, t + h.data.trend_step))}</b>`;
      const v = TRENDS[kind].at(m)[i];
      if (!v) continue;
      rows.push(`<span style="color:${colorVar(alias)}">${shapeSVG(shape)}</span> ${esc(alias)}${st.hosts.length > 1 ? ` <span class="fsub">${esc(h.name)}</span>` : ""} <b>${esc(TRENDS[kind].text(v.mid))}</b>` +
        `<br><span class="fsub">${v.n > 1 ? `half of ${v.n} answers: ${esc(TRENDS[kind].text(v.low))} to ${esc(TRENDS[kind].text(v.high))}` : "one answer"}</span>`);
    }
    return when ? [when, ...(rows.length ? rows : ["No answers"])].join("<br>") : "";
  }

  // paintHover writes the numbers of the moment under the crosshair everywhere, and the tooltip on u, the chart the
  // pointer or the keyboard is on.
  function paintHover(u = null) {
    for (const h of st.hosts) {
      paintReads(h);
      const i = barAt(h, st.hoverT);
      if (h.el) placeTip(h.el.querySelector(".tip"), h.chart, h.chart && u === h.chart && i >= 0 ? gpuTip(h, i) : "");
    }
    for (const kind of ["tps", "ttft"]) {
      paintTiles(kind);
      placeTip($(`[data-trend="${kind}"] .tip`), st.trends[kind], u && u === st.trends[kind] ? trendTip(kind) : "");
    }
    if (u) syncSliders();
  }

  // ---- a Host's block ----

  // paintReads writes the four readings, which are also what picks the chart's metric: of the moment under the
  // crosshair or of the one bar picked, else the live ones.
  function paintReads(h) {
    if (!h.el || h.state !== "ok") return;
    const one = h.data && st.sel && st.sel.to - st.sel.from <= h.data.step ? st.sel.from : null;
    const i = barAt(h, st.hoverT ?? one);
    const d = h.data;
    const s = h.sample;
    const past = i >= 0;
    const at = (col) => (d[col][i] == null ? null : d[col][i]);
    const r = past
      ? { load: at("load"), power: at("power_w"), temp: at("temp_c"), used: at("vram_used"), total: at("vram_total") }
      : { load: s?.util_pct, power: s?.power_w, temp: s?.temp_c, used: s?.vram_used, total: s?.vram_total };
    const gib = (v) => (v == null ? "—" : (v / 1024 ** 3).toFixed(1));
    const val = { load: `${num(r.load)}<small>%</small>`, power: `${num(r.power)}<small>W</small>`, temp: `${num(r.temp)}<small>°C</small>`, vram: `${gib(r.used)}<small>/ ${gib(r.total)} GiB</small>` };
    setText(h.el.querySelector(".ah-when"), past ? rangeText(d.t[i] - h.offset, d.t[i] + d.step - h.offset) : "Now");
    put(h.el.querySelector(".ah-metrics"), Object.entries(METRICS).map(([k, m]) =>
      `<button type="button" data-k="m-${k}" data-metric="${k}" aria-pressed="${k === st.metric}"><span class="ro-k">${k === "vram" ? esc(h.mem.label) : m.label}</span><span class="ro-val num">${val[k]}</span></button>`).join(""));
  }

  function paintUsers(h) {
    const box = h.el.querySelector(".ah-users");
    const d = h.data;
    const list = d ? users(d, st.sel && { from: st.sel.from + h.offset, to: st.sel.to + h.offset }) : [];
    const shown = h.allUsers ? list : list.filter((u, i) => i < USERS_SHOWN || !u.client);
    // row is one line of the list: a Client's, a folder's of the Client c, or what came from outside.
    const row = (u, c) => {
      const models = [...new Set(u.deployments.map(aliasOn(h)))];
      const count = (n, what) => (n ? `${num(n)} ${what}${n === 1 ? "" : "s"}` : "");
      const who = !u.client && !c;
      const body = `<span class="au-name"${u.cwd ? ` title="${esc(u.cwd)}"` : ""}>${who ? OUTSIDE : ""}${esc(u.name)}${u.via ? ` <span class="fsub">via ${esc(u.via)}</span>` : ""}${u.running ? `<span class="au-now">${u.running} running now</span>` : ""}</span>` +
        `<span class="au-bar" aria-hidden="true"><span style="width:${Math.max(u.share * 100, 0.6)}%"></span></span>` +
        `<b class="au-share num">${shareText(u.share)}</b>` +
        `<span class="au-more num">${esc([`${spanText(u.work)} of work`, count(u.sessions, "session"), count(u.requests, "request"), who ? "no Vesta request was running" : models.join(", ")].filter(Boolean).join(" · "))}</span>`;
      if (who) return `<div class="au">${body}</div>`;
      if (!c) return `<button type="button" class="au" data-k="u-${esc(u.client)}" data-iso-client="${esc(u.client)}" aria-pressed="${st.iso.client === u.client && st.iso.cwd === null}">${body}</button>`;
      return `<button type="button" class="au sub" data-k="f-${esc(c.client)}-${esc(u.cwd)}" data-iso-client="${esc(c.client)}" data-iso-cwd="${esc(u.cwd)}" aria-pressed="${st.iso.client === c.client && st.iso.cwd === u.cwd}">${body}</button>`;
    };
    const rows = shown.map((u) => {
      const all = h.allFolders.has(u.client);
      const folders = all ? u.folders : u.folders.slice(0, FOLDERS_SHOWN);
      const rest = u.folders.length - FOLDERS_SHOWN;
      const more = rest > 0 ? `<li><button type="button" class="link-btn au-folders" data-k="mf-${esc(u.client)}" data-more-folders="${esc(u.client)}">${all ? "Show fewer folders" : `Show ${rest} more folder${rest === 1 ? "" : "s"}`}</button></li>` : "";
      return `<li>${row(u)}${folders.length ? `<ul aria-label="${esc(`${clientName(u.client)} by folder`)}">${folders.map((f) => `<li>${row(f, u)}</li>`).join("")}${more}</ul>` : ""}</li>`;
    });
    const more = list.length > shown.length || h.allUsers ? `<button type="button" class="link-btn" data-k="more" data-more>${h.allUsers ? "Show fewer" : `Show ${list.length - shown.length} more`}</button>` : "";
    put(box, rows.length ? `<h3 class="label">${st.sel ? "Who used it then" : "Who used it"}</h3><ul>${rows.join("")}</ul>${more}` : "");
  }

  function paintEvents(h) {
    const lane = h.el.querySelector(".ah-lane");
    const list = h.el.querySelector(".ah-events");
    const u = h.chart;
    const [from, to] = xRange();
    const groups = markerGroups(h.events.filter((e) => markerFor(e.kind) && e.t >= from && e.t <= to), groupGap(st.win));
    lane.hidden = !groups.length || !h.data || !u;
    if (lane.hidden) {
      list.hidden = true;
      return;
    }
    const clusters = clusterEvents(groups, (t) => u.valToPos(t, "x"), EVENT_GAP);
    const tone = (kind) => `var(--${markerFor(kind).color.replace("fg2", "fg-2")})`;
    const mark = (kind) => `<span style="color:${tone(kind)}">${shapeSVG(markerFor(kind).shape, markerFor(kind).fill)}</span>`;
    const keyOf = (c) => String(c.groups[0].events[0].id);
    const open = clusters.find((c) => keyOf(c) === h.openEvents);
    if (!open) h.openEvents = "";
    put(lane, clusters.map((c) => {
      const text = clusterText(c, st.win);
      return `<button type="button" class="ev-mark" data-k="e-${keyOf(c)}" data-events="${keyOf(c)}" style="left:${Math.round(u.over.offsetLeft + c.x)}px" aria-expanded="${c === open}" aria-label="${esc(text)}" title="${esc(text)}">${mark(c.top)}${c.n > 1 ? `<span class="num">${c.n}</span>` : ""}</button>`;
    }).join(""));
    list.hidden = !open;
    setHTML(list, open ? open.groups.toReversed().map((g) => `<li>${mark(g.kind)}${esc(groupText(g, st.win))}</li>`).join("") : "");
  }

  function paintHost(h) {
    const el = h.el;
    el.hidden = Boolean(st.iso.host) && st.iso.host !== h.name;
    el.querySelector("[data-iso-host]")?.setAttribute("aria-pressed", String(st.iso.host === h.name));
    setText(el.querySelector(".ah-note"), h.note);
    const down = el.querySelector(".ah-down");
    down.hidden = !h.down;
    setHTML(down, h.down);
    const none = isNone(h.mem);
    el.querySelector(".ah-body").hidden = none || Boolean(h.down) || (h.state !== "ok" && !h.data);
    if (none && !h.down) {
      down.hidden = false;
      setHTML(down, "This Host has no GPU to watch.");
    }
    if (none || !el.checkVisibility()) return;
    const chartEl = el.querySelector(".ah-chart");
    chartEl.setAttribute("aria-label", `${{ load: "Load", power: "Power", temp: "Temperature", vram: h.mem.label }[st.metric]} of ${h.label}'s GPU over time`);
    if (!h.chart) {
      const label = { load: (v) => `${v}%`, power: (v) => `${v} W`, temp: (v) => `${v} °C`, vram: (v) => String(v) };
      h.chart = plot(chartEl, GPU_HEIGHT, axes((hi) => (st.metric === "load" ? [0, 50, 100] : ticks(hi)), (v) => label[st.metric](v)), (u) => paintBars(u, h), {
        data: () => [xRange(), [0, 0]],
        top: () => gpuTop(h),
        bucket: (t) => {
          const i = barAt(h, t);
          return i < 0 ? null : { from: h.data.t[i] - h.offset, to: h.data.t[i] + h.data.step - h.offset };
        },
        snap: (u, left) => snapTo(u, left, h.data?.t, h.data?.step, h.offset),
        hover,
      });
    } else refresh(h.chart);
    const state = el.querySelector(".chart-state");
    const text = h.error ? `No charts: ${h.error}.` : h.data && !h.data.sampled_s ? "No samples in this window." : "";
    state.hidden = !text;
    setText(state, text);
    setText(el.querySelector(".ah-say"), h.data ? headline(h.data, nowSec() + h.offset) : "");
    const legend = layersOf(h).filter((l) => !l.plain);
    const names = [...new Set(legend.filter((l) => !l.outside).map((l) => l.alias))].sort();
    put(el.querySelector(".ah-legend"), names.map((a) => `<button type="button" data-k="l-${esc(a)}" data-iso-model="${esc(a)}" aria-pressed="${st.iso.model === a}">${swatch(h, a)}${esc(a)}</button>`).join("") +
      (legend.some((l) => l.outside) ? `<span>${OUTSIDE}Outside Vesta</span>` : ""));
    paintReads(h);
    paintUsers(h);
    paintEvents(h);
  }

  function snapTo(u, left, starts, step, offset) {
    if (left < 0 || !starts?.length) return left;
    const i = bucketAt(starts, step, u.posToVal(left, "x") + offset);
    return i < 0 ? left : Math.min(Math.max(u.valToPos(starts[i] + step / 2 - offset, "x"), 0), u.over.clientWidth || left);
  }

  // ---- the trends ----

  function paintTiles(kind) {
    const all = series();
    const twice = (alias) => all.filter((s) => s.alias === alias).length > 1;
    put($(`[data-trend="${kind}"] .tiles`), all.map(({ h, m, alias, shape }) => {
      const i = trendAt(h, st.hoverT);
      const v = i >= 0 ? TRENDS[kind].at(m)[i] : TRENDS[kind].of(m).n ? TRENDS[kind].of(m) : null;
      const n = v ? v.n : 0;
      const on = st.iso.model === alias;
      const what = i >= 0 ? (n ? `${num(n)} answer${n === 1 ? "" : "s"} then` : "no answers then") : n ? `median of ${num(n)} answer${n === 1 ? "" : "s"}` : "not measured";
      return `<button type="button" class="tile${st.iso.model && !on ? " dim" : ""}" data-k="t-${esc(h.name)}-${esc(alias)}" data-iso-model="${esc(alias)}"${twice(alias) ? ` data-also-host="${esc(h.name)}"` : ""} aria-pressed="${on}">` +
        `<span class="tile-k"><span class="tile-shape" style="color:${colorVar(alias)}">${shapeSVG(shape)}</span><b>${esc(alias)}</b></span>` +
        (st.hosts.length > 1 ? `<span class="tile-h">${esc(h.name)}</span>` : "") +
        `<span class="tile-v num">${v ? TRENDS[kind].value(v.mid) : "—"}</span><span class="tile-t num">${what}</span></button>`;
    }).join(""));
  }

  function paintTrend(kind) {
    const panel = $(`[data-trend="${kind}"]`);
    const list = drawn();
    const el = panel.querySelector(".chart");
    if (!st.trends[kind] && panel.checkVisibility()) {
      const first = () => drawn()[0] ?? series()[0];
      st.trends[kind] = plot(el, TREND_HEIGHT, axes((hi) => TRENDS[kind].ticks(hi), (v) => TRENDS[kind].axis(v)), (u) => drawTrend(u, { list: drawn(), atOf: TRENDS[kind].at, banded: banded(drawn()) }), {
        data: () => [xRange(), [0, 0]],
        top: () => trendTop(kind),
        bucket: (t) => {
          const s = first();
          const i = s ? trendAt(s.h, t) : -1;
          if (i < 0) return null;
          const from = s.h.data.trend_t[i] - s.h.offset;
          return { from, to: from + s.h.data.trend_step };
        },
        snap: (u, left) => {
          const h = first()?.h;
          return snapTo(u, left, h?.data.trend_t, h?.data.trend_step, h?.offset);
        },
        hover,
      });
    } else if (st.trends[kind]) refresh(st.trends[kind]);
    const state = panel.querySelector(".chart-state");
    const some = list.some((s) => TRENDS[kind].at(s.m).some(Boolean));
    const failed = st.hosts.length > 0 && st.hosts.every((h) => h.error);
    state.hidden = some;
    setText(state, failed ? "No data for this window." : list.some((s) => s.m.answers) ? "Not measured in this window." : live().length ? "No finished requests in this window." : "");
    const step = live()[0] ? spanText(live()[0].data.trend_step) : "";
    setText(panel.querySelector(".act-key"), !some ? "" : `Line: the median answer of each ${step}.` +
      (banded(list) ? ` Band: the middle half of the answers.${kind === "ttft" ? " ▲ The band goes on above the chart." : ""}` : " Pick a model to see how much its answers vary."));
    paintTiles(kind);
  }

  // ---- the page ----

  function paintBusy() {
    for (const h of st.hosts) h.el?.setAttribute("aria-busy", String(h.busy));
  }

  function paint() {
    if (!st.hosts.length) return;
    const step = live()[0]?.data.step;
    setText($(".act-gpu .act-about"), step ? METRICS[st.metric].about(spanText(step)) : "");
    $(".act-gpu").hidden = st.hosts.every((h) => isNone(h.mem));
    setText($(".act-h"), st.hosts.length > 1 ? "Are the GPUs busy, and who is using them?" : "Is the GPU busy, and who is using it?");
    paintBusy();
    for (const h of st.hosts) paintHost(h);
    for (const kind of ["tps", "ttft"]) paintTrend(kind);
    const prov = st.iso.client || st.iso.model ? [] : mergeProviders(shownHosts().filter((h) => h.state === "ok" && h.data).map((h) => [h.label, h.data.providers]));
    $(".act-prov").hidden = !prov.length;
    setHTML($(".prov-body"), prov.length ? providersHTML(prov) : "");
    paintBar();
    syncSliders();
  }

  // ---- keyboard ----

  // buckets is what the arrow keys walk on the chart el: its starts and step in page time, and each one in words.
  function buckets(el) {
    const h = byName(el.closest("[data-ah]")?.dataset.ah);
    if (h) return h.data && { u: h.chart, starts: h.data.t, step: h.data.step, offset: h.offset, text: (i) => barText(h.data, i) };
    const kind = el.closest("[data-trend]").dataset.trend;
    const s = drawn();
    if (!s.length) return null;
    const { trend_t: starts, trend_step: step } = s[0].h.data;
    return { u: st.trends[kind], starts, step, offset: s[0].h.offset, text: (i) => {
      const vals = s.map((x) => [x, TRENDS[kind].at(x.m)[i]]).filter(([, v]) => v);
      return `${rangeText(starts[i], starts[i] + step)}: ${vals.map(([x, v]) => `${x.alias} on ${x.h.label} ${TRENDS[kind].text(v.mid)}, ${v.n} answers`).join("; ") || "no answers"}`;
    } };
  }

  function syncSliders() {
    for (const el of root.querySelectorAll(".chart")) {
      const b = buckets(el);
      if (!b || !b.starts.length) {
        setSlider(el, { min: 0, max: 0, now: 0, text: "Nothing to show in this window" });
        continue;
      }
      const t = st.hoverT ?? st.sel?.from;
      const at = t == null ? -1 : bucketAt(b.starts, b.step, t + b.offset);
      const now = at >= 0 ? at : b.starts.length - 1;
      setSlider(el, { min: 0, max: b.starts.length - 1, now, text: b.text(now) });
    }
  }

  function onKey(event) {
    if (event.key === "Escape" && (st.sel || st.zoom || st.iso.host || st.iso.client || st.iso.model)) {
      event.preventDefault();
      if (st.sel) pick(null);
      else if (st.zoom) zoomOut();
      else reset();
      return;
    }
    if (event.ctrlKey || event.metaKey || event.altKey || !event.target.classList?.contains("chart")) return;
    const b = buckets(event.target);
    if (!b?.u || !b.starts.length) return;
    const cur = st.hoverT == null ? -1 : bucketAt(b.starts, b.step, st.hoverT + b.offset);
    const range = (i) => ({ from: b.starts[i] - b.offset, to: b.starts[i] + b.step - b.offset });
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      const i = cur >= 0 ? cur : b.starts.length - 1;
      const r = range(i);
      if (st.sel && st.sel.from <= r.from && st.sel.to >= r.to) zoomTo(st.sel);
      else pick(r);
      return;
    }
    const i = keyIndex(event.key, cur >= 0 ? cur : null, b.starts.length);
    if (i == null) return;
    event.preventDefault();
    b.u.setCursor({ left: b.u.valToPos(b.starts[i] + b.step / 2 - b.offset, "x"), top: 0 });
    if (event.shiftKey) {
      const r = range(i);
      const from = st.sel ?? range(cur >= 0 ? cur : i);
      pick({ from: Math.min(from.from, r.from), to: Math.max(from.to, r.to) });
    }
  }

  // ---- wiring ----

  root.addEventListener("keydown", onKey);
  root.addEventListener("focusout", (event) => {
    if (event.target.classList?.contains("chart")) for (const c of charts()) c.setCursor({ left: -10, top: -10 });
  });
  root.addEventListener("click", (event) => {
    const b = event.target.closest("button");
    if (!b) return;
    const d = b.dataset;
    if (d.metric) {
      st.metric = d.metric;
      paint();
    } else if (d.isoHost) isolate({ host: d.isoHost });
    else if ("isoCwd" in d) isolateClient(d.isoClient, d.isoCwd);
    else if (d.isoClient) isolateClient(d.isoClient);
    else if (d.isoModel) isolate(d.alsoHost ? { model: d.isoModel, host: d.alsoHost } : { model: d.isoModel });
    else if (d.drop === "client") showClient("");
    else if (d.drop === "cwd") showClient(st.iso.client);
    else if (d.drop) isolate({ [d.drop]: st.iso[d.drop] });
    else if (d.events) {
      const h = byName(b.closest("[data-ah]").dataset.ah);
      h.openEvents = h.openEvents === d.events ? "" : d.events;
      paintEvents(h);
    } else if ("moreFolders" in d) {
      const h = byName(b.closest("[data-ah]").dataset.ah);
      if (!h.allFolders.delete(d.moreFolders)) h.allFolders.add(d.moreFolders);
      paintUsers(h);
    } else if ("more" in d) {
      const h = byName(b.closest("[data-ah]").dataset.ah);
      h.allUsers = !h.allUsers;
      paintUsers(h);
    } else if (d.act === "see") toTable();
    else if (d.act === "zoom") zoomTo(st.sel);
    else if (d.act === "reset") {
      reset();
      $(".act-h").focus({ preventScroll: true });
    }
  });
  // The charts are built when they are first on screen and follow their box from then on.
  new ResizeObserver(() => {
    if (!root.clientWidth || !st.hosts.length) return;
    let grown = false;
    for (const [c, el, height] of [...st.hosts.map((h) => [h.chart, h.el.querySelector(".ah-chart"), GPU_HEIGHT]),
      ...["tps", "ttft"].map((k) => [st.trends[k], $(`[data-trend="${k}"] .chart`), TREND_HEIGHT])]) {
      if (!c) grown = true;
      else if (el.clientWidth && c.width !== el.clientWidth) c.setSize({ width: el.clientWidth, height });
    }
    if (grown) paint();
    else for (const h of st.hosts) if (h.el.checkVisibility()) paintEvents(h);
  }).observe(root);

  // clear drops the Hosts and their charts.
  function clear() {
    for (const c of charts()) c.destroy();
    st.trends = { tps: null, ttft: null };
    st.hosts = [];
    st.zoom = st.sel = st.hoverT = st.drill = null;
    st.iso = { host: "", client: "", cwd: null, model: "" };
    st.drillSeq++;
    onDrill(null);
  }

  return {
    heading: () => $(".act-h"),
    clear,
    reset,
    // setHosts names the Hosts to chart: {name, label, peer, chip}, name being what the other calls take. Each is "loading" until host() says otherwise.
    setHosts(hosts) {
      clear();
      st.hosts = hosts.map((h) => ({ state: "loading", offset: 0, mem: DEDICATED, aliases: new Map(), note: "", down: "", ...h,
        data: null, events: [], sample: null, error: "", seq: 0, readAt: 0, busy: false, dirty: false, chart: null, openEvents: "", allUsers: false, allFolders: new Set() }));
      $(".act-hosts").innerHTML = st.hosts.map((h) => hostHTML(h, st.hosts.length > 1)).join("");
      for (const h of st.hosts) h.el = root.querySelector(`[data-ah="${CSS.escape(h.name)}"]`);
      paint();
    },
    // host updates a Host: state ("loading", "ok" or "down"), offset (its clock's, in seconds), mem, aliases (a Map of
    // Deployment names), note and down (HTML said in place of its chart).
    host(name, patch) {
      const h = byName(name);
      if (!h) return;
      Object.assign(h, patch);
      if (h.data) h.patterns = patternsOf(h); // the aliases may have changed
      paint();
    },
    read,
    show,
    fail,
    sample(name, sample) {
      const h = byName(name);
      if (!h) return;
      h.sample = sample;
      if (st.hoverT == null) paintReads(h);
    },
    event(name, e) {
      const h = byName(name);
      if (!h || h.events.some((x) => x.id === e.id)) return;
      h.events.push(eventOf(h, e));
      h.dirty = true;
      paint();
    },
    // touch says a request finished on a Host: its window is read again soon.
    touch(name) {
      const h = byName(name);
      if (h) h.dirty = true;
    },
    // lastSpeed is the newest answer's decode speed of a model on a Host, 0 when there is none in the window.
    lastSpeed: (name, alias) => {
      const h = byName(name);
      return [...(h?.speeds ?? [])].find(([name]) => aliasOn(h)(name) === alias)?.[1] ?? 0;
    },
    // setWindow puts a window on screen and reads it for the Hosts already there. A zoom belongs to the window it was
    // made in.
    setWindow(win) {
      st.win = win;
      st.zoom = st.sel = null;
      unhover();
      reloadAll();
      paint();
      drill();
    },
    restyle: () => charts().forEach((c) => c.redraw(false, true)),
  };
}
