// What the charts share: the event markers and how they group, the text a chart's slider says, the theme's chart colours
// and the shapes that mark a series. The charts themselves are in activity.js. Everything here but the colours and the
// drawing is pure, for jstest.
import { WINDOW_SECONDS, axisLabels, stamp } from "./format.js";

// MARKERS maps event kinds to a shape, fill and palette colour. Other kinds are not drawn.
const MARKERS = {
  requested: { shape: "circle", fill: false, color: "fg2" },
  ready: { shape: "circle", fill: true, color: "success" },
  drained: { shape: "diamond", fill: true, color: "warn" },
  stopped: { shape: "diamond", fill: true, color: "muted" },
  failed: { shape: "triangle", fill: true, color: "danger" },
  claim_started: { shape: "square", fill: true, color: "warn" },
  claim_ended: { shape: "square", fill: false, color: "warn" },
  gpu_lost: { shape: "triangle", fill: true, color: "danger" },
  gpu_back: { shape: "circle", fill: false, color: "success" },
  gpu_unusable: { shape: "triangle", fill: true, color: "danger" },
  gpu_usable: { shape: "circle", fill: false, color: "success" },
};

// claimSpans pairs claim_started with claim_ended; an open claim runs to nowSecValue.
export function claimSpans(events, nowSecValue) {
  const spans = [];
  let open = null;
  for (const ev of events) {
    if (ev.kind === "claim_started" && open === null) {
      open = ev.t;
    } else if (ev.kind === "claim_ended" && open !== null) {
      spans.push({ from: open, to: ev.t });
      open = null;
    }
  }
  if (open !== null) spans.push({ from: open, to: nowSecValue });
  return spans;
}

// markerFor returns the marker spec for an event kind, or null.
export function markerFor(kind) {
  return MARKERS[kind] ?? null;
}

// EVENT_LABELS names each marker kind in words, for the text list of events and the Fleet's too.
const EVENT_LABELS = {
  requested: "Start requested",
  ready: "Ready",
  drained: "Drained",
  stopped: "Stopped",
  failed: "Failure",
  claim_started: "Game started",
  claim_ended: "Game ended",
  gpu_lost: "GPU lost",
  gpu_back: "GPU back",
  gpu_unusable: "GPU unusable",
  gpu_usable: "GPU usable",
};

// A run of failed starts (a Harness retrying a Start that cannot fit, every few seconds) would stack into a band of
// triangles. markerGroups puts each run of GROUP_MIN or more failures with no more than gap seconds between them into
// one group; every other event stays a group of one. A start request that falls inside a failure group is one of its
// retries and is left out.
const GROUPED = new Set(["failed"]);
const GROUP_MIN = 3;

// groupGap is how far apart two failures of one run may be in window win: a hundred and twentieth of the window, 30 s at least.
export const groupGap = (win) => Math.max(30, WINDOW_SECONDS[win] / 120);

export function markerGroups(events, gap) {
  const out = [];
  let run = null; // the open failure group: events of other kinds between its failures do not end it
  for (const ev of events) {
    if (GROUPED.has(ev.kind) && run && ev.t - run.t1 <= gap) {
      run.t1 = ev.t;
      run.n++;
      run.events.push(ev);
      continue;
    }
    const g = { kind: ev.kind, t: ev.t, t0: ev.t, t1: ev.t, n: 1, events: [ev] };
    out.push(g);
    if (GROUPED.has(ev.kind)) run = g;
  }
  // A run of fewer than GROUP_MIN failures is its failures again.
  const spread = out.flatMap((g) => (g.n > 1 && g.n < GROUP_MIN
    ? g.events.map((ev) => ({ kind: ev.kind, t: ev.t, t0: ev.t, t1: ev.t, n: 1, events: [ev] })) : [g]));
  const runs = spread.filter((g) => GROUPED.has(g.kind) && g.n >= GROUP_MIN);
  return spread.filter((g) => !(g.kind === "requested" && runs.some((r) => g.t >= r.t0 - 5 && g.t <= r.t1))).sort((a, b) => a.t0 - b.t0);
}

