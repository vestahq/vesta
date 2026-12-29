#!/usr/bin/env node
// Landing page pipeline. Run from the repo root:
//   node scripts/landing/landing.mjs refresh            rewrite data blocks from real vesta output (guarded)
//   node scripts/landing/landing.mjs check              privacy, house words, data consistency, links, layout
//   node scripts/landing/landing.mjs od --brief FILE    run an OpenDesign iteration on cfg.od.host over the page
//   node scripts/landing/landing.mjs deploy             check, then publish the committed site/ and the docs under /docs to Cloudflare Pages
import { spawn, spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import { hostname, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { lint } from "../../docs-site/scripts/textlint.mjs";

const here = dirname(fileURLToPath(import.meta.url));
// config.json is public; config.local.json (gitignored) holds the real Host names, their addresses and aliases
// (`source`, `aliases`, `addresses`, `od`), which only the owner's clone has.
const local = join(here, "config.local.json");
const cfg = { ...JSON.parse(readFileSync(join(here, "config.json"), "utf8")), ...(existsSync(local) ? JSON.parse(readFileSync(local, "utf8")) : {}) };
const page = resolve(cfg.page);
const site = dirname(page);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const esc = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const unesc = (s) => s.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&amp;/g, "&");
const reEsc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

// ── Hostnames ───────────────────────────────────────────────
function redact(text) {
  let out = text;
  for (const [addr, host] of Object.entries(cfg.addresses)) out = out.split(addr).join(host);
  for (const [host, alias] of Object.entries(cfg.aliases)) out = out.split(host).join(alias);
  return out;
}

// Tables (ps, host ls): cut each row at the header's column starts, redact every cell, and lay the table out again
// with vesta's two-space padding, so a shorter alias or hostname keeps the columns aligned.
function retable(lines) {
  const starts = [...lines[0].matchAll(/\S+/g)].map((m) => m.index);
  const rows = lines.map((l) => starts.map((s, i) => redact(l.slice(s, starts[i + 1]).trim())));
  const widths = starts.map((_, i) => Math.max(...rows.map((r) => r[i].length)));
  return rows.map((r) => r.map((c, i) => (i < r.length - 1 ? c.padEnd(widths[i] + 2) : c)).join("").trimEnd());
}

// ── vesta output: guard and render ───────────────────────────
const kinds = {
  ps: {
    table: true,
    presentable: (lines) => lines.slice(1).some((l) => l.split(/\s+/)[1] === "ready") || "no Deployment is ready",
    render: (lines) => [
      `<span class="dim">${esc(lines[0])}</span>`,
      ...lines.slice(1).map((l) => {
        const [, name, state, rest] = l.match(/^(\S+\s+)(\S+)(.*)$/);
        return `<span class="c">${esc(name)}</span><span class="${state === "ready" ? "ok" : "dim"}">${esc(state)}</span><span class="c">${esc(rest)}</span>`;
      }),
    ],
  },
  // fit prints its verdict on the first line and the evidence on indented lines below it (wrapped at 119 columns).
  fit: {
    presentable: (lines) => /fits: yes/.test(lines[0]) || `"${lines[0].match(/fits: \S+/)?.[0]}"`,
    render: (lines) => {
      const m = lines[0].match(/^(.*?)(fits: \S+)(.*)$/);
      if (!m) throw new Error(`vesta fit: unexpected format: ${lines[0]}`);
      const [, a, fits, b] = m;
      return [
        `<span class="c">${esc(a)}</span><span class="${fits === "fits: yes" ? "ok" : "c"}">${esc(fits)}</span><span class="c">${esc(b)}</span>`,
        ...lines.slice(1).map((l) => `<span class="dim">${esc(l)}</span>`),
      ];
    },
  },
  // clients check groups its findings under "host NAME" and "client NAME (HARNESS)" lines and ends with the counts.
  clients: {
    presentable: (lines) =>
      (/^\d+ ok, 0 warn, 0 error$/.test(lines.at(-1)) && lines.every((l) => !/^\s+(warn|error)\s/.test(l))) || "not every check is ok",
    render: (lines) => lines.map((l) => {
      const m = l.match(/^(\s+)(ok)(\s.*)$/);
      if (m) return `${m[1]}<span class="ok">${m[2]}</span>${esc(m[3])}`;
      return `<span class="${/^\d+ ok,/.test(l) ? "dim" : "c"}">${esc(l)}</span>`;
    }),
  },
  host: {
    table: true,
    presentable: (lines) => (lines.length > 1 && lines.slice(1).every((l) => /\sup$/.test(l))) || "not every Host is up",
    render: (lines) => [
      `<span class="dim">${esc(lines[0])}</span>`,
      ...lines.slice(1).map((l) => {
        const [, rest, state] = l.match(/^(.*?)(\S+)$/);
        return `<span class="c">${esc(rest)}</span><span class="${state === "up" ? "ok" : "c"}">${esc(state)}</span>`;
      }),
    ],
  },
};

function vesta(args) {
  const cmd = hostname() === cfg.source ? ["vesta", args] : ["ssh", ["-o", "BatchMode=yes", cfg.source, "vesta", ...args]];
  const r = spawnSync(cmd[0], cmd[1], { encoding: "utf8", timeout: 60_000 });
  if (r.error) throw r.error;
  if (!r.stdout.trim()) throw new Error(`vesta ${args.join(" ")}: no output (exit ${r.status}): ${r.stderr.trim()}`);
  return r.stdout;
}

// ── Page structure ──────────────────────────────────────────
const preRe = (id) => new RegExp(`(<pre\\b[^>]*\\bdata-vesta-cmd="${reEsc(id)}"[^>]*>)([\\s\\S]*?)(</pre>)`, "g");

function preText(html, id) {
  const all = [...html.matchAll(preRe(id))];
  if (all.length !== 1) throw new Error(`expected one <pre data-vesta-cmd="${id}">, found ${all.length}`);
  return unesc(all[0][2].replace(/<[^>]*>/g, "")).split("\n").slice(1).join("\n");
}

function fitFields(text) {
  const card = text.match(/\s\S+-(\d+)gb\s/)?.[1];
  const sizes = text.match(/vram (\S+) GiB\s+ram (\S+) GiB\s+disk (\S+) GiB/);
  const runs = text.match(/(\d+) runs?\b/)?.[1];
  const load = text.match(/median load (\d+(?:\.\d+)?)s/)?.[1];
  if (!card || !sizes || !runs || !load) throw new Error(`cannot read fields from vesta fit output: ${text}`);
  const [, vram, ram, disk] = sizes;
  return { vram, ram, disk, runs, load, card, left: (Number(card) - Number(vram)).toFixed(1) };
}

// ── Replay speeds ───────────────────────────────────────────
// A Replay on the page writes a fixed answer at the decode speed Vesta measured for a model on the source Host: the
// median over the last 30 days that the web UI's Models view shows. The figures are data-vesta fields named
// "<id>.<field>", which the page's script reads; they come from `vesta metrics`, not from the page's pre blocks, so
// sync keeps them as they are and only refresh writes them.
const MIN_SPEED_RUNS = 20;
const speedIds = Object.keys(cfg.speeds ?? {});

function speedFields(id, alias) {
  const host = cfg.aliases[cfg.source];
  if (!host) return `no alias for the source Host in config.local.json, so the page cannot name where ${id} was measured`;
  const recipe = JSON.parse(vesta(["--json", "fit", alias])).recipe;
  const s = JSON.parse(vesta(["--json", "metrics", "--since", "30d"])).speeds?.[recipe];
  if (!s || s.runs < MIN_SPEED_RUNS || !(s.decode_tps > 0)) return `${recipe} has fewer than ${MIN_SPEED_RUNS} answers in the last 30 days`;
  const day = new Date(s.last).toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric" });
  return {
    [`${id}.decode`]: s.decode_tps.toFixed(1),
    [`${id}.ttft`]: (s.ttft_ms / 1000).toFixed(2),
    [`${id}.runs`]: s.runs.toLocaleString("en-US"),
    [`${id}.last`]: day,
    [`${id}.host`]: host,
  };
}

// Derive every data-vesta field and the vesta-vars style from the page's own pre blocks. fresh holds speed fields
// refresh has just read; the others keep the page's value.
function sync(html, fresh = {}) {
  const values = { host: cfg.aliases[cfg.source], ...fresh };
  const vars = [];
  for (const [id, args] of Object.entries(cfg.blocks)) {
    if (args[0] !== "fit") continue;
    const f = fitFields(preText(html, id));
    for (const [k, v] of Object.entries(f)) values[`${id}.${k}`] = v;
    vars.push(`--${id}-vram: ${f.vram}; --${id}-card: ${f.card};`);
  }
  let out = html.replace(/(<(\w+)\b[^>]*\bdata-vesta="([^"]+)"[^>]*>)([^<]*)(<\/\2>)/g, (all, open, _tag, key, _text, close) => {
    if (!(key in values)) {
      if (speedIds.some((id) => key.startsWith(`${id}.`))) return all;
      throw new Error(`unknown data-vesta field "${key}"`);
    }
    return open + esc(values[key]) + close;
  });
  const style = `<style id="vesta-vars">:root { ${vars.join(" ")} }</style>`;
  if (!/<style id="vesta-vars">[^<]*<\/style>/.test(out)) throw new Error('missing <style id="vesta-vars">');
  out = out.replace(/<style id="vesta-vars">[^<]*<\/style>/, style);
  return out;
}

