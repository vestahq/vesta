// The canvas side of the Telemetry charts (activity.js): the bars of a Host's chart, the lines and bands of the trends, and
// the fade over what is not picked. Each draws on a uPlot, which brings the scales and the axes.
import { colorOf } from "./colors.js";
import { drawShape, mix, palette } from "./charts.js";

// pattern fills a model's bars on a canvas so two models are told apart without their colours: the first of a chart is
// plain, the others are hatched. The swatches of the legend carry the same pattern (style.css, .pat-N).
const tiles = new Map();
function pattern(ctx, colour, kind) {
  if (kind === 0) return colour;
  const dpr = window.devicePixelRatio || 1;
  const key = `${colour}|${kind}|${dpr}`;
  if (!tiles.has(key)) {
    const size = Math.round(6 * dpr);
    const c = document.createElement("canvas");
    c.width = c.height = size;
    const g = c.getContext("2d");
    g.fillStyle = mix(colour, kind === "out" ? 22 : 42);
    g.fillRect(0, 0, size, size);
    g.strokeStyle = g.fillStyle = colour;
    g.lineWidth = 1.6 * dpr;
    const line = (x0, y0, x1, y1) => { g.beginPath(); g.moveTo(x0, y0); g.lineTo(x1, y1); g.stroke(); };
    if (kind === 1 || kind === "out") for (const d of [-size, 0, size]) line(d, size, d + size, 0);
    else if (kind === 2) line(0, size / 2, size, size / 2);
    else { g.beginPath(); g.arc(size / 2, size / 2, 1.6 * dpr, 0, 7); g.fill(); }
    tiles.set(key, c);
  }
  return ctx.createPattern(tiles.get(key), "repeat");
}

// drawPicked fades what is outside sel, the picked bars, {from, to}; null for none.
export function drawPicked(u, sel) {
  if (!sel) return;
  const { ctx, bbox } = u;
  const x = (t) => Math.min(Math.max(u.valToPos(t, "x", true), bbox.left), bbox.left + bbox.width);
  const [a, b] = [x(sel.from), x(sel.to)];
  const p = palette();
  ctx.save();
  ctx.fillStyle = mix(p.bg, 60);
  ctx.fillRect(bbox.left, bbox.top, a - bbox.left, bbox.height);
  ctx.fillRect(b, bbox.top, bbox.left + bbox.width - b, bbox.height);
  ctx.fillStyle = p.fg2;
  const w = window.devicePixelRatio || 1;
  ctx.fillRect(Math.round(a) - w, bbox.top, w, bbox.height);
  ctx.fillRect(Math.round(b), bbox.top, w, bbox.height);
  ctx.restore();
}

function clip(u, fn) {
  const { ctx, bbox } = u;
  ctx.save();
  ctx.beginPath();
  ctx.rect(bbox.left, bbox.top, bbox.width, bbox.height);
  ctx.clip();
  fn(ctx, bbox, window.devicePixelRatio || 1);
  ctx.restore();
}

