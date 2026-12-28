// Captures the web UI screenshots the docs show (public/shots/*.png) from the isolated dev server
// (internal/ui/devserver) with its demo data, the way the landing page's screenshots are made: real pages, fake engines,
// no GPU, never the real config, Berth or ports 7700 and 18200.
//
// Usage, from the repo root (needs Go, and playwright-core with a Chromium, the same ones scripts/uicheck.sh uses):
//
//   node docs-site/scripts/shots.mjs [NAME...]
//
// Without names it captures every shot below; with names, only those. PW_CORE (playwright-core's index.mjs) and CHROME
// (a Chromium binary) default to ~/.cache/vesta-uicheck's playwright-core and the newest ~/.cache/ms-playwright
// chromium, as in scripts/uicheck.sh. The dev servers listen on the first free range of 100 ports from 19400.
//
// Each shot is a light-theme capture at twice the pixel density (the docs show it at half its pixels), cropped to what
// its page explains. A page names a shot in README.md (`![alt](docs-site/public/shots/NAME.png)`); scripts/sync.mjs
// fails the build when the file is missing, and scripts/check-dist.mjs when a built page names an image it lacks.
import { spawn, spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { homedir, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { repo, shotsDir } from "./sync.mjs";

export const viewport = { width: 1440, height: 900 };
const scale = 2;

// ── setup ───────────────────────────────────────────────────

export function playwrightCore() {
  if (process.env.PW_CORE) return process.env.PW_CORE;
  const cache = process.env.XDG_CACHE_HOME || join(homedir(), ".cache");
  for (const p of ["/tmp/uicheck/node_modules/playwright-core/index.mjs", join(cache, "vesta-uicheck/node_modules/playwright-core/index.mjs")]) {
    if (existsSync(p)) return p;
  }
  throw new Error("no playwright-core: run scripts/uicheck.sh once (it installs one) or set PW_CORE");
}

export function chromium() {
  if (process.env.CHROME) return process.env.CHROME;
  const root = join(homedir(), ".cache/ms-playwright");
  const dirs = existsSync(root) ? readdirSync(root).filter((d) => d.startsWith("chromium-")) : [];
  dirs.sort((a, b) => Number(b.split("-")[1]) - Number(a.split("-")[1]));
  for (const d of dirs) {
    for (const c of ["chrome-linux64/chrome", "chrome-linux/chrome"]) if (existsSync(join(root, d, c))) return join(root, d, c);
  }
  throw new Error("no Chromium under ~/.cache/ms-playwright; set CHROME");
}

const portFree = (port) =>
  new Promise((res) => {
    const s = createServer();
    s.once("error", () => res(false));
    s.listen(port, "127.0.0.1", () => s.close(() => res(true)));
  });

export async function freeRange() {
  for (let p = 19400; p < 65000; p += 100) {
    if (p <= 18200 && p + 99 >= 18200) continue;
    let ok = true;
    for (let q = p; q < p + 100 && ok; q++) ok = await portFree(q);
    if (ok) return p;
  }
  throw new Error("no free range of 100 ports from 19400");
}

/** Starts one dev server and resolves with its pairing URL and a stop function. */
export function devserver(bin, port, args = []) {
  const proc = spawn(bin, ["-addr", `127.0.0.1:${port}`, ...args], { stdio: ["ignore", "pipe", "pipe"] });
  let log = "";
  return new Promise((res, rej) => {
    const timer = setTimeout(() => rej(new Error(`dev server on ${port} printed no pairing URL in 30 s:\n${log}`)), 30_000);
    const seen = (chunk) => {
      log += chunk;
      const url = /http:\/\/\S+/.exec(log)?.[0];
      if (!url) return;
      clearTimeout(timer);
      res({ url, stop: () => new Promise((r) => (proc.exitCode !== null ? r() : (proc.once("exit", r), proc.kill("SIGTERM")))) });
    };
    proc.stdout.on("data", seen);
    proc.stderr.on("data", seen);
    proc.once("exit", (code) => rej(new Error(`dev server on ${port} exited ${code}:\n${log}`)));
  });
}

// ── the shots ───────────────────────────────────────────────

const card = (page, alias) => page.locator(`article.model[data-alias="${alias}"]`);
export const settle = (page, ms = 600) => page.waitForTimeout(ms);
const startModel = async (page, alias) => {
  if (await card(page, alias).getByText("Running", { exact: true }).isVisible()) return;
  await page.click(`[data-act="up"][data-model="${alias}"]`);
  await card(page, alias).getByText("Running", { exact: true }).waitFor({ timeout: 30_000 });
};
const stopModel = async (page, alias) => {
  await page.click(`[data-act="down"][data-model="${alias}"]`);
  await card(page, alias).getByText("Stopped", { exact: true }).waitFor({ timeout: 30_000 });
};
export const view = async (page, name) => {
  await page.click(`[data-view="${name}"]`);
  await page.locator(`#view-${name}`).waitFor({ state: "visible", timeout: 10_000 });
};
export const pick = async (page, model) => {
  await page.click(`#mlist [data-pick="${model}"]`);
  await page.locator(`#mlist [data-pick="${model}"][aria-pressed="true"]`).waitFor({ timeout: 10_000 });
};
/** The rectangle around several elements in page coordinates, padded, for a crop of part of the page. */
export async function around(page, selectors, pad = 16) {
  const boxes = [];
  for (const s of selectors) {
    boxes.push(await page.locator(s).first().evaluate((el) => {
      const r = el.getBoundingClientRect();
      return { x: r.x + scrollX, y: r.y + scrollY, width: r.width, height: r.height };
    }));
  }
  const x = Math.max(0, Math.min(...boxes.map((b) => b.x)) - pad);
  const y = Math.max(0, Math.min(...boxes.map((b) => b.y)) - pad);
  const right = Math.max(...boxes.map((b) => b.x + b.width)) + pad;
  const bottom = Math.max(...boxes.map((b) => b.y + b.height)) + pad;
  return { x, y, width: right - x, height: bottom - y };
}

/**
 * Every shot: the dev server it needs ("main", or "claim" for the one whose fake game takes the cards), what to do on
 * the page, and what to keep (a clip rectangle, or nothing for the viewport).
 */
export const shots = {
  // Web UI: the Telemetry view with a model running and a day of use on the charts.
  telemetry: {
    server: "week",
    async run(page) {
      await page.click('[data-win="24h"]');
      await startModel(page, "inkling");
      await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15_000 });
      await settle(page, 3000);
    },
    after: (page) => stopModel(page, "inkling"),
  },
  // Start and stop: a unit outside vesta pinned from the rail (vesta keep).
  keep: {
    async run(page) {
      await page.click('[data-act="keep"][data-unit="idol-demo.service"]');
      await page.waitForSelector('[data-act="keep"][data-unit="idol-demo.service"][aria-pressed="true"]', { timeout: 10_000 });
      await page.locator("#banner").getByText("Card kept for idol-demo").waitFor({ timeout: 10_000 });
      await settle(page);
      return around(page, ["#banner", "#units-sec"]);
    },
    after: async (page) => {
      await page.click('[data-act="keep"][data-unit="idol-demo.service"]');
      await page.locator("#banner").waitFor({ state: "hidden", timeout: 10_000 });
    },
  },
  // Choose a model: the Models view, one model's recipes on every Host.
  models: {
    async run(page) {
      await view(page, "models");
      await pick(page, "inkling-2-mini");
      await settle(page);
    },
  },
  // Install a recipe: a recipe this Host never installed says Not installed, has an Install button and no Start.
  "not-installed": {
    async run(page) {
      await view(page, "models");
      await pick(page, "atlas-120b");
      const nix = page.locator('tr.rrow[data-recipe="dev/atlas-120b.fake.128k.nix"]');
      await nix.locator("[data-launch]").click();
      await page.locator("p.rinstall").first().waitFor({ timeout: 10_000 });
      await settle(page);
      const row = 'tr.rrow[data-recipe="dev/atlas-120b.fake.128k.nix"]';
      return around(page, [row, `${row} + tr.rlaunch`], 0);
    },
  },
  // Drafts: the editor on the inkling template, a changed setting and the launch it renders.
  drafts: {
    async run(page) {
      await view(page, "models");
      await pick(page, "inkling-2-mini");
      await page.locator('[data-edit="dev/inkling-2-mini.dev.256k"]').click();
      await page.locator('input[data-key="ctx"]').fill("131072");
      await page.locator("[data-variant]").fill("short");
      await page.locator("#pv-path").getByText("inkling-2-mini.fake.128k.short.json").waitFor({ timeout: 10_000 });
      await page.locator("#editor").evaluate((el) => el.scrollIntoView({ block: "start" }));
      await settle(page);
      return around(page, ["#editor"], 12);
    },
  },
  // Join a Fleet: the Host switcher open on this Host's page.
  "host-switch": {
    async run(page) {
      await page.click("#hostbtn");
      await page.locator(".hopt[data-host=\"fleet\"]").waitFor({ timeout: 10_000 });
      await settle(page);
      return around(page, ["#hostsw", "#hostlist"], 16);
    },
    after: (page) => page.keyboard.press("Escape"),
  },
  // Join a Fleet: the Fleet view, every Host's telemetry together.
  fleet: {
    server: "week",
    async run(page) {
      await page.goto(new URL("/ui/#host=fleet", page.url()).href);
      await page.locator("#host").getByText(/Fleet/).waitFor({ timeout: 15_000 });
      await page.locator('[data-ah="dev-peer"] canvas').first().waitFor({ timeout: 15_000 });
      await settle(page, 2500);
    },
  },
  // Pools: the Pools view, the scenario bar above each Pool drawn as a graph of where a request goes, and who sends to them.
  pools: {
    async run(page) {
      await view(page, "pools");
      await page.locator("#pool-auto .pg").waitFor({ timeout: 15_000 });
      await settle(page, 2000);
      return around(page, [".pg-scenario", "#pool-auto"], 5);
    },
    after: async (page) => {
      await page.click('[data-view="telemetry"]');
      await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15_000 });
    },
  },
  // Pools: a recent request replayed on the Pool: the graph lights the path it takes now and Then vs now sets it against the record.
  "pools-replay": {
    async run(page) {
      await view(page, "pools");
      await page.locator("#pool-auto .pg").waitFor({ timeout: 15_000 });
      await page.locator("#pool-auto [data-replay]").first().click();
      await page.locator("#pool-auto .pg-vs").getByText(/now/i).first().waitFor({ timeout: 15_000 });
      await settle(page, 2000);
      return around(page, ["#pool-auto"], 12);
    },
    after: async (page) => {
      await page.locator("#pool-auto [data-replay-back]").first().click();
      await settle(page, 500);
    },
  },
  // Pools: editing in place: auto with its first member moved down, the step Strategy on, the check clean and the one-line diff.
  "pools-edit": {
    async run(page) {
      await view(page, "pools");
      await page.locator("#pool-auto [data-edit-start]").click();
      await page.locator("#pool-auto .pg-drag").first().waitFor({ timeout: 10_000 });
      await page.locator("#pool-auto .pg-node").nth(0).locator("[data-move='1']").click();
      await page.locator("#pool-auto [data-edit-step='on']").click();
      await page.waitForFunction(() => document.querySelector("#pool-auto .pe-check")?.dataset.check === "valid", null, { timeout: 15_000 });
      await page.locator("#pool-auto .pe-details summary").click();
      await settle(page, 1500);
      return around(page, ["#pool-auto"], 12);
    },
  },
  // Pools: the same edit saved: the Hosts' strip, each one on the commit, waiting for it, or not answering.
  "pools-saved": {
    async run(page) {
      await page.locator("#pool-auto [data-edit-save]").click();
      await page.locator("#pool-auto .pe-rollout li").nth(1).waitFor({ timeout: 15_000 });
      await settle(page, 2500);
      return around(page, ["#pool-auto"], 12);
    },
    after: async (page) => {
      await page.click('[data-view="telemetry"]');
      await page.locator("#vram-chart canvas").waitFor({ timeout: 15_000 });
    },
  },
  // Plans, Roles and Auditions: the Roles view, Plans and Roles.
  roles: {
    async run(page) {
      await view(page, "roles");
      await settle(page, 1500);
      // The Plans and Roles cards; the Evidence card below them has its own shot.
      return around(page, ['section[aria-labelledby="plans-h"]', 'section[aria-labelledby="roles-h"]'], 12);
    },
  },
  // Exams: the Roles view's Evidence card, a candidate's Exam results per Role and a run that just finished.
  evidence: {
    async run(page) {
      await view(page, "roles");
      await page.locator("#evidence .ev-table").first().waitFor({ timeout: 15_000 });
      await page.click("#evidence .ev-form > summary");
      await page.selectOption("#ev-role", "task");
      await page.fill("#ev-candidate", "qwen4");
      await page.fill("#ev-judge", "anthropic/claude-sonnet-5-5");
      await page.fill("#ev-attempts", "1");
      await page.check("#ev-confirm");
      await page.click("#ev-go");
      await page.locator(".ev-run .tag", { hasText: "done" }).waitFor({ timeout: 60_000 });
      await settle(page, 600);
      return around(page, ["#evidence"], 12);
    },
  },
  // Plans, Roles and Auditions: the Exams view after adding a commit with a check to the Exam main.
  exams: {
    async run(page) {
      await view(page, "exams");
      await page.locator('.exam[data-exam="main"]').waitFor({ timeout: 15_000 });
      await page.click("#view-exams button[data-add]");
      await page.locator("#exam-add-form").waitFor({ timeout: 10_000 });
      await page.fill("#ex-commit", "HEAD~1");
      await page.fill("#ex-check", "grep -q fixed src.txt");
      await page.click("#exam-add-go");
      await page.locator("#exam-added").getByText("now version 3").waitFor({ timeout: 30_000 });
      await page.locator("#toast.show").waitFor({ state: "hidden", timeout: 15_000 });
      await settle(page);
      return around(page, ["#view-exams"], 12);
    },
    after: (page) => page.click('[data-view="telemetry"]'),
  },
  // Web UI: a Host that has served nothing (the dev server's -fixture empty): the Get started card, its second step with
  // the suggested model and the Install and start button.
  "get-started": {
    server: "empty",
    async run(page) {
      await page.locator("#getstarted .gs-step.now").waitFor({ timeout: 15_000 });
      await settle(page, 1000);
      return around(page, ["#getstarted"], 12);
    },
  },
  // Web UI: nvidia-smi cannot start NVML (the dev server's -gpu unusable): the banner says no card can be used and
  // why, with the two versions and the fix.
  unusable: {
    server: "unusable",
    async run(page) {
      await page.locator("#banner").getByText("GPU unusable").waitFor({ timeout: 30_000 });
      await settle(page, 1500);
      return around(page, [".side .brand", "#free-note"]);
    },
  },
  // Web UI: a game took the cards through a Berth claim (the dev server's fake one, steam-game); starts wait until it
  // ends.
  games: {
    server: "claim",
    async run(page) {
      await page.locator("#banner").getByText(/GPU held by/).waitFor({ timeout: 60_000 });
      await settle(page, 3000);
      return around(page, [".side .brand", "#free-note"]);
    },
  },
};

