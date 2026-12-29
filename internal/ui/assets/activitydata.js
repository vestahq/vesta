// What the Telemetry charts say about a Host's GET /activity reply: who used the GPU, what each bar is made of, and the
// words around them. Pure, for jstest; activity.js draws it.
import { clientLabel, folderName } from "./requests.js";
import { clock, day } from "./format.js";
import { groupText } from "./charts.js";

const HOUR = 3600;

// spanText writes a length of time in the two units a reader needs: "45 s", "15 min", "1 h 30 min", "2 d 3 h".
export function spanText(sec) {
  const s = Math.max(0, Math.round(sec));
  if (s < 60) return `${s} s`;
  const min = Math.round(s / 60);
  if (min < 60) return `${min} min`;
  const two = (n, unit, rest, small) => `${n} ${unit}${rest ? ` ${rest} ${small}` : ""}`;
  if (min < 48 * 60) return two(Math.floor(min / 60), "h", min % 60, "min");
  const h = Math.round(min / 60);
  return two(Math.floor(h / 24), "d", h % 24, "h");
}

// waitText writes a wait: "0.42 s" under a second, "6.2 s" under ten, "24 s", then "1 min 36 s".
export function waitText(sec) {
  if (sec < 1) return `${sec.toFixed(2)} s`;
  if (sec < 9.95) return `${sec.toFixed(1)} s`;
  const s = Math.round(sec);
  if (s < 60) return `${s} s`;
  return s < HOUR ? `${Math.floor(s / 60)} min${s % 60 ? ` ${s % 60} s` : ""}` : spanText(s);
}

// rangeText writes a range of Unix seconds: "28 Dec, 14:00 to 14:15", with the second date when it is another day and
// the seconds when either end is off the minute.
export function rangeText(from, to) {
  const sec = from % 60 !== 0 || to % 60 !== 0;
  const a = day(from * 1000);
  const b = day(to * 1000);
  return `${a}, ${clock(from * 1000, sec)} to ${a === b ? "" : `${b}, `}${clock(to * 1000, sec)}`;
}

// bucketAt is the index of the bucket of starts (ascending, step apart) that t falls in, or -1 outside them.
export function bucketAt(starts, step, t) {
  if (!starts.length) return -1;
  const i = Math.floor((t - starts[0]) / step);
  return i >= 0 && i < starts.length ? i : -1;
}

// users is who the load was for, most first: the reply's users added up per Client, each with its share of the whole
// load, and what no request explains (client "") when there was any. sel, {from, to}, counts only the buckets that start in it; a part
// of the range has no count of requests, so requests is null then. A Client whose sessions said where they run has folders,
// the same split again: {cwd, name, sessions} and the rest, with cwd "" for the requests whose folder is not known.
export function users(data, sel = null) {
  const inSel = (i) => !sel || (data.t[i] >= sel.from && data.t[i] < sel.to);
  const work = (vals) => vals.reduce((s, v, i) => s + (inSel(i) ? (v / 100) * data.sampled[i] : 0), 0);
  const none = () => ({ work: 0, requests: 0, running: 0, deployments: [] });
  const add = (g, u, did) => {
    g.work += did;
    g.requests += u.requests;
    g.running += u.running;
    g.deployments.push(u.deployment);
  };
  const by = new Map();
  for (const u of data.users) {
    const did = sel ? work(u.load) : u.load_s;
    if (sel && !(did > 0)) continue;
    let g = by.get(u.client);
    if (!g) by.set(u.client, (g = { client: u.client, ...clientLabel(u.client), ...none(), from: new Map() }));
    add(g, u, did);
    const cwd = u.cwd || "";
    if (!g.from.has(cwd)) g.from.set(cwd, { cwd, ...none() });
    add(g.from.get(cwd), u, did);
  }
  const list = [...by.values()];
  const outside = sel ? work(data.outside) : data.outside_s;
  if (outside >= 0.5) list.push({ client: "", name: "Outside Vesta", via: "", ...none(), work: outside, from: new Map() });
  const most = (a, b) => b.work - a.work || b.requests - a.requests;
  list.sort(most);
  const total = list.reduce((s, g) => s + g.work, 0);
  const done = (g, known) => ({ ...g, requests: sel || !known ? null : g.requests, share: total > 0 ? g.work / total : 0 });
  const names = folderNames(list.flatMap((g) => [...g.from.keys()]));
  return list.map(({ from, ...g }) => ({
    ...done(g, g.client),
    folders: [...from.keys()].some(Boolean) ? [...from.values()].sort(most).map((f) => ({
      ...done(f, true), name: names.get(f.cwd),
      sessions: sel ? null : data.folders?.find((x) => x.client === g.client && x.cwd === f.cwd)?.sessions ?? null,
    })) : [],
  }));
}

