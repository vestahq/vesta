// Captures the screens of the telemetry loop from a dev server started with -fixture trio (this Host, a peer, a Host
// that is down; see AGENTS.md, "Web UI dev server"), 1440 and 390 wide, dark and light.
//   node docs/design/telemetry-loop/capture.mjs PAIR_URL OUT_DIR
// ONLY=name,name and SCHEMES=dark|light limit the run. Screens: fleet (Fleet selected, 1H), telemetry (this Host's own), pools (the Pools view).
import { pathToFileURL } from "node:url";
import { mkdirSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
const [pairURL, out] = process.argv.slice(2);
const pw = process.env.PW_CORE ?? `${homedir()}/.cache/vesta-uicheck/node_modules/playwright-core/index.mjs`;
const cd = `${homedir()}/.cache/ms-playwright`;
const chrome = process.env.CHROME ?? readdirSync(cd).filter((d) => d.startsWith("chromium-")).sort().reverse().map((d) => `${cd}/${d}/chrome-linux64/chrome`)[0];
const { chromium } = await import(pathToFileURL(pw).href);
mkdirSync(out, { recursive: true });
const only = process.env.ONLY?.split(",");
const schemes = (process.env.SCHEMES ?? "dark,light").split(",");
const browser = await chromium.launch({ executablePath: chrome });
const sizes = { desktop: { width: 1440, height: 900 }, phone: { width: 390, height: 844 } };
const base = new URL("/ui/", pairURL).href;

const ctx0 = await browser.newContext({ viewport: sizes.desktop });
const p0 = await ctx0.newPage();
await p0.goto(pairURL);
await p0.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
const state = await ctx0.storageState();
await ctx0.close();

const fleetReady = async (p) => {
  await p.locator("#act-fleet .ah-chart canvas").waitFor({ timeout: 20000 });
  await p.locator("#fr-rows tr").first().waitFor({ timeout: 20000 });
  await p.waitForTimeout(1200);
};
const screens = [
  ["fleet", "#host=fleet", fleetReady],
  ["telemetry", "", async (p) => { await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 20000 }); await p.locator("#req-rows tr").first().waitFor({ timeout: 20000 }); await p.waitForTimeout(1200); }],
  ["pools", "#view=pools", async (p) => { await p.locator("#view-pools .pool").first().waitFor({ timeout: 20000 }); await p.waitForTimeout(600); }],
];
for (const scheme of schemes) for (const [sz, vp] of Object.entries(sizes)) {
  for (const [name, hash, act] of screens) {
    if (only && !only.includes(name)) continue;
    const ctx = await browser.newContext({ storageState: state, viewport: vp, colorScheme: scheme });
    const p = await ctx.newPage();
    await p.goto(base + hash);
    try { await act(p); } catch (e) { console.error(`${name} ${sz} ${scheme}: ${e.message.split("\n")[0]}`); }
    await p.screenshot({ path: `${out}/${name}-${sz}-${scheme}.png`, fullPage: true });
    console.log(`${name}-${sz}-${scheme}`);
    await ctx.close();
  }
}
await browser.close();