// drawBars draws a Host's bars: the layers stacked, a line on the floor for an idle bucket, and hatching where there
// is no sample, so neither reads as the other. A game's hold on the card (games, spans of page time) is a tint behind
// them. d is the Host's reply, offset its clock's, stack its layers (activitydata.js), patterns each model's by alias, and
// total the line of what the card has, null for none.
export function drawBars(u, { d, offset, stack, patterns, games, total }) {
  clip(u, (ctx, bbox, dpr) => {
    const p = palette();
    const x = (t) => Math.round(u.valToPos(t - offset, "x", true));
    const y = (v) => u.valToPos(v, "y", true);
    const floor = bbox.top + bbox.height;
    for (const s of games) {
      const [a, b] = [u.valToPos(s.from, "x", true), u.valToPos(s.to, "x", true)];
      ctx.fillStyle = mix(p.warn, 16);
      ctx.fillRect(a, bbox.top, b - a, bbox.height);
    }
    const now = Date.now() / 1000 + offset;
    const fills = stack.map((l) => (l.plain ? p.fg2 : l.outside ? pattern(ctx, p.other, "out") : pattern(ctx, colorOf(l.alias), patterns.get(l.alias) ?? 0)));
    for (let i = 0; i < d.t.length; i++) {
      const x0 = x(d.t[i]);
      const x1 = x(d.t[i] + d.step);
      const gap = x1 - x0 > 5 * dpr ? dpr : 0;
      if (d.load[i] == null) {
        if (d.t[i] >= now) continue; // not yet
        ctx.fillStyle = pattern(ctx, mix(p.muted, 22), "out");
        ctx.fillRect(x0, bbox.top, x1 - x0, bbox.height);
        continue;
      }
      ctx.fillStyle = mix(p.muted, 60);
      ctx.fillRect(x0, floor - 1.5 * dpr, x1 - x0 - gap, 1.5 * dpr);
      let base = 0;
      stack.forEach((l, k) => {
        const v = l.vals[i];
        if (!(v > 0)) return;
        const top = y(base + v);
        ctx.globalAlpha = l.dim ? 0.2 : l.plain ? 0.75 : 1;
        ctx.fillStyle = fills[k];
        ctx.fillRect(x0, top, x1 - x0 - gap, y(base) - top);
        base += v;
      });
      ctx.globalAlpha = 1;
    }
    if (total != null) {
      ctx.strokeStyle = p.muted;
      ctx.lineWidth = dpr;
      ctx.setLineDash([6 * dpr, 4 * dpr]);
      ctx.beginPath();
      ctx.moveTo(bbox.left, y(total));
      ctx.lineTo(bbox.left + bbox.width, y(total));
      ctx.stroke();
    }
  });
}

// drawTrend draws each series' median as a line with a mark per bucket, over the band of the middle half of its
// answers. A bucket with no answer breaks the line. list is the series ({h, m, alias, shape}), atOf gives a model's
// spreads per bucket, and banded is false to leave the bands out.
export function drawTrend(u, { list, atOf, banded }) {
  clip(u, (ctx, bbox, dpr) => {
    const top = u.scales.y.max;
    for (const { h, m, alias, shape } of list) {
      const colour = colorOf(alias);
      const { trend_t: t, trend_step: step } = h.data;
      const at = atOf(m);
      const x = (i) => u.valToPos(t[i] + step / 2 - h.offset, "x", true);
      const y = (v) => u.valToPos(Math.min(v, top * 2), "y", true);
      const half = (x(1) - x(0)) * 0.18 || 4 * dpr;
      for (let i = 0; i < at.length; i++) {
        if (!at[i]) continue;
        let j = i;
        while (at[j + 1]) j++;
        if (banded) {
          ctx.fillStyle = mix(colour, 22);
          ctx.beginPath();
          const xs = i === j ? [[x(i) - half, i], [x(i) + half, i]] : Array.from({ length: j - i + 1 }, (_, k) => [x(i + k), i + k]);
          xs.forEach(([px, k], n) => (n ? ctx.lineTo(px, y(at[k].high)) : ctx.moveTo(px, y(at[k].high))));
          xs.toReversed().forEach(([px, k]) => ctx.lineTo(px, y(at[k].low)));
          ctx.fill();
          for (let k = i; k <= j; k++) {
            if (at[k].high > top) drawShape(ctx, x(k), bbox.top + 5 * dpr, 2.5 * dpr, { shape: "triangle", fill: true }, mix(colour, 70));
          }
        }
        ctx.strokeStyle = colour;
        ctx.lineWidth = 2 * dpr;
        ctx.lineJoin = "round";
        ctx.beginPath();
        for (let k = i; k <= j; k++) (k === i ? ctx.moveTo(x(k), y(at[k].mid)) : ctx.lineTo(x(k), y(at[k].mid)));
        ctx.stroke();
        for (let k = i; k <= j; k++) drawShape(ctx, x(k), y(at[k].mid), 2.75 * dpr, { shape, fill: true }, colour);
        i = j;
      }
    }
  });
}