// folderNames gives each folder the name it is shown by: folderName's, or its whole path when two would read the same.
export function folderNames(cwds) {
  const count = new Map();
  const all = new Set(cwds);
  for (const cwd of all) count.set(folderName(cwd), (count.get(folderName(cwd)) || 0) + 1);
  return new Map([...all].map((cwd) => [cwd, count.get(folderName(cwd)) > 1 ? cwd : folderName(cwd)]));
}

// shareText writes a share of the load: "<1%" for one that is there and rounds to none, never "100%" beside another.
export function shareText(share) {
  const p = Math.round(share * 100);
  if (p === 0 && share > 0) return "<1%";
  if (p === 100 && share < 1) return ">99%";
  return `${p}%`;
}

// headline answers the GPU chart's question in a sentence or two. now is the page's time in Unix seconds.
export function headline(data, now) {
  if (!data.sampled_s) return "";
  const out = [];
  if (data.load_s / data.sampled_s < 0.005) out.push(`Idle for the ${spanText(data.sampled_s)} measured.`);
  else {
    out.push(`At work ${Math.max(1, Math.round((data.load_s / data.sampled_s) * 100))}% of the time: ${spanText(data.load_s)} of ${spanText(data.sampled_s)}.`);
    const list = users(data);
    const top = list.find((u) => u.client);
    const from = top?.folders[0];
    const where = from?.cwd && from.work > top.work / 2 ? `, ${from.work > 0.995 * top.work ? "all" : "mostly"} from ${from.name}` : "";
    const who = top && top.work > 0 ? [top.work, `${top.name}${top.via ? ` via ${top.via}` : ""} asked for ${top.share > 0.995 ? "nearly all" : shareText(top.share)} of that${where}.`] : null;
    const other = list.find((u) => !u.client);
    const outside = other && other.share >= 0.1 ? [other.work, `${other.share > 0.995 ? "Nearly all" : shareText(other.share)} of that came from outside Vesta.`] : null;
    out.push(...[who, outside].filter(Boolean).sort((a, b) => b[0] - a[0]).map(([, text]) => text));
  }
  const missing = Math.min(data.to, now) - data.from - data.sampled_s;
  if (missing > Math.max(2 * data.step, 0.03 * (data.to - data.from))) out.push(`No samples for ${spanText(missing)}.`);
  return out.join(" ");
}

// layers is what each bar of a Host's chart is stacked from, bottom first: {alias, vals, dim} per model, then what no
// model explains (outside). metric "load" splits the load, "vram" the memory in GiB; "power" and "temp" are one plain
// layer. iso, {client, cwd, model}, brings what it names to the bottom, whole, and dims the rest; a cwd of null is any
// folder. Values are null where the bucket has no sample.
export function layers(data, metric, aliasOf, iso = {}) {
  const n = data.t.length;
  const gap = (i) => data.load[i] == null;
  const plain = (col) => [{ alias: "", plain: true, dim: false, vals: col }];
  if (metric === "power") return plain(data.power_w);
  if (metric === "temp") return plain(data.temp_c);
  const by = new Map();
  const add = (alias, dim, col, scale = 1) => {
    const key = `${dim}|${alias}`;
    let l = by.get(key);
    if (!l) by.set(key, (l = { alias, dim, vals: Array.from({ length: n }, (_, i) => (gap(i) ? null : 0)) }));
    col.forEach((v, i) => { if (l.vals[i] !== null) l.vals[i] += v * scale; });
  };
  const isolating = Boolean(iso.model || (metric === "load" && iso.client));
  let rest;
  if (metric === "vram") {
    const held = Array(n).fill(0);
    for (const [name, col] of Object.entries(data.held)) {
      const alias = aliasOf(name);
      add(alias, isolating && alias !== iso.model, col, 1 / 1024 ** 3);
      col.forEach((v, i) => { held[i] += v; });
    }
    rest = held.map((v, i) => (gap(i) ? null : Math.max(0, (data.vram_used[i] ?? 0) - v) / 1024 ** 3));
  } else {
    for (const u of data.users) {
      const alias = aliasOf(u.deployment);
      const match = (!iso.client || u.client === iso.client) && (iso.cwd == null || (u.cwd || "") === iso.cwd) && (!iso.model || alias === iso.model);
      add(alias, isolating && !match, u.load);
    }
    rest = data.outside.map((v, i) => (gap(i) ? null : v));
  }
  const some = (l) => l.vals.some((v) => v > 0);
  const out = [...by.values()].filter(some).sort((a, b) => a.dim - b.dim || a.alias.localeCompare(b.alias));
  if (some({ vals: rest })) out.push({ alias: "", outside: true, dim: isolating, vals: rest });
  return out;
}

