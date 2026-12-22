// Exports the mockups (src/b.html) as PNGs:
//   node docs/design/pool-editor/export.mjs   -> docs/design/pool-editor/SCREEN-{desktop,phone}-{dark,light}.png
// Needs playwright-core and Chromium like scripts/uicheck.sh (PW_CORE, CHROME override the defaults).
import { pathToFileURL } from "node:url";
import { readdirSync } from "node:fs";
import { homedir } from "node:os";
import path from "node:path";
const here = path.dirname(new URL(import.meta.url).pathname);
const pw = process.env.PW_CORE ?? `${homedir()}/.cache/vesta-uicheck/node_modules/playwright-core/index.mjs`;
const cd = `${homedir()}/.cache/ms-playwright`;
const chrome = process.env.CHROME ?? readdirSync(cd).filter((d) => d.startsWith("chromium-")).sort().reverse().map((d) => `${cd}/${d}/chrome-linux64/chrome`)[0];
const { chromium } = await import(pathToFileURL(pw).href);
export const screens = ["default", "whatif", "edit", "replay", "popover"];
const sizes = { desktop: { width: 1440, height: 900 }, phone: { width: 390, height: 844 } };
const browser = await chromium.launch({ executablePath: chrome });
for (const theme of ["dark", "light"]) for (const [sz, vp] of Object.entries(sizes)) {
  const ctx = await browser.newContext({ viewport: vp, colorScheme: theme, reducedMotion: "reduce" });
  const p = await ctx.newPage();
  const errors = [];
  p.on("pageerror", (e) => errors.push(String(e)));
  for (const s of screens) {
    await p.goto(pathToFileURL(path.join(here, "src", "b.html")).href + `?screen=${s}&theme=${theme}`);
    await p.waitForTimeout(600);
    await p.screenshot({ path: path.join(here, `${s}-${sz}-${theme}.png`), fullPage: true });
  }
  if (errors.length) console.error(theme, sz, errors);
  await ctx.close();
}
await browser.close();