// ── refresh ─────────────────────────────────────────────────
function refresh() {
  let html = readFileSync(page, "utf8");
  for (const [id, args] of Object.entries(cfg.blocks)) {
    const kind = kinds[args[0]];
    const raw = vesta(args).trimEnd().split("\n");
    const lines = kind.table ? retable(raw) : raw.map(redact);
    const ok = kind.presentable(lines);
    if (ok !== true) { console.log(`kept     ${id}: ${ok}; the page keeps its previous capture`); continue; }
    preText(html, id); // exactly one block
    const body = [`<span class="p">$ </span><span class="c">vesta ${esc(args.join(" "))}</span>`, ...kind.render(lines)].join("\n");
    const next = html.replace(preRe(id), (_, open, _body, close) => open + body + close);
    console.log(`${next === html ? "same   " : "updated"}  ${id}`);
    html = next;
  }
  let fresh = {};
  for (const [id, alias] of Object.entries(cfg.speeds ?? {})) {
    const f = speedFields(id, alias);
    if (typeof f === "string") { console.log(`kept     ${id}: ${f}; the page keeps its previous figures`); continue; }
    console.log(`read     ${id}: ${f[`${id}.decode`]} tok/s`);
    fresh = { ...fresh, ...f };
  }
  writeFileSync(page, sync(html, fresh));
}