// ticks are the values an axis marks up to hi: 0 and at most n round steps, of the sizes in steps when given.
export function ticks(hi, n = 4, steps = null) {
  if (!(hi > 0)) return [0];
  let step = steps?.find((s) => hi / s <= n);
  if (!step) {
    const p = 10 ** Math.floor(Math.log10(hi / n));
    step = [1, 2, 5, 10].map((m) => m * p).find((s) => hi / s <= n) ?? 10 * p;
  }
  const out = [];
  for (let v = 0; v <= hi * 1.0001; v += step) out.push(Number(v.toPrecision(12)));
  return out;
}

export const WAIT_STEPS = [0.1, 0.2, 0.5, 1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 1200, 3600];

// waitTop is the top of the first-word chart for a set of per-bucket spreads: room for every median, and for the bands
// of nine buckets in ten. A few answers that waited minutes would else flatten all the others to the floor; a band cut
// off at the top is marked there.
export function waitTop(spreads) {
  if (!spreads.length) return 1;
  const highs = spreads.map((s) => s.high).sort((a, b) => a - b);
  return Math.max(...spreads.map((s) => s.mid), highs[Math.floor((highs.length - 1) * 0.9)], 0.1) * 1.1;
}

// clusterEvents puts marker groups (markerGroups, ascending) that would be drawn less than gap pixels apart into one
// cluster: {x, groups}, x the middle of its first and last. posOf gives a time's x. What a cluster's marker shows is its
// gravest event, top.
const GRAVITY = ["failed", "gpu_lost", "gpu_unusable", "claim_started", "claim_ended", "drained", "stopped", "ready", "requested", "gpu_back", "gpu_usable"];
export function clusterEvents(groups, posOf, gap) {
  const out = [];
  for (const g of groups) {
    const x = posOf((g.t0 + g.t1) / 2);
    const last = out.at(-1);
    if (last && x - last.x < gap) {
      last.groups.push(g);
      last.x1 = x;
      last.x = (last.x0 + x) / 2;
    } else out.push({ x, x0: x, x1: x, groups: [g] });
  }
  return out.map(({ x, groups: gs }) => ({
    x, groups: gs,
    n: gs.reduce((s, g) => s + g.n, 0),
    top: gs.map((g) => g.kind).sort((a, b) => GRAVITY.indexOf(a) - GRAVITY.indexOf(b))[0],
  }));
}

// clusterText says a cluster in words, for its marker's name: the event itself, or how many and between when.
export function clusterText(c, win) {
  if (c.groups.length === 1) return groupText(c.groups[0], win);
  return `${c.n} events, ${rangeText(c.groups[0].t0, c.groups.at(-1).t1)}`;
}

// barText says one bar in words, for the chart's slider value: when, the load with who asked for it, and the rest of
// the readings.
export function barText(data, i) {
  const when = rangeText(data.t[i], data.t[i] + data.step);
  if (data.load[i] == null) return `${when}: no samples`;
  const who = users(data, { from: data.t[i], to: data.t[i] + 1 }).map((u) => `${u.name} ${shareText(u.share)}`).join(", ");
  return `${when}: load ${Math.round(data.load[i])}%${who ? ` (${who})` : ""}, ${Math.round(data.power_w[i])} W, ${Math.round(data.temp_c[i])} °C, ` +
    `${(data.vram_used[i] / 1024 ** 3).toFixed(1)} GiB held`;
}

// mergeProviders adds up the Provider models of several Hosts' replies ([host, providers]), busiest first. A median
// cannot be added up, so a model two Hosts called shows the busier one's.
export function mergeProviders(lists) {
  const by = new Map();
  for (const [host, list] of lists) {
    for (const p of list) {
      const g = by.get(p.recipe);
      if (!g) by.set(p.recipe, { ...p, most: p.calls, hosts: [host] });
      else {
        if (p.calls > g.most) [g.ttft, g.most] = [p.ttft, p.calls];
        for (const k of ["calls", "failed", "tokens_in", "tokens_out"]) g[k] += p[k];
        g.hosts.push(host);
      }
    }
  }
  return [...by.values()].sort((a, b) => b.calls - a.calls || a.recipe.localeCompare(b.recipe));
}