// groupText says one marker group in words: "36 failures, 00:34 to 00:42: coder-3d, oom".
export function groupText(g, win) {
  const what = g.events.flatMap((e) => [e.deployment, e.cause].filter(Boolean));
  const detail = [...new Set(what)].join(", ");
  const label = EVENT_LABELS[g.kind] ?? g.kind;
  if (g.n === 1) return `${label} ${stamp(g.t, win)}${detail ? `: ${detail}` : ""}`;
  return `${g.n} ${g.kind === "failed" ? "failures" : `${label} events`}, ${stamp(g.t0, win)} to ${stamp(g.t1, win)}${detail ? `: ${detail}` : ""}`;
}

// setSlider writes a sliderState on el, an element with role=slider, touching only what changed.
export function setSlider(el, s) {
  for (const [name, value] of [["aria-valuemin", s.min], ["aria-valuemax", s.max], ["aria-valuenow", s.now], ["aria-valuetext", s.text]]) {
    if (el.getAttribute(name) !== String(value)) el.setAttribute(name, String(value));
  }
}

// setText writes text into el only when it changed, so a screen reader reading it is not cut off.
export function setText(el, text) {
  if (el.textContent !== text) el.textContent = text;
}

// keyIndex is the row a chart key moves to: i is the current row (null for the latest), n the number of rows. Left and
// right step one row, PageUp and PageDown ten, Home and End go to the ends. Null for any other key or no rows.
export function keyIndex(key, i, n) {
  if (n <= 0) return null;
  const last = n - 1;
  const cur = i ?? last;
  switch (key) {
    case "ArrowLeft": return Math.max(0, cur - 1);
    case "ArrowRight": return Math.min(last, cur + 1);
    case "PageUp": return Math.max(0, cur - 10);
    case "PageDown": return Math.min(last, cur + 10);
    case "Home": return 0;
    case "End": return last;
    default: return null;
  }
}

// setHTML writes html into el only when it changed, so a screen reader reading the list is not cut off by the
// refresh every sample brings.
const written = new WeakMap();
export function setHTML(el, html) {
  if (written.get(el) === html) return;
  written.set(el, html);
  el.innerHTML = html;
}

// palette resolves the theme's chart colours.
export function palette() {
  const style = getComputedStyle(document.documentElement);
  const v = (name) => style.getPropertyValue(name).trim();
  return {
    bg: v("--bg"),
    other: v("--series-other"),
    muted: v("--muted"),
    fg2: v("--fg-2"),
    grid: v("--border-soft"),
    warn: v("--warn"),
  };
}

export const mix = (colour, pct) => `color-mix(in oklch, ${colour} ${pct}%, transparent)`;

// axes are a chart's two axes, in the colours of the theme at the time they are drawn. ticks gives the y axis its ticks
// for a top value, label writes one.
export function axes(ticks, label) {
  const base = {
    stroke: () => palette().muted,
    grid: { stroke: () => palette().grid, width: 1 },
    ticks: { stroke: () => palette().grid, width: 1 },
    font: "12px system-ui, sans-serif",
  };
  return [
    { ...base, grid: { show: false }, size: 30, space: 64, values: (u, splits, axis, space, incr) => axisLabels(splits, incr) },
    { ...base, size: 52, splits: (u, axis, lo, hi) => ticks(hi), values: (u, splits) => splits.map(label) },
  ];
}

export function drawShape(ctx, x, y, r, m, colour) {
  ctx.beginPath();
  switch (m.shape) {
    case "circle":
      ctx.arc(x, y, r, 0, Math.PI * 2);
      break;
    case "square":
      ctx.rect(x - r, y - r, 2 * r, 2 * r);
      break;
    case "diamond":
      ctx.moveTo(x, y - 1.3 * r);
      ctx.lineTo(x + 1.3 * r, y);
      ctx.lineTo(x, y + 1.3 * r);
      ctx.lineTo(x - 1.3 * r, y);
      ctx.closePath();
      break;
    case "triangle":
      ctx.moveTo(x, y - 1.2 * r);
      ctx.lineTo(x + 1.2 * r, y + r);
      ctx.lineTo(x - 1.2 * r, y + r);
      ctx.closePath();
      break;
    default:
      return;
  }
  ctx.strokeStyle = colour;
  ctx.lineWidth = 1.5 * (window.devicePixelRatio || 1);
  if (m.fill) {
    ctx.fillStyle = colour;
    ctx.fill();
  }
  ctx.stroke();
}