// ── check ───────────────────────────────────────────────────
function siteFiles(dir) {
  return readdirSync(dir).flatMap((n) => statSync(join(dir, n)).isDirectory() ? siteFiles(join(dir, n)) : [join(dir, n)]);
}

async function chromeWidths(file, widths) {
  const bin = process.env.CHROME || ["google-chrome-stable", "chromium", "google-chrome"].find((b) => spawnSync("which", [b]).status === 0);
  if (!bin) throw new Error("no Chrome or Chromium found; set CHROME");
  const dir = mkdtempSync(join(tmpdir(), "landing-chrome-"));
  const proc = spawn(bin, ["--headless=new", "--no-first-run", "--no-default-browser-check", "--disable-gpu", "--hide-scrollbars",
    `--user-data-dir=${dir}`, "--remote-debugging-port=0", "about:blank"], { stdio: "ignore" });
  try {
    const portFile = join(dir, "DevToolsActivePort");
    for (let i = 0; i < 100 && !existsSync(portFile); i++) await sleep(100);
    const port = readFileSync(portFile, "utf8").split("\n")[0];
    const target = (await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()).find((t) => t.type === "page");
    const ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
    let seq = 0;
    const pending = new Map();
    ws.onmessage = (ev) => {
      const m = JSON.parse(ev.data);
      const p = pending.get(m.id);
      if (!p) return;
      pending.delete(m.id);
      m.error ? p.rej(new Error(m.error.message)) : p.res(m.result);
    };
    const send = (method, params = {}) => new Promise((res, rej) => {
      const id = ++seq;
      pending.set(id, { res, rej });
      ws.send(JSON.stringify({ id, method, params }));
    });
    const evaluate = async (expression) => (await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true })).result.value;
    const url = pathToFileURL(file).href;
    const out = {};
    for (const width of widths) {
      await send("Emulation.setDeviceMetricsOverride", { width, height: 800, deviceScaleFactor: 1, mobile: width < 600 });
      await send("Page.navigate", { url });
      for (let i = 0; i < 100 && (await evaluate(`location.href === ${JSON.stringify(url)} && document.readyState`)) !== "complete"; i++) await sleep(100);
      await evaluate("document.fonts.ready.then(() => true)");
      out[width] = await evaluate("document.documentElement.scrollWidth");
    }
    ws.close();
    return out;
  } finally {
    await new Promise((r) => { proc.once("exit", r); proc.kill(); });
    rmSync(dir, { recursive: true, force: true });
  }
}