// ── main ────────────────────────────────────────────────────

async function capture(names) {
  const { chromium: pw } = await import(pathToFileURL(playwrightCore()).href);
  // A fixed path: a recipe's launch shows the fake engine's command, and a shot should not change with the temp name.
  const tmp = join(tmpdir(), "vesta-demo");
  rmSync(tmp, { recursive: true, force: true });
  const bin = join(tmp, "vesta-devserver");
  const built = spawnSync("go", ["build", "-tags", "uidev", "-o", bin, "./internal/ui/devserver"], { cwd: repo, stdio: "inherit" });
  if (built.status !== 0) throw new Error("go build of the dev server failed");
  const base = await freeRange();
  const servers = {};
  const browser = await pw.launch({ executablePath: chromium() });
  try {
    const needs = new Set(names.map((n) => shots[n].server ?? "main"));
    // The claim server's fake game takes the cards 15 s after boot and keeps them for 10 minutes.
    if (needs.has("main")) servers.main = await devserver(bin, base);
    if (needs.has("empty")) servers.empty = await devserver(bin, base + 40, ["-fixture", "empty"]);
    if (needs.has("week")) servers.week = await devserver(bin, base + 60, ["-week"]);
    if (needs.has("unusable")) servers.unusable = await devserver(bin, base + 80, ["-gpu", "unusable"]);
    if (needs.has("claim")) servers.claim = await devserver(bin, base + 50, ["-claim-at", "15s", "-claim-for", "10m"]);
    const pages = {};
    for (const [name, srv] of Object.entries(servers)) {
      const ctx = await browser.newContext({ viewport, deviceScaleFactor: scale, colorScheme: "light", reducedMotion: "reduce" });
      const page = await ctx.newPage();
      page.on("dialog", (d) => d.accept());
      await page.goto(srv.url);
      await page.locator("#app-view").waitFor({ state: "visible", timeout: 15_000 });
      await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15_000 });
      pages[name] = page;
    }
    mkdirSync(shotsDir, { recursive: true });
    for (const name of names) {
      const shot = shots[name];
      const page = pages[shot.server ?? "main"];
      const keep = await shot.run(page);
      await page.locator("#toast.show").waitFor({ state: "hidden", timeout: 15_000 }); // no toast left over from a step
      await page.evaluate(() => document.activeElement?.blur()); // and no focus ring
      const path = join(shotsDir, `${name}.png`);
      await page.screenshot({ path, clip: keep ?? undefined, fullPage: Boolean(keep) });
      console.log(`shot ${name}: ${path}`);
      if (shot.after) await shot.after(page);
    }
  } finally {
    await browser.close();
    await Promise.all(Object.values(servers).map((s) => s.stop()));
    rmSync(tmp, { recursive: true, force: true });
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const names = process.argv.slice(2);
  const unknown = names.filter((n) => !(n in shots));
  if (unknown.length) {
    console.error(`shots: no shot ${unknown.join(", ")}; known: ${Object.keys(shots).join(", ")}`);
    process.exit(2);
  }
  try {
    await capture(names.length ? names : Object.keys(shots));
  } catch (e) {
    console.error(`shots: ${e.message}`);
    process.exit(1);
  }
}
