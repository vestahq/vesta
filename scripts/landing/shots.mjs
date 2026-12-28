// Captures the web UI screenshots the landing page shows (site/assets/*-demo.png) from the isolated dev server
// (internal/ui/devserver), the same way and with the same steps as the docs' shots (docs-site/scripts/shots.mjs):
// real pages, fake engines, no GPU, never the real config, Berth or ports 7700 and 18200.
//
// Usage, from the repo root (needs Go, and playwright-core with a Chromium, the same ones scripts/uicheck.sh uses):
//
//   node scripts/landing/shots.mjs [fleet|models|games|keep ...]
//
// All four without names. Light theme. fleet and models are whole pages 1440 px wide at 1x; games and keep are crops of
// the rail, games at 2x. The page sets each image's size in site/index.html
// (width and height, the demo's --ar and the guided crops of fleet-demo.png): when a capture changes size, change them.
import { spawnSync } from "node:child_process";
import { mkdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { devserver, chromium, freeRange, playwrightCore, shots } from "../../docs-site/scripts/shots.mjs";
import { repo } from "../../docs-site/scripts/sync.mjs";

const out = resolve(repo, "site/assets");
// What each image is: the docs shot whose steps it takes, the server (its pixel density), and whether it is the whole
// page or the rail crop the steps return.
const images = {
  fleet: { shot: "fleet", server: "main", keep: "page" },
  models: { shot: "models", server: "main", keep: "page" },
  games: { shot: "games", server: "claim", keep: "crop" },
  keep: { shot: "keep", server: "main", keep: "crop" },
};

const names = process.argv.slice(2).length ? process.argv.slice(2) : Object.keys(images);
const unknown = names.filter((n) => !(n in images));
if (unknown.length) {
  console.error(`landing shots: no image ${unknown.join(", ")}; known: ${Object.keys(images).join(", ")}`);
  process.exit(2);
}

const { chromium: pw } = await import(pathToFileURL(playwrightCore()).href);
const tmp = join(tmpdir(), "vesta-landing-shots");
rmSync(tmp, { recursive: true, force: true });
const bin = join(tmp, "vesta-devserver");
if (spawnSync("go", ["build", "-tags", "uidev", "-o", bin, "./internal/ui/devserver"], { cwd: repo, stdio: "inherit" }).status !== 0) {
  console.error("landing shots: go build of the dev server failed");
  process.exit(1);
}
const base = await freeRange();
const servers = {};
const browser = await pw.launch({ executablePath: chromium() });
try {
  const wanted = names.map((n) => images[n]);
  // The claim server's fake game takes the cards 15 s after boot and keeps them for 10 minutes.
  if (wanted.some((i) => i.server === "main")) servers.main = await devserver(bin, base);
  if (wanted.some((i) => i.server === "claim")) servers.claim = await devserver(bin, base + 50, ["-claim-at", "15s", "-claim-for", "10m"]);
  // One page per server: a pairing URL works once. The claim server's images are at 2x, the main one's at 1x.
  const pages = {};
  for (const [server, srv] of Object.entries(servers)) {
    const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: server === "claim" ? 2 : 1, colorScheme: "light", reducedMotion: "reduce" });
    const page = await ctx.newPage();
    page.on("dialog", (d) => d.accept());
    await page.goto(srv.url);
    await page.locator("#app-view").waitFor({ state: "visible", timeout: 15_000 });
    await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15_000 });
    pages[server] = page;
  }
  mkdirSync(out, { recursive: true });
  for (const name of names) {
    const img = images[name];
    const page = pages[img.server];
    await page.setViewportSize({ width: 1440, height: 900 });
    const shot = shots[img.shot];
    const clip = await shot.run(page);
    await page.locator("#toast.show").waitFor({ state: "hidden", timeout: 15_000 });
    await page.evaluate(() => document.activeElement?.blur());
    // The whole page in a window as tall as the page, so the rail (which scrolls on its own) shows in full; the top
    // window grows from the page's start, not from where a pick scrolled it.
    await page.evaluate(() => scrollTo(0, 0));
    if (img.keep === "page") await page.setViewportSize({ width: 1440, height: await page.evaluate(() => document.documentElement.scrollHeight) });
    await page.waitForTimeout(400);
    const path = join(out, `${name}-demo.png`);
    await page.screenshot({ path, ...(img.keep === "crop" ? { clip, fullPage: true } : { fullPage: img.keep === "page" }) });
    console.log(`landing shot ${name}: ${path}`);
    if (shot.after) await shot.after(page);
  }
} finally {
  await browser.close();
  await Promise.all(Object.values(servers).map((s) => s.stop()));
  rmSync(tmp, { recursive: true, force: true });
}