async function check() {
  const html = readFileSync(page, "utf8");
  const failures = [];

  const forbidden = [...cfg.private, ...Object.keys(cfg.aliases), ...Object.keys(cfg.addresses), "gtrias", "genartr"];
  for (const f of siteFiles(site)) {
    const text = readFileSync(f, "utf8").toLowerCase();
    for (const s of forbidden) if (text.includes(s.toLowerCase())) failures.push(`private: "${s}" appears in ${f}`);
  }

  failures.push(...lint("site/index.html", html).map((p) => `words: ${p}`));

  try {
    if (sync(html) !== html) failures.push("data: [data-vesta] fields or #vesta-vars disagree with the pre blocks; run refresh");
  } catch (e) { failures.push(`data: ${e.message}`); }

  for (const id of speedIds) {
    const field = (name) => html.match(new RegExp(`data-vesta="${reEsc(`${id}.${name}`)}"[^>]*>([^<]*)<`))?.[1];
    if (!(Number(field("decode")) > 0) || !(Number(field("ttft")) >= 0) || !field("runs") || !field("last") || !field("host")) {
      failures.push(`replay: the page lacks a decode speed, first token time, run count, day or Host for ${id}; run refresh`);
    }
  }

  const preconnect = new Set([...html.matchAll(/<link[^>]*rel="preconnect"[^>]*>/g)].map((m) => m[0].match(/href="([^"]+)"/)?.[1]));
  const urls = new Set([...html.matchAll(/(?:href|src)="(https?:\/\/[^"]+)"|url\("(https?:\/\/[^"]+)"\)/g)].map((m) => m[1] ?? m[2]).filter((u) => !preconnect.has(u)));
  await Promise.all([...urls].map(async (u) => {
    try {
      const r = await fetch(u, { redirect: "follow", signal: AbortSignal.timeout(20_000), headers: { "user-agent": "Mozilla/5.0 vesta-landing-check" } });
      if (r.status >= 400) failures.push(`link: ${r.status} ${u}`);
    } catch (e) { failures.push(`link: ${e.cause?.code ?? e.message} ${u}`); }
  }));

  // Local files the page names must exist under site/ (images, downloads). docs/ is the docs site, and llms.txt and
  // llms-full.txt are its own, which assemble.mjs puts there; the docs build checks them.
  for (const [, ref] of html.matchAll(/(?:href|src)="(?!https?:|data:|mailto:|#)([^"#?]+)/g)) {
    if (/^\/?(docs\/|llms(-full)?\.txt$)/.test(ref)) continue;
    if (!existsSync(join(site, ref))) failures.push(`asset: ${ref} is not in ${site}`);
  }

  const widths = await chromeWidths(page, cfg.widths);
  for (const [w, sw] of Object.entries(widths)) if (sw > Number(w)) failures.push(`layout: ${sw}px wide at a ${w}px viewport`);

  console.log(`checked ${urls.size} links, widths ${Object.entries(widths).map(([w, s]) => `${w}:${s}`).join(" ")}`);
  for (const f of failures) console.log(`FAIL ${f}`);
  if (failures.length) process.exit(1);
  console.log("check ok");
}

// ── od ──────────────────────────────────────────────────────
// OpenDesign runs on cfg.od.host: reach it over SSH, or directly when this already is that Host.
const q = (s) => `'${s.replace(/'/g, `'\\''`)}'`;
const onOdHost = hostname() === cfg.od?.host;
function remote(script, input) {
  const prelude = `set -e; P=$(pgrep -f '^(/usr/bin/)?node /usr/lib/open-design/apps/daemon' | head -1); T=$(tr '\\0' '\\n' </proc/$P/environ | sed -n 's/^OD_API_TOKEN=//p'); api() { curl -sS -m60 -H "Authorization: Bearer $T" -H 'Content-Type: application/json' "$@"; }; U=${q(cfg.od.daemon)};`;
  const [bin, args] = onOdHost ? ["bash", ["-c", prelude + script]] : ["ssh", ["-o", "BatchMode=yes", cfg.od.host, `bash -c ${q(prelude + script)}`]];
  const r = spawnSync(bin, args, { input, encoding: "utf8", timeout: 120_000 });
  if (r.status !== 0) throw new Error(`${onOdHost ? "bash" : `ssh ${cfg.od.host}`}: ${r.stderr.trim() || r.stdout.trim()}`);
  return r.stdout;
}
// Copy a file to (put) or from (get) a path on the OpenDesign Host.
function transfer(direction, localPath, odPath) {
  if (onOdHost) return direction === "put" ? copyFileSync(localPath, odPath) : copyFileSync(odPath, localPath);
  const [from, to] = direction === "put" ? [localPath, `${cfg.od.host}:${odPath}`] : [`${cfg.od.host}:${odPath}`, localPath];
  const r = spawnSync("scp", ["-q", "-o", "BatchMode=yes", from, to], { encoding: "utf8" });
  if (r.status !== 0) throw new Error(`scp ${from} ${to}: ${r.stderr.trim()}`);
}

async function od(briefPath) {
  if (!briefPath) throw new Error("usage: od --brief FILE");
  const message = `${readFileSync(briefPath, "utf8").trim()}\n\n${readFileSync(join(here, "od-constraints.md"), "utf8")}`;
  const project = JSON.parse(remote(`api "$U/api/projects/${cfg.od.project}"`));
  const dir = project.resolvedDir;
  if (!dir) throw new Error(`OpenDesign project ${cfg.od.project} not found: ${JSON.stringify(project)}`);
  transfer("put", page, `${dir}/index.html`);
  const body = JSON.stringify({ projectId: cfg.od.project, clientRequestId: randomUUID(), message, currentPrompt: message, agentId: cfg.od.agent, skillId: cfg.od.skill });
  const started = JSON.parse(remote(`api -X POST --data-binary @- "$U/api/runs"`, body));
  const runId = started.runId ?? started.id ?? started.run?.id;
  if (!runId) throw new Error(`run did not start: ${JSON.stringify(started)}`);
  console.log(`run ${runId} started in ${cfg.od.project}`);
  for (let i = 0; ; i++) {
    if (i > 135) throw new Error(`run ${runId} still running after 45 minutes`);
    await sleep(20_000);
    const s = JSON.parse(remote(`api "$U/api/runs/${runId}"`));
    const status = (s.run ?? s).status;
    if (["succeeded", "completed", "done"].includes(status)) break;
    if (["failed", "cancelled", "error"].includes(status)) throw new Error(`run ${runId} ${status}`);
  }
  transfer("get", page, `${dir}/index.html`);
  console.log(spawnSync("git", ["diff", "--stat", "--", site], { encoding: "utf8" }).stdout.trim() || "no changes");
}

// ── deploy ──────────────────────────────────────────────────
// getvesta.app serves the landing page (site/) and, under /docs, the documentation (docs-site/, with pages built from
// CONTEXT.md, the ADRs and the agent skill). A Pages deployment replaces everything, so both are always published
// together from one assembled directory.
const docsSources = [site, "docs-site", "README.md", "CONTEXT.md", "docs/adr", "skills", "scripts/landing/config.json"];

async function deploy() {
  await check();
  const dirty = spawnSync("git", ["status", "--porcelain", "--", ...docsSources], { encoding: "utf8" }).stdout.trim();
  if (dirty) throw new Error(`commit these first; deploys publish committed pages only:\n${dirty}`);
  const head = spawnSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).stdout.trim();
  const subject = spawnSync("git", ["log", "-1", "--format=%s", "--", ...docsSources], { encoding: "utf8" }).stdout.trim();
  const out = mkdtempSync(join(tmpdir(), "vesta-pages-"));
  try {
    const built = spawnSync("node", [resolve("docs-site/scripts/assemble.mjs"), out], { stdio: "inherit" });
    if (built.status !== 0) throw new Error("assembling the landing page and the docs failed");
    const r = spawnSync("npx", ["-y", "wrangler@latest", "pages", "deploy", out, "--project-name", cfg.pages.project,
      "--branch", cfg.pages.branch, "--commit-hash", head, "--commit-message", subject],
      { stdio: "inherit", env: { ...process.env, CLOUDFLARE_ACCOUNT_ID: cfg.pages.account } });
    if (r.status !== 0) throw new Error("wrangler pages deploy failed");
  } finally {
    rmSync(out, { recursive: true, force: true });
  }
  const want = readFileSync(page, "utf8");
  const docsUrl = new URL("docs/", cfg.pages.url).href;
  for (let i = 0; i < 36; i++) {
    const got = await fetch(cfg.pages.url, { cache: "no-store" }).then((r) => r.text()).catch(() => "");
    const docs = await fetch(docsUrl, { cache: "no-store" }).then((r) => (r.ok ? r.text() : "")).catch(() => "");
    if (got === want && docs.includes("Vesta documentation")) {
      console.log(`live: ${cfg.pages.url} serves ${cfg.page} and ${docsUrl} the docs at ${head.slice(0, 7)}`);
      return;
    }
    await sleep(5_000);
  }
  throw new Error(`${cfg.pages.url} and ${docsUrl} do not serve the deployed pages after 3 minutes`);
}

const [cmd, ...rest] = process.argv.slice(2);
const commands = { refresh, check, deploy, od: () => od(rest.includes("--brief") ? rest[rest.indexOf("--brief") + 1] : undefined) };
if (!commands[cmd]) {
  console.error("usage: landing.mjs refresh | check | od --brief FILE | deploy");
  process.exit(2);
}
try {
  await commands[cmd]();
} catch (e) {
  console.error(`landing ${cmd}: ${e.message}`);
  process.exit(1);
}
