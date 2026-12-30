// Browser check for the Vesta web UI against the uidev dev server (internal/ui/devserver).
//
// Usage:
//   PW_CORE=<abs path to playwright-core's index.mjs> CHROME=<chromium binary> \
//     node check.mjs '<pair URL the dev server prints>' [out-dir] [--empty URL] [--nogpu URL] [--single URL] [--mac URL] [--unusable URL] [--berth URL] [--foreign URL]
//
// --empty, --nogpu and --single are the pair URLs of dev servers started with -fixture empty, -fixture nogpu and
// -fixture single (one Host with a model to install and nothing else, the same without a GPU, one Host with no peers);
// each gets a first-run pass of its own. --unusable is a dev server
// started with -fixture single -gpu unusable (nvidia-smi cannot start NVML): the rail says so and a start is refused.
// --berth is a dev server started with -fixture single -berth down: the rail says Berth is stopped, and its Start button
// brings the banner down. scripts/uicheck.sh starts them all.
//
// It pairs a browser, checks the page, drives Start, Stop and a failing Start, checks the Models view (sort presets,
// recipes across the fake Fleet, an unreachable peer, a frozen launch), edits the inkling template (preview, Save and
// Start, Stop, Delete), then writes screenshots of both views at 1280x800 (Deck) and 390x844 (phone), dark and light.
// It exits 1 when any check fails.
import { mkdir } from "node:fs/promises";
import path from "node:path";
import { pathToFileURL } from "node:url";

const coreFile = process.env.PW_CORE;
const chromeFile = process.env.CHROME;
const args = process.argv.slice(2);
const flagURLs = {};
for (const name of ["empty", "nogpu", "single", "mac", "unusable", "berth", "foreign"]) {
  const i = args.indexOf(`--${name}`);
  if (i >= 0) flagURLs[name] = args.splice(i, 2)[1];
}
const [pairURL, outDir = "/tmp/vesta-ui"] = args;
if (!coreFile || !chromeFile || !pairURL) {
  console.error("usage: PW_CORE=<playwright-core index.mjs> CHROME=<chromium> node check.mjs <pair-url> [out-dir]");
  process.exit(2);
}
const { chromium } = await import(pathToFileURL(coreFile).href);
const base = new URL("/ui/", pairURL).href;
const failures = [];
const pageErrors = [];

function check(ok, what) {
  console.log(`${ok ? "ok  " : "FAIL"} ${what}`);
  if (!ok) failures.push(what);
}

const card = (page, alias) => page.locator(`article.model[data-alias="${alias}"]`);

// pickHost picks a Host in the switcher. With four Hosts it is one button that opens a list.
// openPairwise opens the Roles view's collapsed Audition section, where the Judge buttons are.
async function openPairwise(page) {
  if ((await page.locator("details.pairwise[open]").count()) === 0) await page.click("details.pairwise > summary");
}

async function pickHost(page, name) {
  if (await page.locator("#hostbtn").isVisible()) await page.click("#hostbtn");
  await page.click(`.hopt[data-host="${name}"]`);
}

const browser = await chromium.launch({ executablePath: chromeFile });

// charts drives the Telemetry charts of one Host: what they say, the crosshair through all of them, a pick that lists
// its requests, a zoom by dragging, a Client alone, the events of a marker, and the way back from each, with the mouse
// and the keyboard.
async function charts(p) {
  const root = p.locator("#act-host");
  const text = (sel) => root.locator(sel).first().textContent();
  const slider = (sel = ".ah-chart") => root.locator(sel).evaluate((el) => ({ now: Number(el.getAttribute("aria-valuenow")), max: Number(el.getAttribute("aria-valuemax")), text: el.getAttribute("aria-valuetext") }));
  const table = () => p.evaluate(() => ({ head: document.getElementById("req-h").textContent, line: document.getElementById("req-drill").hidden ? "" : document.getElementById("req-drill").textContent, rows: document.querySelectorAll("#req-rows tr").length }));
  const settled = () => p.waitForFunction(() => !/Reading/.test(document.querySelector("#act-host .act-bar").textContent) && !document.querySelector('#act-host [aria-busy="true"]'), null, { timeout: 10000 });
  check(/^At work \d+% of the time: .* asked for .* of that[,.]/.test(await text(".ah-say")), `the GPU chart answers its question in words (${await text(".ah-say")})`);
  const names = await root.locator(".ah-users .au-name").allTextContents();
  check(names.includes("dev-browser") && (names.includes("Outside Vesta") || (await root.locator("[data-more]").count()) > 0), `it lists who used the GPU (${names.join(", ")})`);

  // The keyboard: the arrows move the crosshair, the tooltip and every chart's readings.
  await root.locator(".ah-chart").focus();
  await p.keyboard.press("ArrowLeft");
  await p.keyboard.press("ArrowLeft");
  const moved = await slider();
  check(moved.max > 30 && moved.now === moved.max - 2 && /load \d+%|no samples/.test(moved.text), `the arrow keys walk the bars, each said in words (${moved.text})`);
  check(!(await root.locator(".ah-body .tip").isHidden()) && (await text(".ah-when")) !== "Now", "the tooltip and the readings follow");
  check(/then$/.test(await text('[data-trend="tps"] .tile-t')), "and so do the readings of the other charts");
  await p.waitForTimeout(4500);
  check((await slider()).text === moved.text, "a focused chart keeps its place while samples arrive");
  await p.keyboard.press("Enter");
  await settled();
  let t = await table();
  check(t.head === "Requests behind the charts" && t.line.includes(moved.text.split(":").slice(0, 3).join(":")), `Enter lists the requests of the bar (${t.line})`);
  await p.keyboard.press("Shift+ArrowLeft");
  await settled();
  check(/2 min/.test(await text(".act-range")), `Shift and an arrow take in the next bar (${await text(".act-range")})`);
  await p.keyboard.press("Escape");
  check((await table()).head === "Recent requests", "Escape brings the newest requests back");
  await p.keyboard.press("Tab");
  check((await root.locator(".ah-body .tip").isHidden()) && (await text(".ah-when")) === "Now", "leaving the chart takes its crosshair away");

  // The mouse: a press picks a bar, a drag zooms, and one button goes back.
  const box = await root.locator(".ah-chart .u-over").boundingBox();
  const at = (f) => [box.x + box.width * f, box.y + box.height / 2];
  await p.mouse.click(...at(0.7));
  await settled();
  t = await table();
  check(t.rows > 0 && /\d+ requests?/.test(t.line) && (await text(".ah-users h3")) === "Who used it then", `a press on a bar lists who used it and its requests (${t.line})`);
  await p.mouse.click(...at(0.7));
  check((await table()).head === "Recent requests", "a second press lets it go");
  await p.mouse.move(...at(0.55));
  await p.mouse.down();
  await p.mouse.move(...at(0.65), { steps: 4 });
  await p.mouse.move(...at(0.8), { steps: 4 });
  await p.mouse.up();
  await settled();
  check((await text(".act-range")).startsWith("Zoomed to") && /Each bar is (10|15|30) s/.test(await text(".act-about")), `a drag zooms in, with finer bars (${await text(".act-range")}; ${await text(".act-about")})`);
  await root.locator(".act-reset").click();
  await settled();
  check((await root.locator(".act-hint").count()) === 1 && /Each bar is 1 min/.test(await text(".act-about")), "Back to 1 h zooms out");

  // A Client alone: the rest of the load fades, the trends and the table are its own.
  const answers = () => text('[data-trend="tps"] [data-iso-model="inkling"] .tile-t');
  const all = await answers();
  const client = root.locator('[data-iso-client="dev-browser"]');
  await client.click();
  await settled();
  await p.waitForFunction((was) => document.querySelector('#act-host [data-trend="tps"] [data-iso-model="inkling"] .tile-t').textContent !== was, all, { timeout: 5000 }).catch(() => {});
  t = await table();
  const clients = await p.locator("#req-rows .c-client").allTextContents();
  check((await client.getAttribute("aria-pressed")) === "true" && (await answers()) !== all && clients.length > 0 && clients.every((c) => c === "dev-browser"),
    `a Client alone has its own trends and requests (${all} / ${await answers()}; ${t.line})`);
  await root.locator('[data-drop="client"]').click();
  await settled();

  // A folder of omp's alone, and back to all of omp with a second press.
  const folder = root.locator('[data-iso-client="omp"][data-iso-cwd^="/"]').first();
  const path = await folder.getAttribute("data-iso-cwd");
  await folder.click();
  await settled();
  const from = await p.locator("#req-rows .c-client .folder").evaluateAll((list) => list.map((el) => el.title.split("\n")[0]));
  t = await table();
  check((await folder.getAttribute("aria-pressed")) === "true" && from.length === t.rows && t.rows > 0 && from.every((f) => f === path),
    `a folder alone lists the requests of its sessions (${t.line})`);
  await folder.click();
  await settled();
  check((await root.locator('[data-drop="cwd"]').count()) === 0 && (await root.locator('[data-iso-client="omp"]').first().getAttribute("aria-pressed")) === "true", "a second press shows the whole Client");
  await root.locator('[data-drop="client"]').click();
  await settled();

  // The metric and the events.
  await root.locator('[data-metric="vram"]').click();
  check((await text(".act-about")).startsWith("Memory held, not work"), "the memory reading shows the memory instead");
  await root.locator('[data-metric="load"]').click();
  const mark = root.locator(".ev-mark").last();
  await mark.click();
  check((await root.locator(".ah-events li").count()) > 0 && (await root.locator('.ev-mark[aria-expanded="true"]').count()) === 1, "a marker opens into its events");
  await root.locator('.ev-mark[aria-expanded="true"]').click();
  check(await root.locator(".ah-events").isHidden(), "and closes again");
}

// getStarted checks the Get started card of the empty fixture and drives its one button: the four steps with the first
// one done, the suggestion, the command to copy; Install and start follows the install, starts the model, and the card
// goes away with the first request the model answers.
async function getStarted(p, shot) {
  const card = p.locator("#getstarted");
  await card.waitFor({ state: "visible", timeout: 10000 });
  const steps = await card.locator(".gs-step").evaluateAll((els) => els.map((e) => [e.dataset.step, e.classList.contains("done")]));
  check(JSON.stringify(steps) === JSON.stringify([["host", true], ["model", false], ["tool", false], ["request", false]]),
    `empty: Get started has its four steps, the Host healthy first (got ${JSON.stringify(steps)})`);
  const text = (await card.textContent()) ?? "";
  check(text.includes("starter-4b") && text.includes("3.0 GiB to download") && text.includes("74 tok/s") && text.includes("vesta try"),
    "empty: the model step names the suggestion, its download and its proven speed, and the command that does the same");
  check(text.includes("1 worth fixing") && text.includes("omp, claude-code") && text.includes("vesta connect"),
    "empty: the Host step counts what doctor wants fixed and the tool step names the tools found and the command");
  await shot("get-started-deck-dark");
  await card.locator("[data-gs-install]").click();
  await card.locator('[data-step="model"]').getByText("Building the engine").waitFor({ timeout: 10000 });
  await card.locator('[data-step="model"]').getByText("Installed. Starting the model").waitFor({ timeout: 20000 });
  await p.locator("#req-rows tr").first().waitFor({ timeout: 45000 });
  await card.waitFor({ state: "hidden", timeout: 30000 });
  check(true, "empty: Install and start installs and starts the model, and the card goes away with the first request");
  await p.reload();
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.waitForTimeout(500);
  check(await card.isHidden(), "empty: the card stays away after a reload");
}

// noGPU checks the nogpu fixture's Telemetry: no memory meter, no Free the GPU, no GPU chart, a note instead, and the
// Get started card saying what stops the Host; Dismiss removes it for good.
async function noGPU(p, shot) {
  for (const id of ["#meter-panel", "#free-wrap", "#act-host .act-gpu", "#rail-vram"]) {
    check(await p.locator(id).isHidden(), `nogpu: ${id} is not shown on a Host without a GPU`);
  }
  check(((await p.textContent("#host-kind")) ?? "").includes("This Host has no GPU"), "nogpu: the rail says the Host has no GPU");
  const card = p.locator("#getstarted");
  await card.waitFor({ state: "visible", timeout: 10000 });
  const host = (await card.locator('[data-step="host"]').textContent()) ?? "";
  check(!(await card.locator('[data-step="host"].done').count()) && host.includes("no GPU can be read here") && host.includes("Fix: install the NVIDIA driver"),
    "nogpu: the Host step lists the blocking finding with its fix");
  check(((await card.locator('[data-step="model"]').textContent()) ?? "").includes("No recipe qualifies as a first model"),
    "nogpu: the model step says no recipe qualifies");
  await shot("get-started-nogpu-deck-dark");
  await card.locator("[data-gs-dismiss]").click();
  check(await card.isHidden(), "nogpu: Dismiss hides the card");
  await p.reload();
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.waitForTimeout(500);
  check(await card.isHidden(), "nogpu: a dismissed card stays dismissed after a reload");
}

// firstRun checks the dev server started with -fixture kind ("empty", "nogpu" or "single") through its pair URL: one Host
// and no peers say how to add one and refuse #host=fleet in words; the empty one shows the Get started card, installs
// and starts its model from it; the nogpu one has no memory meter, no Free the GPU and a Models list that says why it is
// empty; the single one lists its own models and no peer's.
async function firstRun(kind, url) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
  const p = await ctx.newPage();
  p.on("pageerror", (e) => pageErrors.push(String(e)));
  p.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) pageErrors.push(m.text());
  });
  const own = new URL("/ui/", url).href;
  const shot = (name) => p.screenshot({ path: path.join(outDir, `${kind}-${name}.png`), fullPage: true });
  await p.goto(url);
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.locator("#hostnote").waitFor({ state: "visible", timeout: 10000 });
  const note = await p.textContent("#hostnote");
  check(note.includes("Only this Host") && note.includes("vesta host add NAME") && (await p.locator("#hostsw").isHidden()),
    `${kind}: a lone Host says how to add another, and shows no switcher (got "${note}")`);
  if (kind !== "single") {
    const rail = (await p.textContent("#models")) ?? "";
    check(rail.includes("Nothing is configured") && rail.includes("vesta doctor"), `${kind}: the rail points at vesta doctor`);
  } else {
    check((await p.locator("article.model:not(.unit)").count()) === 3, `${kind}: the rail lists the Host's three models`);
    check(await p.locator("#getstarted").isHidden(), `${kind}: a Host that has served requests shows no Get started card`);
  }
  if (kind !== "nogpu") await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
  if (kind === "empty") await getStarted(p, shot);
  if (kind === "nogpu") await noGPU(p, shot);
  await shot("telemetry-deck-dark");

  await p.click('[data-view="models"]');
  if (kind === "nogpu") {
    await p.locator("#mlist .empty").waitFor({ timeout: 10000 });
    const list = (await p.textContent("#mlist")) ?? "";
    check(list.includes("No models") && list.includes("No Registry recipe is proven on this Host, which has no GPU card") &&
      list.includes("The closest cards with recipes: dev") && list.includes("vesta doctor"),
      `${kind}: Models says there are none, why, which cards are closest and points at vesta doctor (got "${list}")`);
    check((await p.locator("#view-models .pdetail").first().isHidden()) && !(await p.textContent("#view-models")).includes("Pick a model"),
      `${kind}: Models shows no detail panel asking to pick a model`);
    check(await p.locator("#mfilter").isHidden(), `${kind}: Models shows no filter over nothing`);
  } else if (kind === "empty") {
    await p.locator('#mlist [data-pick="starter-4b"]').waitFor({ timeout: 10000 });
    const row = p.locator('tr.rrow[data-recipe="dev/starter-4b.fake.32k"]');
    await row.waitFor({ timeout: 10000 });
    check((await row.locator(".tag.need").count()) === 0 && (await row.locator('[data-act="install"]').count()) === 0 &&
      (await row.locator('[data-act="down"], [data-act="up"]').count()) === 1,
      `${kind}: the model the card installed is no longer Not installed, and offers Start or Stop`);
  } else {
    await p.locator('#mlist [data-pick="atlas-120b"]').waitFor({ timeout: 10000 });
    check((await p.locator('#mlist [data-pick="glimmer-9b"]').count()) === 0, `${kind}: Models lists no model that only a peer runs`);
    check((await p.locator("button.rlink").count()) === 0, `${kind}: Models offers no Show on another Host`);
    // Install on a Not installed row installs it, and the row offers Start once it is.
    await p.click('[data-pick="atlas-120b"]');
    const nix = p.locator('tr.rrow[data-recipe="dev/atlas-120b.fake.128k.nix"]');
    await nix.locator('[data-act="install"]').click();
    await p.locator("#toast.show").getByText("Installing dev/atlas-120b.fake.128k.nix").waitFor({ timeout: 10000 });
    await nix.locator('[data-act="up"]').waitFor({ timeout: 20000 });
    check((await nix.locator(".tag.need").count()) === 0, `${kind}: Install installs the recipe, and the row offers Start`);
  }
  await shot("models-deck-dark");

  // A Host with no Plans and no claimed Roles says so, and names the file that declares each; with no peer, nothing
  // answers "No answer from".
  await p.click('[data-view="roles"]');
  await p.locator("#view-roles").getByText("No Plans or Roles yet").waitFor({ timeout: 10000 });
  const rolesText = (await p.textContent("#view-roles")) ?? "";
  check(rolesText.includes("vesta/plans.json") && rolesText.includes("vesta/roles.json") && !rolesText.includes("No Plans declared"),
    `${kind}: Roles shows one first-run state naming the Cookbook files of Plans and Roles`);
  check(!rolesText.includes("No answer from") && (await p.locator("#view-roles .pnotice").count()) === 0 && (await p.locator(".plans-table, .roles-table").count()) === 0,
    `${kind}: Roles on a lone Host has no table and no peer notice`);
  await shot("roles-deck-dark");

  // Exams: a Host with no Exam says so and offers Add exercise, which opens the form on the name main; one with an Exam lists
  // its Exercises.
  await p.click('[data-view="exams"]');
  await p.locator("#exams-h").waitFor({ timeout: 10000 });
  if (kind !== "single") {
    await p.locator("#view-exams .empty-h").getByText("No Exam yet").waitFor({ timeout: 10000 });
    await p.click("#view-exams button[data-add]");
    await p.locator("#exam-add-form").waitFor({ timeout: 10000 });
    check((await p.inputValue("#ex-exam")) === "main" && (await p.inputValue("#ex-repo")) === "",
      `${kind}: Add exercise on a Host with no Exam starts a new Exam named main, with no repository yet`);
    check(await p.evaluate(() => document.activeElement?.id === "exam-add-h"), `${kind}: opening the form puts the focus on its heading`);
  } else {
    await p.locator('.exam[data-exam="main"]').waitFor({ timeout: 10000 });
    check((await p.locator(".exam-table tbody tr").count()) === 2, `${kind}: Exams lists the two Exercises of main`);
  }
  await shot("exams-deck-dark");

  // In an open tab the hash change is followed at once (Back/Forward navigation); no reload needed.
  await p.goto(`${own}#host=fleet`);
  await p.locator("#toast.show").waitFor({ timeout: 10000 });
  const toast = (await p.textContent("#toast")) ?? "";
  check(toast.startsWith("No other Hosts yet"), `${kind}: #host=fleet answers that there are no other Hosts (got "${toast}")`);
  const shown = (await p.textContent("#host")) ?? "";
  check(shown.trim() === "dev", `${kind}: and stays on this Host (got "${shown}")`);

  await p.setViewportSize({ width: 390, height: 844 });
  await p.goto(`${own}#view=models`);
  await p.reload();
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.locator(kind === "nogpu" ? "#mlist .empty" : "#mlist [data-pick]").first().waitFor({ timeout: 10000 });
  await shot("models-phone-dark");
  await ctx.close();
}

// macRun checks the dev server started with -fixture mac: a unified-memory Host says "GPU memory" where the others say
// "VRAM", and its meter draws the RAM above the GPU memory limit as a locked segment that names the limit and the sysctl.
async function macRun(url) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
  const p = await ctx.newPage();
  p.on("pageerror", (e) => pageErrors.push(String(e)));
  p.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) pageErrors.push(m.text());
  });
  await p.goto(url);
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
  await p.waitForFunction(() => document.getElementById("meter-val").textContent.includes("GiB"), null, { timeout: 15000 });
  check((await p.textContent("#meter-k")) === "GPU memory now", `mac: the meter is GPU memory (got "${await p.textContent("#meter-k")}")`);
  check((await p.textContent('#act-host [data-metric="vram"]')).startsWith("GPU memory"), "mac: the chart's memory reading says GPU memory");
  check(((await p.textContent("#rail-vram")) ?? "").startsWith("GPU memory"), "mac: the rail's summary says GPU memory");
  const locked = p.locator("#bar-locked");
  const tip = (await locked.getAttribute("title")) ?? "";
  check(tip.includes("21.3 GiB of the 32.0 GiB") && tip.includes("iogpu.wired_limit_mb"), `mac: the locked segment names the limit and the sysctl (got "${tip}")`);
  check((await p.textContent("#meter-legend")).includes("not GPU-addressable"), "mac: the legend names the locked segment");
  await p.screenshot({ path: path.join(outDir, "mac-telemetry-deck-dark.png"), fullPage: true });
  await ctx.close();
}

// unusableRun checks the dev server started with -gpu unusable: its fake nvidia-smi fails with the driver/library
// version mismatch, so the rail's banner says the GPU is unusable with both versions and the fix, and a Start is
// refused at once with the same words instead of waiting for a card.
async function unusableRun(url) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
  const p = await ctx.newPage();
  p.on("pageerror", (e) => pageErrors.push(String(e)));
  p.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) pageErrors.push(m.text());
  });
  const shot = (name) => p.screenshot({ path: path.join(outDir, `unusable-${name}.png`), fullPage: true });
  await p.goto(url);
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.locator("#banner").getByText("GPU unusable").waitFor({ timeout: 15000 });
  const banner = (await p.textContent("#banner")) ?? "";
  check(banner.includes("kernel module 620.70, libraries 620.85") && banner.includes("reboot, or reload the nvidia module") && banner.includes("Models cannot start"),
    `unusable: the rail's banner names the libraries' version and the fix (got "${banner}")`);
  await shot("rail-deck-dark");
  await card(p, "inkling").locator('button[data-act="up"]').click();
  await p.locator("#toast.show", { hasText: "driver" }).waitFor({ timeout: 10000 }).catch(() => {});
  const toast = (await p.textContent("#toast")) ?? "";
  check(toast.includes("The GPU driver does not work") && toast.includes("kernel module 620.70, libraries 620.85"), `unusable: a Start is refused with the reason (got "${toast}")`);
  check((await card(p, "inkling").locator("[data-label]").textContent()) === "Stopped", "unusable: the refused model stays stopped, not starting");
  await p.setViewportSize({ width: 390, height: 844 });
  await p.reload();
  await p.locator("#banner").getByText("GPU unusable").waitFor({ timeout: 15000 });
  await shot("rail-phone-dark");
  await ctx.close();
}
// berthRun checks the dev server started with -berth down: the rail carries the Host-level "Berth is stopped" banner with
// a Start button, and pressing it starts berthd and clears the banner. Captures before and after.
async function berthRun(url) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
  const p = await ctx.newPage();
  p.on("pageerror", (e) => pageErrors.push(String(e)));
  p.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) pageErrors.push(m.text());
  });
  await p.goto(url);
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.locator("#banner").getByText("Berth is stopped").waitFor({ timeout: 15000 });
  check(((await p.textContent("#banner")) ?? "").includes("Models cannot start"), "berth down: the banner says models cannot start");
  await p.screenshot({ path: path.join(outDir, "berth-down-before-dark.png"), fullPage: true });
  await p.locator('#banner button[data-act="berth-start"]').click();
  await p.locator("#banner").waitFor({ state: "hidden", timeout: 15000 });
  check(true, "berth down: Start Berth clears the banner");
  await p.screenshot({ path: path.join(outDir, "berth-down-after-dark.png"), fullPage: true });
  await ctx.close();
}
// foreignRun checks the dev server started with -foreign: another application holds card memory that grew by 2 GiB over
// the day and a model that ran here was refused for a contested card, so the rail warns and names the holders.
async function foreignRun(url) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
  const p = await ctx.newPage();
  p.on("pageerror", (e) => pageErrors.push(String(e)));
  p.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) pageErrors.push(m.text());
  });
  await p.goto(url);
  await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  await p.locator("#banner").getByText("Other applications hold").waitFor({ timeout: 15000 });
  const banner = (await p.textContent("#banner")) ?? "";
  check(banner.includes("gnome-shell 1.8 GiB") && banner.includes("firefox 0.3 GiB") && banner.includes("2.0 GiB more than 24h ago"),
    `foreign: the rail's banner names the growth and the holders (got "${banner}")`);
  check(banner.includes("Refused for a contested card"), `foreign: the banner names the model it kept from starting (got "${banner}")`);
  await p.screenshot({ path: path.join(outDir, "foreign-rail-dark.png"), fullPage: true });
  await p.setViewportSize({ width: 390, height: 844 });
  await p.reload();
  await p.locator("#banner").getByText("Other applications hold").waitFor({ timeout: 15000 });
  await p.screenshot({ path: path.join(outDir, "foreign-rail-phone-dark.png"), fullPage: true });
  await ctx.close();
}
try {
  await mkdir(outDir, { recursive: true });

  // Pair once. The pairing cookie is then reused by every context below.
  const pairCtx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
  const page = await pairCtx.newPage();
  page.on("pageerror", (e) => pageErrors.push(String(e)));
  page.on("console", (m) => {
    // The 500 from a failing start is an expected response, logged by the browser as a resource error.
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) pageErrors.push(m.text());
  });

  await page.goto(pairURL);
  await page.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
  check(true, "pairing with the code shows the app view");
  check((await page.textContent("#host"))?.includes("dev"), "header shows host dev");
  check(await page.locator("#hostnote").isHidden(), "a Fleet of several Hosts has no add-a-Host line");

  await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
  for (const sel of [".ah-chart", '[data-trend="tps"] .chart', '[data-trend="ttft"] .chart']) {
    check((await page.locator(`#act-host ${sel} canvas`).count()) > 0, `chart ${sel} renders`);
  }
  check((await page.locator("article.model:not(.unit)").count()) === 3, "all three model cards render");

  await charts(page);

  // First-load sizing: the charts are built once the app view is shown, and fill their container.
  const widths = await page.evaluate(() => {
    const box = document.querySelector("#act-host .ah-chart");
    return { box: box.clientWidth, canvas: box.querySelector("canvas").getBoundingClientRect().width };
  });
  check(Math.abs(widths.box - widths.canvas) <= 2, `the GPU chart fills its container on first load (${widths.canvas}/${widths.box})`);

  const table = await page.evaluate(() => {
    const wrap = document.querySelector(".table-wrap");
    return { scroll: wrap.scrollWidth, client: wrap.clientWidth };
  });
  check(table.scroll <= table.client, `requests table fits at 1280 px (${table.scroll}/${table.client})`);
  check((await page.locator("#req-rows .c-model .tag", { hasText: /^shared$/ }).count()) > 0, "a request served on a shared card says so");

  // The status text counts seconds, so it is no live region; the hidden status beside it speaks state changes only.
  const liveRegion = await page.evaluate(() => {
    const el = document.getElementById("live");
    return { role: el.getAttribute("role"), live: el.getAttribute("aria-live"), inside: Boolean(el.parentElement.closest("[aria-live], [role=status], [role=alert]")) };
  });
  check(!liveRegion.role && !liveRegion.live && !liveRegion.inside, "#live is not a live region");
  const said = await page.evaluate(() => new Promise((resolve) => {
    const status = document.getElementById("live-status");
    let n = 0;
    new MutationObserver(() => n++).observe(status, { childList: true, characterData: true, subtree: true });
    setTimeout(() => resolve({ n, role: status.getAttribute("role"), text: status.textContent }), 4000);
  }));
  check(said.role === "status" && said.n === 0 && said.text === "Live", `the live status speaks "Live" once, not every second (${said.n} changes in 4 s, "${said.text}")`);

  // A keyboard Start keeps focus: the card is redrawn at every state change, and focus stays on its button.
  await page.locator('[data-act="up"][data-model="inkling"]').focus();
  await page.keyboard.press("Enter");
  let focusKept = true;
  for (let i = 0; i < 12; i++) {
    focusKept &&= await page.evaluate(() => {
      const el = document.activeElement;
      return Boolean(el && el.closest('article.model[data-alias="inkling"]') && (el.tagName === "BUTTON" || el.tagName === "ARTICLE"));
    });
    await page.waitForTimeout(250);
  }
  check(focusKept, "focus stays in the inkling card while Start redraws it");
  await card(page, "inkling").getByText("Running", { exact: true }).waitFor({ timeout: 30000 });
  check(await page.evaluate(() => document.activeElement?.dataset?.act === "down" && document.activeElement.dataset.model === "inkling"), "after Start, focus is on the inkling card's Stop button");
  await page.locator('[data-act="down"][data-model="inkling"]').focus();
  await page.keyboard.press("Enter");
  await card(page, "inkling").getByText("Stopped", { exact: true }).waitFor({ timeout: 30000 });
  check(await page.evaluate(() => document.activeElement?.dataset?.act === "up" && document.activeElement.dataset.model === "inkling"), "after Stop, focus is on the inkling card's Start button");
  await page.evaluate(() => document.activeElement?.blur()); // the click must be the mouse's alone
  await page.click('[data-act="up"][data-model="inkling"]');
  await card(page, "inkling").getByText("Running", { exact: true }).waitFor({ timeout: 30000 });
  check(true, "Start brings inkling to Running");
  // A mouse click leaves no focus ring, so a state change must not put focus (invisible) on the card's next button:
  // Space afterwards must not stop the model.
  check(await page.evaluate(() => !document.activeElement?.closest("article.model")), "after a mouse Start, no control of the card holds focus");
  await page.keyboard.press("Space");
  await page.waitForTimeout(2500);
  check(await card(page, "inkling").getByText("Running", { exact: true }).isVisible(), "Space after a mouse Start leaves inkling running");
  check(await card(page, "inkling").locator(".model-id").evaluate((el) => el.scrollWidth <= el.clientWidth),
    "a running model's row shows its whole name beside its VRAM and Stop");

  // Free the GPU's first press is a status line, and focus leaving the button or Escape takes it back.
  check((await page.getAttribute("#free-note", "role")) === null && (await page.getAttribute("#free-btn", "aria-describedby")) === "free-note",
    "the Free the GPU note describes the button and is no status region");
  check(((await page.textContent("#free-live")) ?? "") === "", "nothing is spoken about Free the GPU until it is armed");
  await page.locator("#free-btn").focus();
  await page.keyboard.press("Enter");
  check((await page.textContent("#free-btn")).includes("again") && (await page.textContent("#free-note")).includes("Escape"), "a keyboard press arms Free the GPU and the note says so");
  check((await page.textContent("#free-live")).includes("Escape"), "the armed text is spoken");
  await page.keyboard.press("Escape");
  check((await page.textContent("#free-btn")) === "Free the GPU", "Escape disarms Free the GPU");
  await page.keyboard.press("Enter");
  await page.locator("#models button").first().focus();
  check((await page.textContent("#free-btn")) === "Free the GPU", "moving focus away disarms Free the GPU");

  // Free the GPU (two taps) holds the cards: inkling stops, Start is disabled, the banner says so.
  await page.click("#free-btn");
  check((await page.textContent("#free-btn")) === "Click again to stop all", "first click arms Free the GPU (a mouse clicks; a touch screen is told to tap)");
  await page.click("#free-btn");
  await card(page, "inkling").getByText("Stopped", { exact: true }).waitFor({ timeout: 30000 });
  await page.locator("#banner").getByText("GPU held by vesta free").waitFor({ timeout: 10000 });
  check(await page.locator('article.model[data-alias="coder-3d"] button:has-text("Start")').isDisabled(), "Start is disabled while held");
  check((await page.textContent("#free-btn")) === "Release the GPU", "the free control offers Release");

  // A refused start from the Models view toasts a button too; its Escape finds the recipe's Start in #mdetail, not in a card.
  await page.click('[data-view="models"]');
  await page.click('#mlist [data-pick="coder-3d"]');
  const modelsStart = page.locator('#mdetail button[data-act="up"]').first();
  await modelsStart.waitFor({ timeout: 10000 });
  await modelsStart.focus();
  await page.keyboard.press("Enter");
  await page.locator("#toast.show .toast-act").waitFor({ timeout: 30000 });
  await page.keyboard.press("Escape");
  check(await page.evaluate(() => {
    const el = document.activeElement;
    return Boolean(el && el.closest("#mdetail") && el.dataset.act === "up" && el.dataset.model?.includes("coder-3d"));
  }), "from Models, Escape closes the toast and focus returns to the recipe's Start");
  await page.click('[data-view="telemetry"]');

  // Release lets models start again.
  await page.click("#free-btn");
  await page.locator('[data-act="up"][data-model="inkling"]').waitFor({ timeout: 10000 });
  check(await page.locator("#banner").isHidden(), "Release clears the held banner");
  await page.waitForFunction(() => document.getElementById("toast-status").textContent.startsWith("GPU released"), null, { timeout: 5000 });
  check(true, "a confirmation is spoken politely, from the status region");

  await page.click('[data-act="up"][data-model="inkling"]');
  await card(page, "inkling").getByText("Running", { exact: true }).waitFor({ timeout: 30000 });
  await page.click('[data-act="down"][data-model="inkling"]');
  await card(page, "inkling").getByText("Stopped", { exact: true }).waitFor({ timeout: 30000 });
  check(true, "after Release, Start and Stop work again");

  // Keep: a unit outside vesta is pinned from its card. While pinned, Start is disabled and the banner says why; Pinned
  // releases it and Start works again.
  const pin = page.locator('[data-act="keep"][data-unit="idol-demo.service"]');
  const unit = page.locator('article.unit[data-unit="idol-demo.service"]');
  check((await page.locator("#units-sec").isVisible()) && (await unit.getByText("Running", { exact: true }).isVisible()), "Outside vesta lists idol-demo as Running");
  check((await pin.getAttribute("aria-pressed")) === "false" && (await pin.textContent())?.includes("Pin"), "the unit's button is an unpressed Pin");
  await pin.click();
  await page.waitForSelector('[data-act="keep"][data-unit="idol-demo.service"][aria-pressed="true"]', { timeout: 10000 });
  check((await pin.textContent())?.includes("Pinned"), "pressing Pin shows Pinned");
  check(/Kept for you since \d{2}:\d{2}/.test((await unit.locator(".unit-terms").textContent()) ?? ""), "a pinned unit says since when it is kept");
  check((await unit.textContent())?.includes("vesta will not start models or stop this unit"), "a pinned unit says what vesta will not do");
  await page.locator("#banner").getByText("Card kept for idol-demo").waitFor({ timeout: 10000 });
  check(true, "the banner says the card is kept for idol-demo");
  const keptStart = page.locator('article.model[data-alias="inkling"] button[title="Unpin idol-demo first"]');
  await keptStart.waitFor({ timeout: 10000 });
  check(await keptStart.isDisabled(), "a model's Start is disabled while a unit is pinned");

  await pin.click();
  await page.waitForSelector('[data-act="keep"][data-unit="idol-demo.service"][aria-pressed="false"]', { timeout: 10000 });
  check((await pin.textContent())?.includes("Pin") && !(await pin.textContent())?.includes("Pinned"), "pressing Pinned releases the unit");
  await page.locator("#banner").waitFor({ state: "hidden", timeout: 10000 });
  await page.locator('article.model[data-alias="inkling"] button[data-act="up"][data-model="inkling"]').waitFor({ timeout: 10000 });
  check(await page.locator('article.model[data-alias="inkling"] button[data-act="up"][data-model="inkling"]').isEnabled(), "after the unit is released, Start works again");

  await page.click('[data-act="up"][data-model="coder-3d"]');
  await page.waitForFunction(() => document.getElementById("toast").textContent.includes("out of memory"), null, { timeout: 30000 });
  const toast = (await page.textContent("#toast")) ?? "";
  check(toast.includes("out of memory"), `failing start shows the error toast (got "${toast}")`);
  await card(page, "coder-3d").getByText("Failed", { exact: true }).waitFor({ timeout: 10000 });
  check(true, "the failed model shows Failed");

  // Models: sort presets, one model's recipes across the Fleet, then a Draft from the inkling template.
  page.on("dialog", (d) => d.accept());
  await page.click('[data-view="models"]');
  const order = () => page.locator("#mlist [data-pick]").evaluateAll((els) => els.map((e) => e.dataset.pick).join(","));
  await page.locator('#mlist [data-pick="glimmer-9b"]').waitFor({ timeout: 10000 });
  check((await order()) === "atlas-120b,glimmer-9b,coder-3d,inkling-2-mini,flux-dev,colossus-400b",
    `Smartest: rated models first, unrated last, then the ones no Host can run (${await order()})`);
  await page.click('[data-sortby="fastest"]');
  await page.waitForFunction(() => document.querySelector("#mlist [data-pick]")?.closest("#mnav")?.dataset.sort === "fastest");
  await page.waitForFunction(() => [...document.querySelectorAll("#mlist [data-pick]")].map((e) => e.dataset.pick).at(0) === "glimmer-9b", null, { timeout: 10000 });
  check((await order()).endsWith(",colossus-400b"), `Fastest orders by the best speed a Host can run (the peer's measured 131.4 first; ${await order()})`);
  await page.click('[data-sortby="smartest"]');
  await page.waitForFunction(() => document.getElementById("mnav").dataset.sort === "smartest");
  // The column heads: a press on the sorted one reverses the ranked models, the unranked ones stay last.
  await page.click('.mcols [data-sortby="smartest"]');
  check((await order()) === "coder-3d,glimmer-9b,atlas-120b,inkling-2-mini,flux-dev,colossus-400b" &&
    (await page.locator('.mcols [data-sortby="smartest"]').getAttribute("data-dir")) === "up",
    `a second press on Intelligence lists the rated models lowest first, unrated and unrunnable still last (${await order()})`);
  await page.click('.mcols [data-sortby="fastest"]');
  await page.waitForFunction(() => document.getElementById("mnav").dataset.sort === "fastest");
  check((await page.locator('#m-sort button[aria-pressed="true"]').getAttribute("data-sortby")) === "fastest" &&
    (await page.locator('.mcols [data-sortby="fastest"]').getAttribute("data-dir")) === "down", "the Best speed head sorts Fastest, highest first");
  await page.click('[data-sortby="smartest"]');
  await page.waitForFunction(() => document.getElementById("mnav").dataset.sort === "smartest");

  // Room and quantization: atlas-120b runs on dev-peer at 2 bits only (dev lacks the RAM); colossus-400b runs nowhere.
  const colossus = page.locator('#mlist [data-pick="colossus-400b"]');
  check((await colossus.getAttribute("class")).includes("off") && (await colossus.textContent()).includes("Does not fit"),
    "a model no Host can run is muted and says Does not fit");
  check((await page.locator("#m-note").textContent()).includes("cannot run are last"), "the note says those come last");
  check((await page.locator('#mlist [data-pick="atlas-120b"] .qmark').textContent()) === "2-bit",
    "a model the Fleet runs under 4 bits carries the mark");
  await page.click('[data-pick="atlas-120b"]');
  const atlasDev = page.locator('tr.rrow[data-recipe="dev/atlas-120b.fake.128k"]');
  await atlasDev.waitFor({ timeout: 10000 });
  check((await atlasDev.textContent()).includes("Needs 4096 GiB RAM, has") && (await atlasDev.locator("[data-act]").count()) === 0,
    "a recipe this Host lacks the RAM for says so and has no Start");
  check((await atlasDev.locator(".tag.q").textContent()) === "Q4_K_M", "a recipe names its quantization");
  check((await page.locator('tr.rrow[data-recipe="rtx-3090-24gb/atlas-120b.fake.q2.128k"] .tag.need').count()) === 0,
    "the peer judges its own room: its 2-bit recipe fits");
  const atlasNix = page.locator('tr.rrow[data-recipe="dev/atlas-120b.fake.128k.nix"]');
  check((await atlasNix.locator(".tag.need").textContent()) === "Not installed" &&
    (await atlasNix.locator(".tag.need").getAttribute("title")).includes("run vesta install atlas-120b.fake.128k.nix") &&
    (await atlasNix.locator('[data-act="up"]').count()) === 0 && (await atlasNix.locator('[data-act="install"]').count()) === 1,
    "a Nix recipe this Host never installed says Not installed, names the command, and has an Install button but no Start");
  check((await page.locator(".mstrip").textContent()).includes("Full model; your Fleet runs Q2_0"),
    "the index says the Fleet runs a 2-bit quantization of it");

  await page.click('[data-pick="glimmer-9b"]');
  const glimmerPeer = page.locator('tr.rrow[data-recipe="rtx-3090-24gb/glimmer-9b.fake.128k"]');
  check((await glimmerPeer.locator(".src.measured").count()) === 1, "a peer's measured speed carries the measured mark");
  check((await glimmerPeer.locator("button.rlink").textContent())?.includes("Show on dev-peer"), "a peer's recipe offers Show on dev-peer");
  await page.locator(".pnotice").getByText("dev-down did not answer").waitFor({ timeout: 10000 });
  check(true, "an unreachable peer shows its notice");

  await page.click('[data-pick="inkling-2-mini"]');
  const pair = page.locator('tr.rrow[data-recipe="dev/inkling-2-mini.fake.256k.2x"]');
  check((await pair.textContent()).includes("Needs 2 cards") && (await pair.locator("[data-act]").count()) === 0,
    "a recipe needing two cards says so and has no Start");
  check((await page.locator('tr.rrow[data-recipe="rtx-3090-24gb/inkling-2-mini.fake.64k"]').textContent()).includes("Reported"),
    "an author's own number reads Reported");
  await pair.locator("[data-launch]").click();
  await page.locator("#l-dev-inkling-2-mini-fake-256k-2x .argv").getByText("--ready-after 1s").waitFor({ timeout: 10000 });
  check(true, "a frozen recipe expands to its launch");

  // Replay: only a speed Vesta measured has the button; it writes a fixed answer at that speed, says where the figure
  // comes from and that it is not live output, and with reduced motion shows the whole text at once.
  check((await page.locator('tr.rrow[data-recipe="rtx-3090-24gb/inkling-2-mini.fake.64k"] [data-replay]').count()) === 0 &&
    (await page.locator('tr.rrow[data-recipe="dev/inkling-2-mini.fake.256k.2x"] [data-replay]').count()) === 0,
    "a lab proof or a reported speed has no Replay");
  const measured = page.locator('tr.rrow[data-recipe="dev/inkling-2-mini.dev.256k"]');
  const figure = (await measured.locator(".c-dec b").textContent()).trim();
  await measured.locator("[data-replay]").click();
  check(await page.locator("#replay").evaluate((d) => d.open), "Replay opens its dialog");
  const from = (await page.locator("#replay-from").textContent()) ?? "";
  check(/^Measured by Vesta on dev: the median of \d+ answers in the last 30 days, the latest on /.test(from), `Replay says where the speed comes from (${from})`);
  check(((await page.locator("#replay-note").textContent()) ?? "").includes(`${figure} tok/s, not live model output`),
    "Replay says the answer is fixed and shows the measured speed");
  await page.waitForFunction(() => document.getElementById("replay-status").textContent.startsWith("Replayed at"), null, { timeout: 30000 });
  check(((await page.locator("#replay-out").textContent()) ?? "").includes("O(n log n)") && (await page.locator("#replay-out pre").count()) === 1,
    "Replay writes the whole answer, code block included");
  await page.keyboard.press("Escape");
  check(!(await page.locator("#replay").evaluate((d) => d.open)) &&
    (await page.evaluate(() => document.activeElement?.dataset.replay)) === "dev/inkling-2-mini.dev.256k",
    "Escape closes Replay and focus returns to its button");
  await page.emulateMedia({ reducedMotion: "reduce" });
  await measured.locator("[data-replay]").click();
  check((await page.locator("#replay-status").textContent())?.startsWith("Replayed at") &&
    ((await page.locator("#replay-out").textContent()) ?? "").includes("O(n log n)"),
    "with prefers-reduced-motion Replay shows the whole text at once");
  await page.locator("#replay-close").click();
  await page.emulateMedia({ reducedMotion: "no-preference" });

  await page.locator('[data-edit="dev/inkling-2-mini.dev.256k"]').click();
  await page.locator('input[data-key="ctx"]').fill("131072");
  await page.locator("#pv-argv").getByText("--ctx 131072").waitFor({ timeout: 10000 });
  check(true, "the preview shows the changed setting");
  check((await page.locator('.pfield[data-field="ctx"].changed').count()) === 1, "the changed field is marked");
  await page.locator("[data-variant]").fill("short");
  await page.locator("#pv-path").getByText("drafts/nvidia/dev/inkling-2-mini.fake.128k.short.json").waitFor({ timeout: 10000 });
  check(true, "the variant names the Draft's file");
  await page.click('[data-save="start"]');
  const row = page.locator('tr.rrow[data-recipe="dev/inkling-2-mini.fake.128k.short"]');
  await row.getByText("Running", { exact: true }).waitFor({ timeout: 30000 });
  check(true, "Save and Start runs the new Draft");
  await row.locator('[data-act="down"]').click();
  await row.getByText("Stopped", { exact: true }).waitFor({ timeout: 30000 });
  await row.locator("[data-del]").click();
  await row.waitFor({ state: "detached", timeout: 10000 });
  check(true, "Delete removes the Draft");
  check(await page.locator("#editor").isHidden(), "deleting the Draft being edited closes the editor");

  await page.locator("#mfilter").fill("no-such-model");
  await page.locator("#mlist").getByText("No model matches").waitFor({ timeout: 10000 });
  await page.locator("[data-clear-filter]").click();
  check((await page.locator("#mlist .prow").count()) === 6, "the filter narrows the list and Clear filter restores it");
  await page.click('[data-view="telemetry"]');
  await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 10000 });
  check(true, "back on Telemetry, the charts are there");

  // Navigation: Back and Forward walk the views, the Models selection and sort and the Host; the title names the view;
  // a pasted link opens what it names.
  {
    const hash = () => page.evaluate(() => location.hash);
    const title = () => page.title();
    const sortOn = () => page.locator('#m-sort button[aria-pressed="true"]').getAttribute("data-sortby");
    const picked = () => page.locator('#mlist [aria-pressed="true"]').getAttribute("data-pick");
    check((await title()) === "Telemetry · dev · vesta" && (await hash()) === "", "Telemetry is the bare URL and the title says Telemetry · dev");
    await page.click('[data-view="models"]');
    await page.locator('#mlist [data-pick="glimmer-9b"]').waitFor({ timeout: 10000 });
    await page.click('#mlist [data-pick="glimmer-9b"]');
    await page.click('[data-sortby="fastest"]');
    await page.waitForFunction(() => document.querySelector("#mnav")?.dataset.sort === "fastest");
    check((await hash()) === "#view=models&model=glimmer-9b&sort=fastest", `Models names its model and sort in the URL (${await hash()})`);
    check((await title()) === "Models · dev · vesta", "the title says Models");
    await page.goBack();
    await page.waitForFunction(() => document.querySelector("#mnav")?.dataset.sort === "smartest");
    check((await sortOn()) === "smartest" && (await picked()) === "glimmer-9b", "Back undoes the sort and keeps the model");
    await page.goBack();
    await page.waitForFunction(() => document.querySelector('#mlist [aria-pressed="true"]')?.dataset.pick !== "glimmer-9b");
    check((await picked()) !== "glimmer-9b", `Back returns to the model picked before (${await picked()})`);
    await page.goBack();
    await page.locator("#view-telemetry").waitFor({ state: "visible", timeout: 10000 });
    check((await hash()) === "" && (await title()) === "Telemetry · dev · vesta", "Back returns to Telemetry, title and all");
    await page.goForward();
    await page.goForward();
    await page.goForward();
    await page.waitForFunction(() => document.querySelector("#mnav")?.dataset.sort === "fastest");
    check((await picked()) === "glimmer-9b" && (await hash()) === "#view=models&model=glimmer-9b&sort=fastest",
      "Forward walks back to glimmer-9b sorted by Fastest");
    await page.click('[data-sortby="smartest"]');

    await page.evaluate(() => { location.hash = "#view=roles"; });
    await page.locator("#view-roles").waitFor({ state: "visible", timeout: 10000 });
    check((await title()) === "Roles · dev · vesta", "a hash typed into the address bar opens the Roles view");
    await page.evaluate(() => { location.hash = "#host=dev-peer&view=models&model=atlas-120b&sort=used"; });
    await page.locator("#host").getByText("via dev").waitFor({ timeout: 15000 });
    await page.locator('#mlist [data-pick="atlas-120b"][aria-pressed="true"]').waitFor({ timeout: 15000 });
    check((await sortOn()) === "used" && (await title()) === "Models · dev-peer · vesta", "a pasted link opens a peer's Models with model and sort");
    await page.goBack();
    await page.locator("#view-roles").waitFor({ state: "visible", timeout: 10000 });
    await page.locator("#host").getByText("via dev").waitFor({ state: "detached", timeout: 15000 });
    check((await title()) === "Roles · dev · vesta", "Back from the peer returns to this Host's Roles view");
    await page.evaluate(() => { location.hash = "#view=models&sort=smartest"; });
    await page.waitForFunction(() => document.querySelector("#mnav")?.dataset.sort === "smartest");

    const deep = await pairCtx.newPage();
    await deep.goto(base + "#view=models&model=glimmer-9b&sort=fastest");
    await deep.locator('#mlist [data-pick="glimmer-9b"][aria-pressed="true"]').waitFor({ timeout: 15000 });
    check((await deep.locator('#m-sort button[aria-pressed="true"]').getAttribute("data-sortby")) === "fastest" &&
      (await deep.title()) === "Models · dev · vesta", "a link opened in a new tab shows the model, the sort and the title it names");
    await deep.close();
    const bare = await pairCtx.newPage();
    await bare.goto(base + "#view=models");
    await bare.locator("#mlist [data-pick]").first().waitFor({ timeout: 15000 });
    check((await bare.locator('#m-sort button[aria-pressed="true"]').getAttribute("data-sortby")) === "fastest",
      "a link without a sort opens the one chosen last");
    await bare.close();
    await page.evaluate(() => { location.hash = "#view=models&sort=smartest"; });
    await page.waitForFunction(() => document.querySelector("#mnav")?.dataset.sort === "smartest");
    await page.evaluate(() => { location.hash = ""; });
    await page.locator("#view-telemetry").waitFor({ state: "visible", timeout: 10000 });
  }

  // Host switcher: dev-peer is a second Host behind its own endpoint; dev shows and controls it.
  check((await page.locator("#hostlist .hopt").count()) === 5, "the switcher lists Fleet, dev and its three peers");
  check(await page.locator("#hostbtn").isVisible(), "with four Hosts the switcher is one button");
  await pickHost(page, "dev-peer");
  await page.locator("#host").getByText("via dev").waitFor({ timeout: 15000 });
  check((await page.evaluate(() => location.hash)) === "#host=dev-peer", "the URL names the Host on screen");
  const glimmerCard = card(page, "glimmer");
  await glimmerCard.waitFor({ timeout: 15000 });
  check((await page.textContent("#free-btn"))?.includes("on dev-peer"), "Free the GPU names the peer");
  await glimmerCard.getByRole("button", { name: "Start glimmer on dev-peer" }).click();
  await glimmerCard.getByText("Running", { exact: true }).waitFor({ timeout: 30000 });
  check(true, "Start on the peer brings its model to Running, through dev");
  await page.locator("#live-text").getByText(/Live/).waitFor({ timeout: 15000 });
  check(true, "the live stream reconnects through dev");
  await glimmerCard.getByRole("button", { name: "Stop glimmer on dev-peer" }).click();
  await glimmerCard.getByText("Stopped", { exact: true }).waitFor({ timeout: 30000 });
  check(true, "Stop on the peer stops it");

  await page.click('[data-view="models"]');
  await page.click('#mlist [data-pick="inkling-2-mini"]');
  const back = page.locator('tr.rrow[data-recipe="dev/inkling-2-mini.dev.256k"] button.rlink');
  check((await back.textContent())?.includes("Show on dev"), "on the peer, dev's recipes offer Show on dev");
  check((await page.locator(".rgroup").first().textContent())?.includes("via dev"), "the peer's own group says via dev");
  await back.click();
  await page.locator("#host").getByText("dev", { exact: true }).waitFor({ timeout: 15000 });
  check((await page.evaluate(() => location.hash)).startsWith("#view=models"), "Show on dev switches back in place");
  await page.click('[data-view="telemetry"]');

  await pickHost(page, "dev-down");
  await page.locator("#view-message").getByText("dev-down did not answer").waitFor({ timeout: 15000 });
  check(await page.locator("#view-telemetry").isHidden(), "an unreachable peer shows its panel instead of the views");
  await page.locator("#view-message").getByRole("button", { name: "Back to dev" }).click();
  await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
  check(await page.locator("#view-message").isHidden(), "Back to dev returns to this Host");
  await pickHost(page, "dev-old");
  await page.locator("#view-message").getByText("dev-old runs an older vesta").waitFor({ timeout: 15000 });
  check(true, "an older peer says so");

  // Fleet: every Host's telemetry together.
  await pickHost(page, "fleet");
  await page.locator("#host").getByText("Fleet · 4 Hosts").waitFor({ timeout: 15000 });
  check((await page.evaluate(() => location.hash)) === "#host=fleet", "the URL says Fleet");
  await page.locator('[data-ah="dev-peer"] canvas').first().waitFor({ timeout: 15000 });
  check((await page.locator('[data-ah="dev"] canvas').count()) > 0, "dev and dev-peer each have a GPU chart");
  check((await page.locator('[data-ah="dev-down"] .ah-down').textContent()).includes("dev-down did not answer"),
    "a peer that does not answer says so in its block");
  {
    const old = await page.locator('[data-ah="dev-old"] .ah-down').textContent();
    check(old.includes("Older vesta") && old.includes("Update vesta on dev-old"), "an older peer says so in its block");
  }
  check((await page.textContent('[data-ah="dev-down"] .ah-down')).includes("The charts leave it out"), "and that the charts leave it out");
  // dev answers a request every few seconds while a model runs, so dev-peer's rows may be past the first page.
  for (let i = 0; i < 6 && (await page.locator("#fr-rows .c-host .chip", { hasText: "dev-peer" }).count()) === 0 && (await page.locator("#fr-more").isVisible()); i++) {
    await page.click("#fr-more");
  }
  check((await page.locator("#fr-rows .c-host .chip", { hasText: "dev-peer" }).count()) > 0 &&
    (await page.locator("#fr-rows .c-host .chip", { hasText: /^dev$/ }).count()) > 0, "the table merges both Hosts' requests");
  await page.focus('[data-ah="dev"] .ah-chart');
  await page.keyboard.press("ArrowLeft");
  {
    const whens = await page.locator("#act-fleet .ah-when:visible").allTextContents();
    check(whens.length === 2 && whens[0] === whens[1] && whens[0] !== "Now", `one crosshair runs through every Host's chart (${whens.join(" / ")})`);
  }
  await page.keyboard.press("Tab");
  await page.click('[data-iso-host="dev-peer"]');
  await page.waitForFunction(() => /See|No requests/.test(document.querySelector("#act-fleet .act-bar").textContent), null, { timeout: 10000 });
  check((await page.locator('[data-ah="dev"]').isHidden()) && (await page.locator("#fr-rows .c-host .chip", { hasText: /^dev$/ }).count()) === 0 &&
    (await page.locator("#fr-rows tr").count()) > 0, "a Host alone hides the others and lists its requests only");
  await page.click("#act-fleet .act-reset");
  check(await page.locator('[data-ah="dev"]').isVisible(), "Show all brings them back");
  await page.click('[data-win="24h"]');
  await page.locator('[data-ah="dev-peer"] canvas').first().waitFor({ timeout: 15000 });
  check((await page.locator("#fr-rows tr").count()) > 0, "the 24 h window reloads every Host");
  await page.click('[data-win="1h"]');
  // The rail repaints every second; the keyboard focus on a Show button must survive it.
  const show = page.locator('[data-fleet-host="dev-peer"] [data-host="dev-peer"]');
  await show.focus();
  await page.waitForTimeout(3000);
  check(await show.evaluate((b) => b.isConnected && b === document.activeElement), "focus on a Fleet rail button survives 3 s of ticks");
  await show.click();
  await page.locator("#host").getByText("via dev").waitFor({ timeout: 15000 });
  check(true, "Show on a Fleet card opens that Host");

  await pickHost(page, "dev");
  await page.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });

  // Pools: each Pool as a graph of where a request goes (request, members in order, answer) from POST /pools/explain, what
  // every check says of a member in its popover, and who sends to it; the Pool chip of a request in Recent requests opens
  // its Pool.
  await page.click('[data-view="pools"]');
  await page.locator("#view-pools .pool").first().waitFor({ timeout: 15000 });
  check((await page.locator("#view-pools .pool").evaluateAll((els) => els.map((e) => e.dataset.pool))).join() === "auto,default,small",
    "the Pools view lists the Cookbook's Pools");
  await page.waitForFunction(() => document.querySelectorAll("#view-pools .pg").length === 3, null, { timeout: 15000 });
  const nodeCounts = await page.locator("#view-pools .pool").evaluateAll((els) => els.map((e) => e.querySelectorAll(".pg-node").length).join());
  check(nodeCounts === "3,4,3", `each Pool's graph has a node for each member, in order (got ${nodeCounts})`);
  check((await page.locator("#pool-default .pg-node").first().locator(".pg-pop .v-fail").first().textContent())?.includes("ahead of Pace"),
    "a Provider member the Pace drops says so in its popover, with the Plan's reason");
  check((await page.locator("#pool-default .pg-label", { hasText: "ahead of Pace" }).count()) === 1,
    "and the check that dropped it is the pill on its edge");
  check((await page.locator('#pool-default .pg-node[data-member="atlas"] [data-check="fits"]').textContent())?.includes("needs 4096 GiB RAM"),
    "a member the Fit has something to say of shows what, in its popover");
  check((await page.locator("#pool-auto .pg-sentence").textContent())?.includes("inkling answers"), "a Pool says where its next request goes");
  check((await page.locator("#pool-small .who-roles li").count()) === 3 && (await page.locator("#pool-auto .who-clients li").count()) > 0,
    "a Pool lists the Roles that point at it and the Clients that asked");
  check((await page.locator("#pool-auto .pool-recent tbody tr").count()) > 0, "a Pool lists its newest requests with the reason");
  check(/\d+ steps? · \d+ overrides?/.test((await page.locator("#pool-default .pg-node .msig").first().textContent()) ?? ""),
    "a Pool's member shows what the Harnesses' steps said of the choice: steps and overrides");
  check((await page.locator("#pool-small .who-roles .kept b").allTextContents()).some((t) => /^\d+%$/.test(t)) && (await page.locator("#pool-small .who-roles .kept").count()) === 3,
    "each Role that points at a Pool shows the share of its steps Vesta chose and the owner kept");
  const examStatuses = await page.locator("#pool-default .pg-node [data-exam-status]").evaluateAll((els) => els.map((e) => e.dataset.examStatus).sort());
  check(examStatuses.join() === "failed,missing,passed,reference",
    `a Pool's members show their Exam status against the Role's bar (got ${examStatuses.join()})`);
  check((await page.locator("#pool-small .pg-node [data-exam-status]").count()) === 0,
    "a Pool whose Roles no Exam covers shows no Exam status");
  check((await page.locator("#pool-default .advice li", { hasText: "glimmer solves 74 %" }).filter({ hasText: "add as last member of pool default" }).count()) === 1,
    "a Pool's advice says which candidate with a passing Exam report to add");
  // Recent requests under a graph: replaying one lights the path it would take now and says Then vs now.
  await page.click('[data-view="pools"]');
  await page.locator("#pool-auto .pg-req").first().waitFor({ timeout: 15000 });
  const replayed = async (name) => {
    await page.locator("#pool-auto .pg-req", { hasText: name }).click();
    await page.locator("#pool-auto .pg-vs-in[data-same]").waitFor({ timeout: 15000 });
    await page.waitForFunction(() => document.querySelectorAll("#pool-auto .pg-vs-col").length === 2, null, { timeout: 15000 });
  };
  check((await page.locator("#pool-auto .pg-req").count()) >= 4 && (await page.locator("#pool-auto .pg-vs-in").count()) === 0,
    "a Pool's graph is followed by a strip of its recent requests and no Then vs now until one is chosen");
  await replayed("12k");
  check((await page.locator("#pool-auto .pg-vs-in").getAttribute("data-same")) === "true" &&
      ((await page.locator("#pool-auto .pg-vs-in .pg-why").textContent()) ?? "").includes("Same member, same reason.") &&
      (await page.locator("#pool-auto .pg-sentence").textContent())?.includes("inkling answers") &&
      (await page.locator("#pool-auto .pg-req[aria-pressed=true]").count()) === 1 && (await page.locator("[data-preset][aria-pressed=true]").count()) === 0,
    "replaying a request that went to the same member says nothing changed");
  await page.locator("#pool-auto").screenshot({ path: path.join(outDir, "pools-replay-same.png") });
  await replayed("coder-3d");
  check((await page.locator("#pool-auto .pg-vs-in").getAttribute("data-same")) === "false" &&
      ((await page.locator("#pool-auto .pg-vs-in .pg-why").textContent()) ?? "").includes("is not a member of auto now, so inkling answers"),
    "replaying a request that went to a member that is gone says which member answers now and why");
  await page.locator("#pool-auto").screenshot({ path: path.join(outDir, "pools-replay-differs.png") });
  await page.locator("#pool-auto [data-replay-back]").click();
  await page.waitForFunction(() => !document.querySelector("#pool-auto .pg-vs-in") && document.querySelectorAll("[data-preset][aria-pressed=true]").length === 1);
  check(true, "Back to now clears the replay and the preset is pressed again");
  await page.click('[data-view="telemetry"]');
  await page.locator("#req-rows .poolref").first().waitFor({ timeout: 10000 });
  const chipPool = (await page.locator("#req-rows .poolref").first().textContent()) ?? "";
  await page.locator("#req-rows .poolref").first().click();
  // The heading is drawn from the last data before the refresh lands and takes focus only after it: wait for the focus.
  await page.waitForFunction((id) => document.activeElement?.id === id, `pool-h-${chipPool}`, { timeout: 15000 }).catch(() => {});
  check((await page.title()) === "Pools · dev · vesta" && (await page.evaluate(() => document.activeElement?.id)) === `pool-h-${chipPool}`,
    "the Pool chip of a request opens that Pool's section");
  await page.click('[data-view="telemetry"]');

  const state = await pairCtx.storageState();
  await pairCtx.close();

  // The not-paired screen: which Host this is and where, the command to copy with a name that follows the field, the
  // Fleet's other Hosts to be handed over from, and, since the dev server is reached at 127.0.0.1, the button that pairs
  // this browser without the terminal and the link with its QR code for another device.
  {
    const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    await p.goto(base);
    await p.locator("#pair-body").waitFor({ state: "visible", timeout: 15000 });
    check((await p.textContent("#pair-host")) === "dev" && (await p.textContent("#pair-addr")) === new URL(base).host,
      "the not-paired screen names the Host and the address it was opened at");
    const first = (await p.textContent("#pair-cmd")) ?? "";
    check(/^vesta ui pair [a-z0-9-]+$/.test(first), `the not-paired screen shows the command to copy (got "${first}")`);
    await p.fill("#pair-name", "My Phone");
    check((await p.textContent("#pair-cmd")) === "vesta ui pair my-phone", "the command follows the name field");
    check((await p.locator("#pair-peer-list a").count()) > 0 && (await p.locator("#pair-peer-list a").first().getAttribute("href"))?.endsWith("#handoff=dev"),
      "the not-paired screen links to the Fleet's other Hosts, each handing the browser over");
    check(await p.locator("#pair-local").isVisible(), "a page opened on the Host itself offers to pair without the terminal");
    await p.click(".pair-other > summary");
    await p.click("#pair-make");
    await p.locator("#pair-link svg").waitFor({ timeout: 15000 });
    check((await p.textContent("#pair-link")).includes("/ui/pair#code="), "the link for another device comes with its QR code");
    await p.screenshot({ path: path.join(outDir, "not-paired-dark.png"), fullPage: true });
    await p.click("#pair-here");
    await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
    check((await p.textContent("#host"))?.includes("dev"), "Pair this browser pairs it and shows the app");
    await ctx.close();
  }

  // Streams: a hidden tab holds none (a browser allows six connections per origin on HTTP/1.1, and forgotten tabs would
  // starve the one on screen), a shown one reopens them, and a stream that went quiet is replaced. EventSource is wrapped
  // to count the open ones; document.hidden and Date.now are overridden, since headless Chromium never hides a page.
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    await p.addInitScript(() => {
      window.__es = [];
      window.__skew = 0;
      const RealES = window.EventSource;
      window.EventSource = class extends RealES {
        constructor(...a) {
          super(...a);
          window.__es.push(this);
        }
      };
      const now = Date.now.bind(Date);
      Date.now = () => now() + window.__skew;
    });
    const open = () => p.evaluate(() => window.__es.filter((e) => e.readyState !== 2).length);
    const total = () => p.evaluate(() => window.__es.length);
    const setHidden = (hidden) => p.evaluate((h) => {
      Object.defineProperty(document, "hidden", { configurable: true, get: () => h });
      document.dispatchEvent(new Event("visibilitychange"));
    }, hidden);
    const settle = (want) => p.waitForFunction((n) => window.__es.filter((e) => e.readyState !== 2).length === n, want, { timeout: 10000 });

    await p.goto(base);
    await p.locator("#live-text").getByText(/Live/).waitFor({ timeout: 15000 });
    check((await open()) === 1, "a shown tab holds one stream");
    await setHidden(true);
    await settle(0);
    check((await open()) === 0, "a hidden tab closes its stream");
    await setHidden(false);
    await p.locator("#live-text").getByText(/Live/).waitFor({ timeout: 15000 });
    check((await open()) === 1, "a shown tab opens its stream again and says Live");

    // A stream quiet for 35 s is replaced: jump the page's clock 40 s and let the next tick notice.
    const before = await total();
    await p.evaluate(() => { window.__skew = 40000; });
    await p.waitForFunction((n) => window.__es.length > n, before, { timeout: 10000 });
    await settle(1);
    check((await open()) === 1, "a stream quiet for 35 s is replaced by one new stream");
    await p.locator("#live-text").getByText(/Live/).waitFor({ timeout: 15000 });

    // Fleet: one stream per Host, none while hidden, all back when shown.
    await p.goto(base + "#host=fleet");
    await p.locator("#act-fleet [data-trend=tps] canvas").waitFor({ timeout: 15000 });
    await p.waitForFunction(() => window.__es.filter((e) => e.readyState === 1).length > 1, null, { timeout: 15000 }).catch(() => {});
    await p.waitForTimeout(500);
    const hosts = await open();
    check(hosts > 1, `Fleet holds one stream per Host (${hosts})`);
    await setHidden(true);
    await settle(0);
    check((await open()) === 0, "a hidden Fleet tab closes every stream");
    await setHidden(false);
    await settle(hosts);
    check((await open()) === hosts, "a shown Fleet tab opens them again");
    await ctx.close();
  }

  // Layout: the rail does not move between views, a stopped model's card is compact, and a phone has a one-row top bar
  // with the window picker in the Telemetry card; a tap on a model there scrolls its detail into view.
  {
    const sideX = (p) => p.evaluate(() => Math.round(document.querySelector(".side").getBoundingClientRect().x));
    let ctx = await browser.newContext({ storageState: state, viewport: { width: 1400, height: 900 }, colorScheme: "dark" });
    let p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(base);
    await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
    const xs = [await sideX(p)];
    for (const view of ["models", "roles"]) {
      await p.click(`[data-view="${view}"]`);
      await p.waitForTimeout(300);
      xs.push(await sideX(p));
    }
    check(xs.every((x) => x === xs[0]), `the rail stays at one x across Telemetry, Models and Roles (${xs})`);
    check(await p.evaluate(() => document.getElementById("win").parentElement.id === "topbar"), "on a desktop the window picker is in the top bar");
    const labels = await p.evaluate(() => {
      const style = (el) => { const s = getComputedStyle(el); return `${s.fontSize}/${s.fontWeight}/${s.textTransform}`; };
      return [...document.querySelectorAll(".ro-k")].map(style);
    });
    // Basalt: a readout key is a mono micro-label, except a model alias, which keeps its case.
    const labelStyles = new Set(["11px/600/uppercase", "13px/600/none"]);
    check(labels.every((l) => labelStyles.has(l)), `every readout label is a micro-label or a model alias (${[...new Set(labels)]})`);
    await ctx.close();

    ctx = await browser.newContext({ storageState: state, viewport: { width: 390, height: 844 }, colorScheme: "dark" });
    p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(base);
    await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
    await p.click("#rail-toggle");
    const phone = await p.evaluate(() => ({
      bar: Math.round(document.querySelector(".topbar").getBoundingClientRect().height),
      win: Boolean(document.getElementById("win").closest(".panel-head")?.querySelector(".act-h")),
      cards: [...document.querySelectorAll("article.model:not(.unit).idle")].map((c) => ({ h: Math.round(c.getBoundingClientRect().height), foot: c.querySelector(".model-foot") !== null, why: c.querySelector(".reason") !== null, start: c.querySelector(".model-head button[data-act=up]") !== null })),
    }));
    check(phone.bar <= 64, `the phone's top bar is one row (${phone.bar} px)`);
    check(phone.win, "on a phone the window picker is in the first chart's head");
    check(phone.cards.length === 3 && phone.cards.every((c) => (c.why || c.h <= 120) && !c.foot && c.start), `stopped cards are compact, with Start in the head row (${JSON.stringify(phone.cards)})`);
    await p.click('[data-win="24h"]');
    check((await p.locator('[data-win="24h"]').getAttribute("aria-pressed")) === "true", "the window picker works from the card's head");
    await p.click('[data-view="models"]');
    await p.locator("#mlist [data-pick]").nth(1).waitFor({ timeout: 10000 });
    await p.evaluate(() => scrollTo(0, 0));
    await p.locator("#mlist [data-pick]").nth(1).click();
    await p.waitForTimeout(1200);
    const seen = await p.evaluate(() => ({ y: scrollY, top: document.getElementById("mdetail").getBoundingClientRect().top, vh: innerHeight }));
    check(seen.y > 0 && seen.top >= 0 && seen.top < seen.vh / 2, `a tap on a model scrolls its detail into view (${JSON.stringify(seen)})`);
    await ctx.close();
  }

  // The Pool graph: what the design got wrong stays right. A drop label sits on its own edge and no other edge runs under
  // it; a node's popover leaves the answer and the lit path in view; four members fit one 1440 x 900 screen with the
  // scenario bar; on a phone the graph is vertical and fits the width, and the bar is a sheet fixed to the bottom of the
  // screen. The bar's controls and the what-if switches of a popover ask the dry run again, live. Captures of the default
  // and a dropped-member request, of a what-if (a game holds the card) and of the phone sheet, dark and light.
  {
    // geometry reads a Pool's graph in screen pixels: its edges as points along their paths, the labels, nodes and answer as boxes.
    const geometry = (id) => document.querySelector(`#pool-${id}`) && (() => {
      const root = document.querySelector(`#pool-${id} .pg`);
      const box = (el) => { const r = el.getBoundingClientRect(); return { l: r.left, t: r.top, r: r.right, b: r.bottom }; };
      const points = (path) => {
        const m = path.getScreenCTM();
        const len = path.getTotalLength();
        return Array.from({ length: 121 }, (_, i) => { const q = path.getPointAtLength((len * i) / 120); const s = new DOMPoint(q.x, q.y).matrixTransform(m); return [s.x, s.y]; });
      };
      return {
        layout: root.dataset.layout,
        graph: box(root),
        sentence: box(document.querySelector(`#pool-${id} .pg-sentence`)),
        answer: box(root.querySelector(".pg-ans")),
        edges: [...root.querySelectorAll(".pg-svg path")].map((p) => ({ member: p.dataset.member ?? "", cls: p.getAttribute("class"), pts: points(p) })),
        labels: [...root.querySelectorAll(".pg-label")].map((el) => ({ member: el.dataset.member, ...box(el) })),
        nodes: [...root.querySelectorAll(".pg-node")].map((el) => ({ member: el.dataset.member, lit: el.hasAttribute("data-lit"), ...box(el) })),
      };
    })();
    const inside = (b, [x, y], pad = 0) => x > b.l - pad && x < b.r + pad && y > b.t - pad && y < b.b + pad;
    // choose picks a request to try and waits for every Pool's graph to be drawn again.
    const choose = async (p, id) => {
      let answered = 0;
      const count = (r) => { if (r.url().endsWith("/pools/explain")) answered++; };
      p.on("response", count);
      await p.click(`[data-preset="${id}"]`);
      for (let i = 0; i < 300 && answered < 3; i++) await p.waitForTimeout(50);
      p.off("response", count);
      await p.waitForTimeout(250);
    };
    const pools = ["auto", "default", "small"];
    for (const [name, width, height] of [["desktop", 1440, 900], ["phone", 390, 844]]) {
      const ctx = await browser.newContext({ storageState: state, viewport: { width, height }, colorScheme: "dark" });
      const p = await ctx.newPage();
      p.on("pageerror", (e) => pageErrors.push(String(e)));
      await p.goto(base);
      await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
      await p.click('[data-view="pools"]');
      await p.waitForFunction(() => document.querySelectorAll("#view-pools .pg").length === 3, null, { timeout: 15000 });
      await p.waitForTimeout(800);
      check((await p.locator("#view-pools .pg").first().getAttribute("data-layout")) === (name === "phone" ? "tall" : "wide"),
        `${name}: the graph is ${name === "phone" ? "vertical, down a spine" : "left to right"}`);
      check(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `${name}: the Pools view fits the width`);

      // Every request the scenario row offers, on every Pool: the geometry holds.
      const presets = await p.locator("[data-preset]").evaluateAll((els) => els.map((e) => e.dataset.preset));
      check(presets.length === 5, `${name}: five requests to try (got ${presets})`);
      let labelled = 0;
      for (const id of presets) {
        await choose(p, id);
        for (const pool of pools) {
          const g = await p.evaluate(geometry, pool);
          const lit = g.edges.filter((e) => e.cls.includes("lit")).length;
          const sent = (await p.locator(`#pool-${pool} .pg-sentence`).textContent()) ?? "";
          check(lit > 0 === !sent.startsWith("Nothing answers"), `${name}: ${pool} / ${id}: the path is lit exactly when something answers ("${sent}")`);
          for (const lab of g.labels) {
            labelled++;
            const own = g.edges.find((e) => e.member === lab.member && e.cls.startsWith("pg-edge"));
            const cx = (lab.l + lab.r) / 2, cy = (lab.t + lab.b) / 2;
            if (g.layout === "wide") {
              check(own.pts.some(([x, y]) => Math.abs(x - cx) < 8 && Math.abs(y - cy) < 3), `${name}: ${pool} / ${id}: the label of ${lab.member} is centred on its own edge`);
            }
            const crossed = g.edges.filter((e) => e.member !== lab.member).filter((e) => e.pts.some((pt) => inside(lab, pt)));
            check(crossed.length === 0, `${name}: ${pool} / ${id}: no other edge runs under the label of ${lab.member} (${crossed.map((e) => e.member || e.cls)})`);
            check(g.nodes.every((n) => lab.r <= n.l || lab.l >= n.r || lab.b <= n.t || lab.t >= n.b), `${name}: ${pool} / ${id}: the label of ${lab.member} touches no node`);
          }
          check(g.labels.every((a, i) => g.labels.every((b, j) => j <= i || a.r <= b.l || a.l >= b.r || a.b <= b.t || a.t >= b.b)), `${name}: ${pool} / ${id}: no two labels touch`);
        }
      }
      check(labelled >= 20, `${name}: the requests drop members (${labelled} labels checked)`);

      // A popover leaves the answer and the lit path visible, wherever the node is. On a phone it is a sheet fixed to the
      // bottom of the viewport: a tap pins it, the node scrolls into view above it, and the page can scroll the rest clear.
      await choose(p, "long");
      for (const pool of pools) {
        const nodes = await p.locator(`#pool-${pool} .pg-node`).count();
        for (let i = 0; i < nodes; i++) {
          const node = p.locator(`#pool-${pool} .pg-node`).nth(i);
          await node.scrollIntoViewIfNeeded();
          if (name === "desktop") await node.hover();
          else await node.locator(".pg-name").click();
          await p.waitForTimeout(120);
          const seen = await p.evaluate(([id, k]) => {
            const root = document.querySelector(`#pool-${id} .pg`);
            const node = root.querySelectorAll(".pg-node")[k];
            const box = (el) => { const r = el.getBoundingClientRect(); return { l: r.left, t: r.top, r: r.right, b: r.bottom, w: r.width }; };
            const lit = root.querySelector(".pg-node[data-lit]");
            const path = root.querySelector(".pg-svg.lit .pg-edge");
            const m = path?.getScreenCTM();
            const len = path?.getTotalLength() ?? 0;
            const pts = path ? Array.from({ length: 121 }, (_, j) => { const q = path.getPointAtLength((len * j) / 120); const s = new DOMPoint(q.x, q.y).matrixTransform(m); return [s.x, s.y]; }) : [];
            const pop = node.querySelector(".pg-pop");
            return { pop: box(pop), node: box(node), fixed: getComputedStyle(pop).position === "fixed", shown: getComputedStyle(pop).display !== "none", vh: innerHeight, ans: box(root.querySelector(".pg-ans")), lit: lit && lit !== node ? box(lit) : null, pts };
          }, [pool, i]);
          const where = `${name}: ${pool} node ${i + 1}`;
          const hits = (b) => !(seen.pop.r <= b.l || seen.pop.l >= b.r || seen.pop.b <= b.t || seen.pop.t >= b.b);
          if (name === "desktop") {
            check(seen.shown && seen.pop.w > 150, `${where}: the popover opens on hover`);
            check(!hits(seen.ans), `${where}: the popover leaves the answer visible`);
            check(!seen.lit || !hits(seen.lit), `${where}: the popover leaves the lit node visible`);
            check(!seen.pts.some((pt) => inside(seen.pop, pt)), `${where}: the popover leaves the lit path visible`);
          } else {
            check(seen.shown && seen.fixed && seen.pop.b <= seen.vh && seen.pop.t >= seen.vh * 0.5, `${where}: a tap opens the checks in a sheet fixed to the bottom of the screen (${JSON.stringify(seen.pop)})`);
            check(seen.node.t >= 0 && seen.node.b <= seen.pop.t, `${where}: the node scrolled into view above the sheet`);
            check(await p.evaluate(() => document.getElementById("pools-body").hasAttribute("data-sheet")), `${where}: the page has room to scroll the rest of the graph clear of the sheet`);
            await p.locator(".pg-node[data-open] .pg-close").click();
            check((await p.locator("#view-pools .pg-node[data-open]").count()) === 0, `${where}: the close button closes the sheet`);
          }
        }
      }
      await p.mouse.move(0, 0);

      if (name === "desktop") {
        await p.evaluate(() => scrollTo(0, 0));
        const four = await p.evaluate(geometry, "default");
        await p.locator("#pool-default").scrollIntoViewIfNeeded();
        const fit = await p.evaluate(() => { const r = document.querySelector("#pool-default .pg").getBoundingClientRect(); const s = document.querySelector("#pool-default .pg-sentence").getBoundingClientRect(); return { h: r.height, span: r.bottom - s.top }; });
        check(four.nodes.length === 4 && fit.span <= 900, `desktop: a Pool of four members fits one 1440 x 900 screen with its sentence (${Math.round(fit.span)} px)`);
        // A click keeps a popover open; Escape closes it; one at a time.
        const first = p.locator("#pool-auto .pg-node").first();
        await first.scrollIntoViewIfNeeded();
        await first.locator(".pg-name").click();
        await p.mouse.move(0, 0);
        check((await first.getAttribute("data-open")) === "1" && (await first.locator(".pg-pop").isVisible()), "desktop: a click keeps a node's popover open");
        // The open popover covers the nodes under it, so the next one is pinned from the keyboard.
        await p.locator("#pool-auto .pg-node").nth(1).locator(".pg-name").focus();
        await p.keyboard.press("Enter");
        check((await p.locator("#view-pools .pg-node[data-open]").count()) === 1 && (await p.locator("#pool-auto .pg-node").nth(1).getAttribute("data-open")) === "1", "desktop: one popover is pinned at a time");
        await p.keyboard.press("Escape");
        check((await p.locator("#view-pools .pg-node[data-open]").count()) === 0, "desktop: Escape closes it");
        await p.locator("#pool-auto .pg-node").first().locator(".pg-name").focus();
        check(await p.locator("#pool-auto .pg-node").first().locator(".pg-pop").isVisible(), "desktop: focusing a node opens its popover for the keyboard");
        await p.locator("#pool-auto .pg-node").first().locator(".pg-name").blur();

        // Motion: each path is drawn in 400 ms, the lit one stays and pulses every 2 s; reduced motion draws at once.
        const motion = await p.evaluate(() => { const s = (q) => getComputedStyle(document.querySelector(q)); return { draw: s("#pool-auto .pg-svg").animationDuration, lit: s("#pool-auto .pg-svg.lit").animationDelay, pulse: s("#pool-auto .pg-pulse").animationDuration, shown: s("#pool-auto .pg-pulse").display }; });
        check(motion.draw === "0.4s" && motion.pulse === "2s" && motion.shown !== "none", `desktop: paths are drawn over 400 ms and the lit path pulses every 2 s (${JSON.stringify(motion)})`);
        await p.emulateMedia({ reducedMotion: "reduce" });
        const still = await p.evaluate(() => { const s = (q) => getComputedStyle(document.querySelector(q)); return { draw: s("#pool-auto .pg-svg.lit").animationName, pulse: s("#pool-auto .pg-pulse").display, clip: s("#pool-auto .pg-svg.lit").clipPath }; });
        check(still.draw === "none" && still.pulse === "none" && still.clip === "none", `desktop: with reduced motion every path is drawn at once and nothing pulses (${JSON.stringify(still)})`);
        await p.emulateMedia({ reducedMotion: "no-preference" });
      }

      // The scenario bar. Each control asks the dry run again, once, for every Pool: a burst of changes is one round.
      const phone = name === "phone";
      const asked = [];
      p.on("request", (r) => { if (r.url().endsWith("/pools/explain") && r.method() === "POST") asked.push(JSON.parse(r.postData())); });
      // rerun does act and waits for want answers of the dry run and the graphs drawn again.
      const rerun = async (act, want = 3) => {
        let answered = 0;
        const count = (r) => { if (r.url().endsWith("/pools/explain")) answered++; };
        p.on("response", count);
        asked.length = 0;
        await act();
        for (let i = 0; i < 300 && answered < want; i++) await p.waitForTimeout(50);
        p.off("response", count);
        await p.waitForTimeout(300);
      };
      const bodyOf = (pool, whatIf = false) => asked.filter((b) => b.model === pool && Boolean(b.what_if) === whatIf).at(-1);
      const sentenceOf = async (pool) => ((await p.locator(`#pool-${pool} .pg-sentence`).textContent()) ?? "").trim();
      // setSheet opens or collapses the phone's sheet.
      const setSheet = async (open) => {
        if (!phone) return;
        if ((await p.locator(".pg-handle").getAttribute("aria-expanded")) !== String(open)) await p.locator(".pg-handle").click();
      };
      const barBox = () => p.evaluate(() => {
        const b = document.querySelector(".pg-scenario");
        const r = b.getBoundingClientRect();
        const shown = (q) => { const e = b.querySelector(q); return Boolean(e) && getComputedStyle(e).display !== "none" && e.getBoundingClientRect().height > 0; };
        return { pos: getComputedStyle(b).position, top: r.top, bottom: r.bottom, h: r.height, vh: innerHeight, handle: shown(".pg-handle"), seg: shown(".seg"), more: shown(".pg-sc-more"), slider: shown("#pg-tokens"),
          win: b.querySelector(".pg-sc-win").textContent.trim(), expanded: b.querySelector(".pg-handle").getAttribute("aria-expanded"),
          controls: ["#pg-tokens", '[data-sc="tools"]', '[data-sc="images"]', "#pg-harness", "#pg-role", "#pg-effort", "[data-sc-fresh]"].map((q) => [q, shown(q)]) };
      });
      await p.evaluate(() => scrollTo(0, 0));
      await choose(p, "short");
      let bar = await barBox();
      if (phone) {
        // Collapsed: the presets and the winner sentence, in a sheet fixed to the bottom of the screen, whatever the page scroll.
        check(bar.pos === "fixed" && Math.abs(bar.bottom - bar.vh) < 1 && bar.handle && bar.seg && !bar.more && bar.expanded === "false", `phone: the scenario bar is a sheet fixed to the bottom, collapsed (${JSON.stringify({ pos: bar.pos, bottom: bar.bottom, vh: bar.vh })})`);
        check(bar.win.startsWith("auto: inkling answers") && bar.h < bar.vh * 0.3, `phone: collapsed it shows the presets and the winner sentence in a small sheet ("${bar.win}", ${Math.round(bar.h)} px)`);
        await p.evaluate(() => scrollTo(0, 700));
        bar = await barBox();
        check(Math.abs(bar.bottom - bar.vh) < 1, "phone: the sheet stays at the bottom of the screen when the page scrolls");
        check(await p.evaluate((h) => parseFloat(getComputedStyle(document.getElementById("pools-body")).paddingBottom) >= h, bar.h), "phone: the page has room under the last Pool for the collapsed sheet");
        await p.evaluate(() => scrollTo(0, 0));
        await p.locator(".pg-handle").click();
        await p.waitForTimeout(200);
        bar = await barBox();
        check(bar.expanded === "true" && bar.more && bar.slider && bar.controls.every(([, shown]) => shown), `phone: open, the sheet shows every control (${bar.controls.filter(([, shown]) => !shown).map(([q]) => q)})`);
        check(bar.pos === "fixed" && Math.abs(bar.bottom - bar.vh) < 1 && bar.h <= bar.vh * 0.85, `phone: open, the sheet still fits the screen (${Math.round(bar.h)} of ${bar.vh} px)`);
        await p.locator(".pg-handle").focus();
        await p.keyboard.press("Escape");
        check((await barBox()).expanded === "false", "phone: Escape collapses the sheet");
        await setSheet(true);
        await p.waitForTimeout(150);
      } else {
        check(bar.pos !== "fixed" && !bar.handle && bar.seg && bar.controls.every(([, shown]) => shown), "desktop: the scenario bar is in the page with every control shown, and has no handle");
        const fit = await p.evaluate(() => { const b = document.querySelector(".pg-scenario").getBoundingClientRect(); const g = document.querySelector("#pool-auto .pg").getBoundingClientRect(); return { span: g.bottom - b.top, bar: b.height }; });
        check(fit.span <= 900, `desktop: the scenario bar and a Pool's graph fit one 1440 x 900 screen (${Math.round(fit.span)} px, the bar ${Math.round(fit.bar)})`);
      }
      // Every control is 44 px to touch.
      const small = await p.evaluate(() => [...document.querySelectorAll(".pg-scenario button, .pg-scenario .pg-sw, .pg-scenario .pbox, .pg-scenario input[type=range]")]
        .filter((e) => getComputedStyle(e).display !== "none" && e.getBoundingClientRect().height > 0 && e.getBoundingClientRect().height < 44).map((e) => `${e.className || e.tagName} ${Math.round(e.getBoundingClientRect().height)}`));
      check(small.length === 0, `${name}: every control of the scenario bar is at least 44 px tall (${small})`);

      // The prompt-size slider: a burst of changes is one round, the size is read out, no preset stays pressed.
      await rerun(async () => { await p.locator("#pg-tokens").fill("500"); await p.waitForTimeout(40); await p.locator("#pg-tokens").fill("600"); });
      check(asked.length === 3 && asked.every((b) => b.shape.prompt_tokens === 64000), `${name}: the slider asks every Pool once, for 64k tokens (${asked.map((b) => `${b.model}:${b.shape.prompt_tokens}`)})`);
      check((await p.locator("#pg-tokens-out").textContent()) === "64k tokens" && (await p.locator('[data-preset][aria-pressed="true"]').count()) === 0, `${name}: the slider reads 64k tokens and no preset is pressed`);
      check(/^6[4-9]k tokens$/.test((await p.locator("#pool-auto .pg-box.pg-req .pg-t").textContent()) ?? ""), `${name}: the graph's request is the size the slider set`);
      // Tools and Images.
      await rerun(() => p.locator('[data-sc="tools"]').check());
      check(asked.length === 3 && asked.every((b) => b.shape.tools === true), `${name}: the Tools switch asks with tools`);
      await rerun(() => p.locator('[data-sc="images"]').check());
      check(asked.every((b) => b.shape.images === 1), `${name}: the Images switch asks with an image`);
      await choose(p, "short");
      check(!(await p.locator('[data-sc="images"]').isChecked()) && !(await p.locator('[data-sc="tools"]').isChecked()) && (await p.locator("#pg-tokens-out").textContent()) === "8k tokens", `${name}: a preset sets the controls to its request`);
      await choose(p, "image");
      check(await p.locator('[data-sc="images"]').isChecked(), `${name}: the Image preset turns Images on`);
      // Harness, Role and reasoning effort.
      check((await p.locator("#pg-role").isDisabled()) && (await p.locator("#pg-effort").locator("xpath=ancestor::div[contains(@class,'pfield')]").textContent())?.includes("no rule reads it yet"), `${name}: with no Harness there is no Role to pick, and the effort says no rule reads it yet`);
      await rerun(() => p.locator("#pg-harness").selectOption("omp"));
      check(asked.length === 3 && asked.every((b) => b.client.harness === "omp" && !b.client.role), `${name}: a Harness asks with no Role of its own`);
      const roleOpts = await p.locator("#pg-role option").evaluateAll((os) => os.map((o) => o.value).filter(Boolean));
      check(["plan", "smol"].every((r) => roleOpts.includes(r)) && !(await p.locator("#pg-role").isDisabled()), `${name}: its Roles are offered (${roleOpts})`);
      await rerun(() => p.locator("#pg-role").selectOption("plan"));
      check(JSON.stringify(bodyOf("default").client) === '{"harness":"omp","role":"plan"}' && JSON.stringify(bodyOf("auto").client) === '{"harness":"omp"}', `${name}: a Role goes only to a Pool it points at`);
      await rerun(() => p.locator("#pg-effort").selectOption("high"));
      check(asked.every((b) => b.shape.effort === "high"), `${name}: the reasoning effort goes in the shape`);
      // Asking the peers again: that run, and only that run, is fresh.
      await rerun(() => p.locator("[data-sc-fresh]").click());
      check(asked.length === 3 && asked.every((b) => b.fresh === true), `${name}: "Ask the peers again now" asks with fresh`);
      await rerun(() => p.locator('[data-sc="tools"]').uncheck());
      check(asked.every((b) => !b.fresh), `${name}: the next change reads the peers' cached state again`);
      await choose(p, "short");
      await setSheet(false);

      // What-if: a game holds dev's card. inkling, which the request went to, no longer fits and the answer moves to glimmer;
      // the node has a dot, the graph says it is a what-if, and the popover stays open with the keyboard on its switch.
      const ink = '#pool-auto .pg-node[data-member="inkling"]';
      await p.locator(ink).scrollIntoViewIfNeeded();
      check((await sentenceOf("auto")).startsWith("inkling answers"), `${name}: a Pool answers with inkling before a what-if`);
      await p.locator(`${ink} .pg-name`).click();
      await p.locator(`${ink} [data-whatif="card_taken"]`).waitFor({ state: "visible" });
      check((await p.locator(`${ink} [data-whatif]`).evaluateAll((els) => els.map((e) => e.dataset.whatif))).join() === "loaded,host_down,card_taken", `${name}: a member of this Host has the Loaded, Host down and Game holds the card switches`);
      check((await p.locator('#pool-auto .pg-node[data-member="glimmer"] [data-whatif]').evaluateAll((els) => els.map((e) => e.dataset.whatif))).join() === "loaded,host_down", `${name}: a member on a peer has no game switch: it holds this Host's card only`);
      check((await p.locator("#pool-default .pg-node [data-whatif=plan_over_pace]").count()) === 2, `${name}: a Provider member's switch is Over pace`);
      await p.evaluate(() => { document.querySelector("#pool-auto .pg-svg.lit").dataset.stale = "1"; });
      await rerun(() => p.locator(`${ink} [data-whatif="card_taken"]`).check(), 2);
      check(asked.length === 2 && JSON.stringify(bodyOf("auto", true).what_if) === '{"card_taken":true,"members":{"inkling":{"loaded":false}}}' && !bodyOf("auto", false)?.what_if, `${name}: only this Pool is asked again, with the what-if and without it (${JSON.stringify(asked.map((b) => b.what_if ?? null))})`);
      check((await sentenceOf("auto")).startsWith("glimmer answers"), `${name}: with a game on the card the fallback answers (${await sentenceOf("auto")})`);
      check((await p.locator("#pool-auto .pg-node .pg-dot").count()) === 1 && (await p.locator(`${ink}[data-differs]`).count()) === 1 && (await p.locator("#pool-auto .pg-whatif-note").count()) === 1 && (await p.locator("#pool-default .pg-dot, #pool-default .pg-whatif-note").count()) === 0, `${name}: the member it changed has a dot, the Pool says it is a what-if, no other Pool does`);
      check((await p.locator("#pool-auto .pg-svg.lit[data-stale]").count()) === 0 && /pg-draw-[xy]/.test(await p.evaluate(() => getComputedStyle(document.querySelector("#pool-auto .pg-svg.lit")).animationName)), `${name}: the lit path is drawn again, with the path-draw animation`);
      check((await p.locator(`${ink}[data-open]`).count()) === 1 && (await p.evaluate(() => document.activeElement?.dataset?.whatif)) === "card_taken" && (await p.locator(`${ink} [data-whatif="card_taken"]`).isChecked()), `${name}: the popover stays open and the keyboard stays on the switch`);
      if (!phone) {
        const hit = await p.evaluate(() => {
          const root = document.querySelector("#pool-auto .pg");
          const box = (el) => { const r = el.getBoundingClientRect(); return { l: r.left, t: r.top, r: r.right, b: r.bottom }; };
          const pop = box(document.querySelector('#pool-auto .pg-node[data-member="inkling"] .pg-pop'));
          const meets = (b) => !(pop.r <= b.l || pop.l >= b.r || pop.b <= b.t || pop.t >= b.b);
          const path = root.querySelector(".pg-svg.lit .pg-edge");
          const m = path.getScreenCTM();
          const len = path.getTotalLength();
          const pts = Array.from({ length: 121 }, (_, j) => { const q = path.getPointAtLength((len * j) / 120); const s = new DOMPoint(q.x, q.y).matrixTransform(m); return [s.x, s.y]; });
          return { answer: meets(box(root.querySelector(".pg-ans"))), path: pts.some(([x, y]) => x > pop.l && x < pop.r && y > pop.t && y < pop.b) };
        });
        check(!hit.answer && !hit.path, "desktop: with the switches in it, the popover still leaves the answer and the lit path visible");
      }
      await p.locator(`${ink} [data-whatif-reset]`).click();
      await p.waitForTimeout(100);
      await rerun(async () => {}, 2);
      check((await sentenceOf("auto")).startsWith("inkling answers") && (await p.locator("#pool-auto .pg-dot, #pool-auto .pg-whatif-note").count()) === 0 && !asked.at(-1).what_if, `${name}: Reset to real state puts the Pool back`);
      // The whole Pool's note resets it too; a Provider member has Over pace.
      await rerun(() => p.locator(`${ink} [data-whatif="host_down"]`).check(), 2);
      check((await sentenceOf("auto")).startsWith("glimmer answers") && (await p.locator("#pool-auto .pg-whatif-note").count()) === 1, `${name}: Host down drops the member`);
      await rerun(() => p.locator("#pool-auto [data-whatif-reset-all]").click(), 1);
      check((await sentenceOf("auto")).startsWith("inkling answers") && (await p.locator("#pool-auto .pg-whatif-note").count()) === 0, `${name}: the Pool's note resets all its what-ifs`);
      const prov = '#pool-default .pg-node[data-member^="max:claude-opus"]';
      await p.locator(prov).scrollIntoViewIfNeeded();
      if (!phone) await p.locator(prov).hover();
      else await p.locator(`${prov} .pg-name`).click();
      await rerun(() => p.locator(`${prov} [data-whatif="plan_over_pace"]`).check(), 2);
      check(JSON.stringify(bodyOf("default", true).what_if.members) === '{"max:claude-opus-5-5":{"plan_over_pace":true}}' && (await p.locator(`${prov}[data-differs]`).count()) === 1, `${name}: Over pace sets the Plan of a Provider member ahead of Pace`);
      await p.locator(`${prov} [data-whatif-reset]`).click();
      await rerun(async () => {}, 1);
      check((await p.locator("#pool-default .pg-dot").count()) === 0, `${name}: a member's Reset to real state takes only its own back`);
      if (!phone) {
        // The keyboard: a name opens its popover, Tab reaches the first switch, Space turns it.
        await p.keyboard.press("Shift");
        await p.locator('#pool-auto .pg-node[data-member="glimmer"] .pg-name').focus();
        await p.keyboard.press("Tab");
        check((await p.evaluate(() => document.activeElement?.dataset?.whatif)) === "loaded", "desktop: Tab goes from a node's name to the first switch of its popover");
        await rerun(() => p.keyboard.press("Space"), 2);
        check(JSON.stringify(bodyOf("auto", true).what_if) === '{"members":{"glimmer":{"loaded":true}}}' && (await p.evaluate(() => document.activeElement?.dataset?.whatif)) === "loaded", "desktop: Space turns a switch, and the keyboard stays on it");
        await p.keyboard.press("Escape");
        await rerun(() => p.locator("#pool-auto [data-whatif-reset-all]").click(), 1);
      } else {
        await p.locator(".pg-node[data-open] .pg-close").click().catch(() => {});
      }
      await p.mouse.move(0, 0);
      // Back to the real state for the captures.
      check((await p.locator("#view-pools .pg-whatif-note, #view-pools .pg-dot").count()) === 0, `${name}: nothing is left of the what-ifs`);

      // The captures: the default request and one that drops members, dark and light; a what-if (a game holds dev's card);
      // on a phone, the sheet collapsed and open.
      for (const scheme of ["dark", "light"]) {
        await p.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
        for (const id of ["short", "long"]) {
          await choose(p, id);
          await p.evaluate((phone) => (phone ? document.querySelector(".pg-scenario").scrollIntoView() : scrollTo(0, 0)), name === "phone");
          await p.screenshot({ path: path.join(outDir, `pools-graph-${id}-${name}-${scheme}.png`), fullPage: false });
        }
        await choose(p, "short");
        if (phone) {
          await p.evaluate(() => scrollTo(0, 0));
          await p.screenshot({ path: path.join(outDir, `pools-sheet-collapsed-phone-${scheme}.png`), fullPage: false });
          await setSheet(true);
          await p.waitForTimeout(200);
          await p.screenshot({ path: path.join(outDir, `pools-sheet-open-phone-${scheme}.png`), fullPage: false });
          await setSheet(false);
        }
        await rerun(() => p.locator(`${ink} .pg-name`).click().then(() => p.locator(`${ink} [data-whatif="card_taken"]`).check()), 2);
        await p.keyboard.press("Escape");
        await p.evaluate(() => document.activeElement?.blur());
        await p.mouse.move(0, 0);
        await setSheet(false);
        await p.evaluate((phone) => (phone ? document.querySelector("#pool-auto .pg-sentence").scrollIntoView({ block: "start" }) : scrollTo(0, 60)), phone);
        await p.waitForTimeout(300);
        await p.screenshot({ path: path.join(outDir, `pools-graph-whatif-${name}-${scheme}.png`), fullPage: false });

        await rerun(() => p.locator("#pool-auto [data-whatif-reset-all]").click(), 1);
      }
      await ctx.close();
    }
  }

  const shots = [
    { name: "deck-dark", width: 1280, height: 800, scheme: "dark" },
    { name: "deck-light", width: 1280, height: 800, scheme: "light" },
    { name: "phone-dark", width: 390, height: 844, scheme: "dark" },
    { name: "phone-light", width: 390, height: 844, scheme: "light" },
    { name: "models-deck-dark", width: 1280, height: 800, scheme: "dark", hash: "#models" },
    { name: "models-phone-light", width: 390, height: 844, scheme: "light", hash: "#models" },
    { name: "models-room-deck-dark", width: 1280, height: 800, scheme: "dark", hash: "#models", pick: "atlas-120b" },
    { name: "models-room-phone-dark", width: 390, height: 844, scheme: "dark", hash: "#models", pick: "atlas-120b" },
    { name: "peer-deck-dark", width: 1280, height: 800, scheme: "dark", hash: "#host=dev-peer" },
    { name: "peer-phone-dark", width: 390, height: 844, scheme: "dark", hash: "#host=dev-peer" },
    { name: "down-deck-dark", width: 1280, height: 800, scheme: "dark", hash: "#host=dev-down" },
    { name: "fleet-deck-dark", width: 1280, height: 800, scheme: "dark", hash: "#host=fleet" },
    { name: "fleet-deck-light", width: 1280, height: 800, scheme: "light", hash: "#host=fleet" },
    { name: "fleet-phone-dark", width: 390, height: 844, scheme: "dark", hash: "#host=fleet" },
    { name: "roles-deck-dark", width: 1280, height: 800, scheme: "dark", hash: "#view=roles" },
    { name: "roles-deck-light", width: 1280, height: 800, scheme: "light", hash: "#view=roles" },
    { name: "roles-phone-light", width: 390, height: 844, scheme: "light", hash: "#view=roles" },
  ];
  for (const s of shots) {
    const ctx = await browser.newContext({
      storageState: state,
      viewport: { width: s.width, height: s.height },
      colorScheme: s.scheme,
    });
    const p = await ctx.newPage();
    await p.goto(base + (s.hash || ""));
    await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
    if (s.pick) {
      await p.locator(`#mlist [data-pick="${s.pick}"]`).click();
      await p.locator(".mstrip").waitFor({ timeout: 10000 });
    } else if (s.hash === "#models") {
      await p.locator('#mlist [data-pick="inkling-2-mini"]').click();
      await p.locator('[data-edit="dev/inkling-2-mini.dev.256k"]').click();
      await p.locator("#pv-argv").getByText("--ctx").waitFor({ timeout: 10000 });
    } else if (s.hash === "#host=dev-down") {
      await p.locator("#view-message h2").waitFor({ timeout: 15000 });
    } else if (s.hash === "#view=roles") {
      await p.locator(".plans-table").waitFor({ timeout: 15000 });
      const tags = await p.locator('.roles-table .exam[data-exam="main"] [data-exam-status]').evaluateAll((els) => els.map((e) => e.dataset.examStatus).sort());
      check(tags.join() === "failed,missing,passed,reference" && (await p.locator(".roles-table .exam").count()) === 1,
        `${s.name}: the Role an Exam covers shows each Pool member's status, and no other Role does (got ${tags.join()})`);
    } else if (s.hash === "#host=fleet") {
      await p.locator("#act-fleet [data-trend=tps] canvas").waitFor({ timeout: 15000 });
      await p.waitForTimeout(500);
    } else {
      await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
      if (!s.hash) {
        // Recent requests: the id is in every row's title; only the phone layout writes it out, under the numbers.
        const rid = await p.evaluate(() => {
          const row = document.querySelector("#req-rows tr[data-id]");
          const cell = row?.querySelector(".c-rid");
          return { title: row?.title ?? "", text: cell?.textContent ?? "", shown: cell ? getComputedStyle(cell).display !== "none" : false };
        });
        const wide = s.width > 770;
        check(/^Request ID req_[0-9a-f]{12}$/.test(rid.title) && rid.title.endsWith(rid.text) && rid.shown === !wide,
          `${s.name}: a request row carries its id (${JSON.stringify(rid)}), written out only on a phone`);
      }
    }
    const file = path.join(outDir, `${s.name}.png`);
    await p.screenshot({ path: file, fullPage: true });
    check(true, `screenshot ${file}`);
    await ctx.close();
  }

  // The theme pick: Auto follows the OS, Dark and Light are kept across a reload; then the Roles view's Plans card.
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(base);
    await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
    const theme = () => p.evaluate(() => document.documentElement.dataset.theme);
    check((await theme()) === "dark", "Auto shows dark under a dark OS");
    await p.emulateMedia({ colorScheme: "light" });
    await p.waitForFunction(() => document.documentElement.dataset.theme === "light", null, { timeout: 5000 });
    check(true, "Auto follows the OS when it turns light");
    await p.click("#theme-btn");
    check((await theme()) === "dark" && (await p.evaluate(() => localStorage.getItem("vesta.theme"))) === "dark", "Dark overrides a light OS and is stored");
    await p.reload();
    await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
    check((await theme()) === "dark" && (await p.locator("#theme-btn").getAttribute("data-choice")) === "dark",
      "the pick survives a reload");
    await p.click("#theme-btn");
    await p.click("#theme-btn");
    check((await theme()) === "light" && (await p.evaluate(() => localStorage.getItem("vesta.theme"))) === null, "Auto again follows the OS and drops the stored pick");
    await p.evaluate(() => { location.hash = "#view=roles"; });
    await p.locator(".plans-table").waitFor({ timeout: 15000 });
    const plans = await p.locator(".plans-table tbody tr").count();
    const text = (await p.textContent(".plans-table")) ?? "";
    check(plans === 5 && text.includes("ahead of Pace, so it goes last") && text.includes("out of quota") && text.includes("pays per token"),
      `the Plans card lists each Plan and what Pace does to it (${plans} rows)`);
    check((await p.locator(".plans-table tr.stale").count()) === 1, "a Plan whose reading is stale is marked");
    // The judge's keys act inside the judge only: a stray 1, 2, 3 or u elsewhere on the page changes no verdict.
    await openPairwise(p);
    await p.locator("button[data-judge]:not([disabled])").first().click();
    await p.locator("#judge .verdict").first().waitFor({ timeout: 15000 });
    const judged = () => p.textContent("#judge .panel-head .num");
    const before = await judged();
    await p.evaluate(() => document.activeElement?.blur());
    await p.keyboard.press("1");
    await p.waitForTimeout(500);
    check((await judged()) === before, "a judge key pressed with the focus outside the judge does nothing");
    await p.focus("#judge-h");
    await p.keyboard.press("1");
    await p.waitForFunction((was) => document.querySelector("#judge .panel-head .num")?.textContent !== was, before, { timeout: 15000 });
    check(true, "the same key inside the judge gives a verdict");
    check((await p.locator("#judge pre[role=region][tabindex='0'][aria-label]").count()) > 0, "the judge's texts are focusable regions");
    await ctx.close();
  }

  // Last, because a forced start that reaches Ready makes the Fleet's Models view call that recipe runnable. A start
  // refused for room says so in the UI's words, with a button that starts it anyway (a forced start).
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(base);
    await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
    await p.click('[data-act="up"][data-model="atlas"]');
    await p.locator("#toast.show .toast-act").waitFor({ timeout: 30000 });
    check(await p.evaluate(() => document.activeElement?.classList.contains("toast-act")), "a toast's button takes focus");
    await p.waitForFunction(() => document.getElementById("toast-alert").textContent.includes("Needs 4096 GiB RAM"), null, { timeout: 5000 });
    check(true, "a failure is spoken from the alert region");
    await p.keyboard.press("Escape");
    check(await p.evaluate(() => document.activeElement?.dataset?.model === "atlas" && document.activeElement.dataset.act === "up"), "Escape closes the toast and focus returns to atlas's Start");
    await p.waitForTimeout(400);
    check(await p.evaluate(() => getComputedStyle(document.getElementById("toast")).visibility === "hidden"), "a closed toast is hidden from the accessibility tree and the tab order");
    await p.click('[data-act="up"][data-model="atlas"]');
    await p.locator("#toast.show .toast-act").waitFor({ timeout: 30000 });
    const refused = (await p.textContent("#toast")) ?? "";
    check(refused.includes("Needs 4096 GiB RAM") && !refused.includes("vesta "), `a no-room start names the shortfall and no CLI command (got "${refused}")`);
    check((await p.textContent("#toast .toast-act")) === "Start anyway", "the toast offers Start anyway");
    await p.screenshot({ path: path.join(outDir, "toast-no-room.png") });
    await p.click("#toast .toast-act");
    await card(p, "atlas").getByText("Running", { exact: true }).waitFor({ timeout: 30000 });
    check(true, "Start anyway starts the model that was refused");
    await p.click('[data-act="down"][data-model="atlas"]');
    await card(p, "atlas").getByText("Stopped", { exact: true }).waitFor({ timeout: 30000 });
    await ctx.close();
  }

  // Models and Roles under Fleet work from this Host, and the page says so.
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(`${base}#host=fleet&view=models`);
    await p.locator("#app-view").waitFor({ state: "visible", timeout: 15000 });
    await p.locator("#hostnote").waitFor({ state: "visible", timeout: 10000 });
    check((await p.textContent("#hostnote")).includes("Models, Roles and Exams work from dev here"), "Fleet's Models view says it works from this Host");
    await p.locator("#mlist [data-pick]").first().waitFor({ timeout: 10000 });
    await p.screenshot({ path: path.join(outDir, "fleet-models-deck-dark.png") });
    await p.click('[data-view="roles"]');
    check((await p.textContent("#hostnote")).includes("Models, Roles and Exams work from dev here"), "Fleet's Roles view says so too");
    await p.click('[data-view="telemetry"]');
    check(await p.locator("#hostnote").isHidden(), "Fleet's Telemetry has no such line");
    await ctx.close();
  }

  // State across Host switches. Each case slows or fails the replies of the Host being loaded, switches, and looks at
  // what the page shows (and sends) in the meantime. Last: Judge all's verdict stays in the fake Auditions.
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const newPage = async () => {
      const p = await ctx.newPage();
      p.on("pageerror", (e) => pageErrors.push(String(e)));
      return p;
    };
    const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
    const reaches = (promise) => promise.then(() => true, () => false);
    // slow answers the calls matching re after ms (a page closed meanwhile no longer takes the reply).
    const slow = (p, re, ms) => p.route(re, async (route) => {
      await sleep(ms);
      await route.continue().catch(() => {});
    });
    const posts = (p) => {
      const urls = [];
      p.on("request", (r) => { if (r.method() === "POST") urls.push(new URL(r.url()).pathname); });
      return urls;
    };

    // Models: while the peer loads, the rows and buttons of the Host before are gone, so no Start goes to the peer.
    {
      const p = await newPage();
      const sent = posts(p);
      await slow(p, /\/ui\/api\/hosts\/dev-peer\/(status|models)/, 3000);
      await p.goto(`${base}#view=models&model=inkling-2-mini`);
      await p.locator("#mdetail button[data-act]").first().waitFor({ timeout: 15000 });
      await pickHost(p, "dev-peer");
      check((await p.locator("#mlist [data-pick]").count()) === 0 && (await p.locator("#mdetail button").count()) === 0,
        "after a Host switch Models shows no row or button of the Host before while the next one loads");
      await p.locator("#mlist [data-pick]").first().waitFor({ timeout: 15000 });
      check(sent.filter((u) => u.endsWith("/up")).length === 0, "and nothing was started meanwhile");
      await p.close();
    }

    // Roles: the same, and a Save to Cookbook cannot reach the next Host.
    {
      const p = await newPage();
      const sent = posts(p);
      await slow(p, /\/ui\/api\/hosts\/dev-peer\/(roles|plans|auditions)/, 3000);
      await p.goto(`${base}#view=roles`);
      await openPairwise(p);
      await p.locator("#roles-summary button[data-save]").first().waitFor({ timeout: 15000 });
      await pickHost(p, "dev-peer");
      check((await p.locator("#roles-summary button[data-save]").count()) === 0 && ((await p.textContent("#roles-summary")) ?? "").includes("Loading"),
        "after a Host switch Roles shows Loading, not the Host before's Save buttons");
      await p.locator("#roles-summary button[data-save], #roles-summary .empty-h, #roles-summary .roles-table").first().waitFor({ timeout: 15000 });
      check(sent.filter((u) => u.endsWith("/auditions/save")).length === 0, "and nothing was saved meanwhile");
      await p.close();
    }

    // A window read that answers late is not drawn over the Host or window picked since.
    {
      const p = await newPage();
      const gib = async () => /\/ ([\d.]+) GiB/.exec((await p.textContent('#act-host [data-metric="vram"]')) ?? "")?.[1];
      await p.goto(base);
      await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
      const own = await gib();
      await slow(p, /\/ui\/api\/activity\?window=24h/, 3000);
      await p.click('button[data-win="24h"]');
      await pickHost(p, "dev-peer");
      await p.locator("#host").getByText("via dev").waitFor({ timeout: 15000 });
      await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
      await sleep(500);
      const peer = await gib();
      check(peer && peer !== own, `the fake peer's VRAM differs from this Host's (${peer} / ${own} GiB)`);
      await sleep(3500);
      check((await gib()) === peer, "a 24h reply for the Host before is not drawn over the peer's window");
      await p.close();
    }
    {
      const p = await newPage();
      const step = async () => (await p.textContent("#act-host .act-about")) ?? "";
      await p.goto(base);
      await p.locator("#act-host .ah-chart canvas").waitFor({ timeout: 15000 });
      let late = false;
      await p.route(/\/ui\/api\/activity\?window=7d/, async (route) => {
        await sleep(3000);
        await route.continue().catch(() => {});
        late = true;
      });
      await p.click('button[data-win="7d"]');
      await p.click('button[data-win="24h"]');
      await p.waitForFunction(() => document.querySelector('button[data-win="24h"]').getAttribute("aria-pressed") === "true");
      await sleep(1500);
      const picked = await step(); // the 24h window's bars are 15 min, 7d's two hours
      while (!late) await sleep(100);
      await sleep(700);
      check(picked.includes("15 min") && (await step()) === picked, `a 7d reply that comes after 24h was picked is not drawn (${picked}, then ${await step()})`);
      await p.close();
    }

    // A Host whose load fails is tried again: the page does not stay on Connecting with the Host before's rows.
    {
      const p = await newPage();
      await p.goto(`${base}#host=dev-peer`);
      await card(p, "glimmer").waitFor({ timeout: 15000 });
      let failed = 0;
      await p.route(/\/ui\/api\/status$/, (route) => {
        if (failed++ === 0) return route.fulfill({ status: 503, contentType: "application/json", body: JSON.stringify({ error: "restarting" }) });
        return route.continue();
      });
      await pickHost(p, "dev");
      const stopped = await reaches(p.waitForFunction(() => document.getElementById("live-text").textContent !== "Connecting…", null, { timeout: 2500 }));
      check(stopped && failed === 1, "a failed load of this Host stops saying Connecting…");
      check(await reaches(card(p, "atlas").waitFor({ timeout: 10000 })) && failed >= 2, "and loads this Host again by itself");
      check(await reaches(p.locator("#live-text").getByText(/Live/).waitFor({ timeout: 15000 })), "with its live stream");
      await p.close();
    }

    // The editor's profile read that answers after another model or Host was picked does not open the editor.
    {
      const p = await newPage();
      await p.goto(`${base}#view=models&model=inkling-2-mini`);
      await p.locator('#mdetail button[data-edit]').first().waitFor({ timeout: 15000 });
      await slow(p, /\/ui\/api\/profiles/, 2000);
      await p.locator('#mdetail button[data-edit]').first().click();
      await p.click('#mlist [data-pick="coder-3d"]');
      await sleep(3000);
      check(await p.locator("#editor").isHidden(), "the editor does not open under a model picked while its profile was loading");
      await p.close();
    }

    // A next pair that fails after the Host was switched is the old Host's business: no error, no panel unlocked.
    {
      const p = await newPage();
      const toasts = [];
      await p.goto(`${base}#view=roles`);
      await p.locator("#evidence").waitFor({ timeout: 15000 });
      await openPairwise(p);
      await p.locator("button[data-judge-all]").waitFor({ timeout: 15000 });
      await p.click("button[data-judge-all]");
      await p.locator('#judge button[data-pick="A"]').waitFor({ timeout: 15000 });
      await p.route(/\/ui\/api\/auditions\/next/, async (route) => {
        await sleep(2000);
        await route.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ error: "boom" }) }).catch(() => {});
      });
      await p.click('#judge button[data-pick="A"]');
      await pickHost(p, "dev-peer");
      for (let i = 0; i < 30; i++) {
        toasts.push((await p.textContent("#toast")) ?? "");
        await sleep(100);
      }
      check(!toasts.some((t) => t.includes("Cannot set properties") || t.includes("next pair")), "a failed next pair after a Host switch raises no error");
      await p.close();
    }
    await ctx.close();
  }

  // Evidence: the Role's Exam results come first with the Audition collapsed under them. A run shows its progress and
  // can be cancelled; one that spends a Plan's quota needs the box ticked; a finished run is saved from the card, and its
  // human-check list is a page of its own.
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 900 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(`${base}#view=roles`);
    await p.locator("#evidence .ev-table").first().waitFor({ timeout: 15000 });
    const rows = await p.locator('.ev-role[aria-label="review Exam results"] .ev-table tbody tr').allTextContents();
    check(rows.length === 3 && rows.some((r) => r.includes("qwen4") && r.includes("fresh") && r.includes("GPU-s")) &&
      rows.some((r) => r.includes("gemma2") && r.includes("stale")) && rows.some((r) => r.includes("broken-template") && r.includes("probe failed")),
      `the evidence card has a row per candidate with its status (got ${JSON.stringify(rows.map((r) => r.slice(0, 40)))})`);
    check(await p.evaluate(() => {
      const t = document.querySelector("#evidence .ev-table");
      const d = document.querySelector("#evidence details.pairwise");
      return Boolean(t && d && !d.open && t.compareDocumentPosition(d) & Node.DOCUMENT_POSITION_FOLLOWING);
    }), "the Exam results come first and the pairwise section is collapsed under them");
    await p.screenshot({ path: path.join(outDir, "evidence-deck-dark.png"), fullPage: true });

    await p.click("#evidence .ev-form > summary");
    await p.selectOption("#ev-role", "task");
    await p.fill("#ev-candidate", "newbie");
    await p.fill("#ev-judge", "anthropic/claude-sonnet-5-5");
    await p.fill("#ev-attempts", "2");
    await p.click("#ev-go");
    await p.locator("#ev-err:not([hidden])").waitFor({ timeout: 10000 });
    check((await p.textContent("#ev-err")).includes("confirmation") && (await p.locator(".ev-run").count()) === 0,
      "a judge that spends a Plan's quota is refused until the box is ticked");
    check(await p.inputValue("#ev-candidate") === "newbie", "the form keeps what was typed");

    // Cancel a run in its Probe.
    await p.check("#ev-confirm");
    await p.click("#ev-go");
    await p.locator('.ev-run [role="progressbar"]').waitFor({ timeout: 10000 });
    check((await p.textContent(".ev-progress")).startsWith("Probe"), "a running Exam shows its progress");
    await p.click("button[data-ev-cancel]");
    await p.locator(".ev-run .tag", { hasText: "cancelled" }).waitFor({ timeout: 10000 });
    check((await p.locator("button[data-ev-save]").count()) === 0, "a cancelled run offers no Save");
    await p.click("button[data-ev-dismiss]");

    // A candidate that fails the Probe ends there.
    await p.click("#evidence .ev-form > summary");
    await p.fill("#ev-candidate", "broken-x");
    await p.click("#ev-go");
    await p.locator(".ev-run .tag", { hasText: "probe failed" }).waitFor({ timeout: 20000 });
    check((await p.textContent(".ev-run")).includes("No Exercise ran") && (await p.locator(".ev-step").count()) === 0,
      "a candidate that fails the Probe ends the Exam with no Exercise run");
    await p.click("button[data-ev-dismiss]");

    // A whole run: progress by Attempt, then Save and the human check.
    await p.click("#evidence .ev-form > summary");
    await p.fill("#ev-candidate", "newbie");
    await p.click("#ev-go");
    await p.locator(".ev-step").first().waitFor({ timeout: 30000 });
    check((await p.textContent(".ev-progress")).includes("Exercise"), "once the Probe passed the progress names the Exercise and Attempt");
    await p.locator(".ev-run .tag", { hasText: "done" }).waitFor({ timeout: 60000 });
    const sum = (await p.textContent(".ev-sum")) ?? "";
    check(sum.includes("strict") && sum.includes("forgiving") && (await p.locator(".ev-step").count()) === 8, `both Harness modes are reported over 8 Attempts (${sum})`);
    await p.screenshot({ path: path.join(outDir, "evidence-run-dark.png"), fullPage: true });
    await p.click("button[data-ev-save]");
    await p.locator("button[data-ev-save][disabled]").waitFor({ timeout: 15000 });
    await p.locator('.ev-table tbody tr[data-candidate="newbie"]').waitFor({ timeout: 15000 });
    check((await p.locator('.ev-table tbody tr[data-candidate="newbie"]').textContent()).includes("fresh"), "a saved run's report joins the Role's table as fresh");
    await p.click("button[data-ev-review]");
    await p.locator("#exam-review pre").first().waitFor({ timeout: 15000 });
    check(await p.locator("#roles-summary").isHidden() && (await p.textContent("#exam-review")).includes("Candidate's change") &&
      (await p.textContent("#exam-review")).includes("Reference") && (await p.textContent("#exam-review")).includes("1 of 3"),
      "the human-check page shows the task, the candidate's change and the reference");
    check(await p.evaluate(() => document.activeElement?.id === "rv-h"), "and puts the focus on its heading");
    await p.screenshot({ path: path.join(outDir, "evidence-review-dark.png"), fullPage: true });
    await p.click("button[data-rv-next]");
    await p.locator("#exam-review .num", { hasText: "2 of 3" }).waitFor({ timeout: 15000 });
    await p.click("button[data-rv-back]");
    await p.locator("#evidence").waitFor({ state: "visible", timeout: 10000 });
    check(await p.locator("#exam-review").isHidden(), "Back to the summary closes the human-check page");
    await ctx.close();
  }

  // Exams: the page lists an Exam's Exercises; Add exercise verifies one from a commit and one written by hand, and each makes the
  // Exam's next version, with what was verified told in words.
  {
    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "dark" });
    const p = await ctx.newPage();
    p.on("pageerror", (e) => pageErrors.push(String(e)));
    await p.goto(`${base}#view=exams`);
    await p.locator('.exam[data-exam="main"]').waitFor({ timeout: 15000 });
    check((await p.title()) === "Exams · dev · vesta", "the Exams view names itself in the tab's title");
    const rowsOf = () => p.locator(".exam-table tbody tr").count();
    check((await rowsOf()) === 2 && (await p.locator("#view-exams button[data-add]").count()) === 1, "Exams lists the two Exercises of main under one Add exercise button");
    let text = (await p.textContent('.exam[data-exam="main"]')) ?? "";
    check(text.includes("version 2") && text.includes("2 Exercises, 1 graded by tests") && text.includes("Mined") && text.includes("Written by hand"),
      `main says its version, how its Exercises are graded and where each came from (got "${text.slice(0, 160)}")`);
    await p.screenshot({ path: path.join(outDir, "exams-deck-dark-list.png"), fullPage: true });

    await p.click("#view-exams button[data-add]");
    await p.locator("#exam-add-form").waitFor({ timeout: 10000 });
    check(await p.evaluate(() => document.activeElement?.id === "exam-add-h"), "Add exercise puts the focus on the form's heading");
    const repo = await p.inputValue("#ex-repo");
    check(repo.startsWith("/") && repo.endsWith("sample-app"), `the form starts at the repository main's Exercises came from (got "${repo}")`);
    check((await p.inputValue("#ex-exam")) === "main", "and at the Exam the page has");
    check(await p.locator("#ex-commit").isVisible() && await p.locator("#ex-base").isHidden() && await p.locator("#ex-pr").isHidden(),
      "the commit entry shows the commit field and hides the others");

    // Nothing is sent while a field is missing: the sentence names it and the focus goes there.
    let posts = 0;
    p.on("request", (r) => { if (r.method() === "POST" && r.url().includes("/exams/exercises")) posts++; });
    await p.click("#exam-add-go");
    check((await p.textContent("#exam-add-err")).includes("Give the commit") && (await p.evaluate(() => document.activeElement?.id)) === "ex-commit" && posts === 0,
      "an empty commit is named, focused and not sent");

    await p.fill("#ex-commit", "HEAD~1");
    await p.fill("#ex-check", "grep -q fixed src.txt");
    await p.click("#exam-add-go");
    await p.locator("#exam-added").getByText("now version 3 with 3 Exercises").waitFor({ timeout: 30000 });
    text = (await p.textContent("#exam-added")) ?? "";
    check(text.includes("Graded by tests") && text.includes("its check fails at the base and passes at the reference: grep -q fixed src.txt"),
      `adding a commit with a check says it is graded by tests and what was verified (got "${text}")`);
    check((await rowsOf()) === 3 && ((await p.textContent('.exam[data-exam="main"]')) ?? "").includes("version 3 ·") && (await p.inputValue("#ex-commit")) === "",
      "the list gains the Exercise and its new version, and the form is ready for the next one");
    check(((await p.textContent('.exam[data-exam="main"] tbody')) ?? "").includes("Commit"), "the new row says it came from a commit");
    await p.screenshot({ path: path.join(outDir, "exams-added-deck-dark.png"), fullPage: true });

    // The same Exercise again changes nothing.
    await p.fill("#ex-commit", "HEAD~1");
    await p.fill("#ex-check", "grep -q fixed src.txt");
    await p.click("#exam-add-go");
    await p.locator("#exam-added").getByText("nothing changed").waitFor({ timeout: 30000 });
    check((await rowsOf()) === 3, "adding the same Exercise again keeps the Exam at version 3");

    // A task written by hand: no check, so a judge grades it.
    await p.locator('input[name="exam-entry"][value="task"]').check();
    check(await p.locator("#ex-base").isVisible() && await p.locator("#ex-commit").isHidden() && (await p.textContent("#ex-task-l")) === "Task",
      "the task entry shows the base commit and the task, not the commit");
    await p.fill("#ex-base", "HEAD~2");
    await p.fill("#ex-task", "Write a haiku about the greeting into notes.md.");
    await p.fill("#ex-check", "true");
    await p.click("#exam-add-go");
    check((await p.textContent("#exam-add-err")).includes("commit that does the task") && (await p.evaluate(() => document.activeElement?.id)) === "ex-reference",
      "a check with no reference commit is refused before it is sent");
    await p.fill("#ex-check", "");
    await p.click("#exam-add-go");
    await p.locator("#exam-added").getByText("now version 4 with 4 Exercises").waitFor({ timeout: 30000 });
    text = (await p.textContent("#exam-added")) ?? "";
    check(text.includes("Graded by a judge: no test to run"), `a task with no check is graded by a judge and says why (got "${text}")`);
    check((await rowsOf()) === 4 && ((await p.textContent('.exam[data-exam="main"] tbody')) ?? "").includes("Written by hand"), "the list has four Exercises");

    // The server's refusal is shown in the form, in its own words.
    await p.locator('input[name="exam-entry"][value="commit"]').check();
    await p.fill("#ex-commit", "no-such-commit");
    await p.click("#exam-add-go");
    await p.locator("#exam-add-err").getByText("is not a commit").waitFor({ timeout: 30000 });
    check(await p.locator("#exam-add-go").isEnabled() && (await p.textContent("#exam-add-go")) === "Add and verify", "after a refusal the button is ready again");
    check(await p.locator("#toast.show").count() === 1, "and a toast says the add failed");

    // The view survives a reload with the same list.
    await p.reload();
    await p.locator('.exam[data-exam="main"]').waitFor({ timeout: 15000 });
    check((await rowsOf()) === 4 && (await p.title()) === "Exams · dev · vesta", "a reload keeps the Exams view and its four Exercises");
    await ctx.close();

    const light = await browser.newContext({ storageState: state, viewport: { width: 1280, height: 800 }, colorScheme: "light" });
    const lp = await light.newPage();
    await lp.goto(`${base}#view=exams`);
    await lp.locator('.exam[data-exam="main"]').waitFor({ timeout: 15000 });
    await lp.click("#view-exams button[data-add]");
    await lp.locator("#exam-add-form").waitFor({ timeout: 10000 });
    await lp.screenshot({ path: path.join(outDir, "exams-form-deck-light.png"), fullPage: true });
    await light.close();

    const phone = await browser.newContext({ storageState: state, viewport: { width: 390, height: 844 }, colorScheme: "dark" });
    const pp = await phone.newPage();
    await pp.goto(`${base}#view=exams`);
    await pp.locator('.exam[data-exam="main"]').waitFor({ timeout: 15000 });
    await pp.click("#view-exams button[data-add]");
    await pp.locator("#exam-add-form").waitFor({ timeout: 10000 });
    await pp.locator('input[name="exam-entry"][value="task"]').check();
    check(await pp.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), "on a phone the Exams view does not scroll sideways");
    const small = await pp.evaluate(() => [...document.querySelectorAll("#exam-add-form input:not([type=radio]), #exam-add-form select, #exam-add-form button, #exam-add-form textarea")]
      .filter((e) => e.offsetParent && e.getBoundingClientRect().height < 40).map((e) => e.id || e.name));
    check(small.length === 0, `every control of the form is at least 40 px high on a phone (${small})`);
    await pp.screenshot({ path: path.join(outDir, "exams-form-phone-dark.png"), fullPage: true });
    await phone.close();
  }

  // Editing a Pool in place (Pools view, ADR 0022 step 3). Last of the Pools checks, because it commits to the Cookbook: it
  // moves, removes, adds, sets the step Strategy and saves; meets a file with changes that are not committed, a Pool that
  // changed meanwhile and one that already mixes models; fits one 1440 x 900 screen; and on a phone has a sheet fixed to the
  // bottom of the screen. Captures of a valid edit, an invalid one and the local-changes conflict, desktop and phone, dark and light.
  {
    const hand = (pg, edit) => pg.evaluate(async (e) => (await fetch(`/dev/pools-by-hand?edit=${e}`, { method: "POST" })).status, edit);
    const api = (pg, method, route, body) => pg.evaluate(async ([m, r, b]) => {
      const res = await fetch(`/ui/api${r}`, { method: m, headers: { "Content-Type": "application/json", "X-Vesta-UI": "1" }, body: b ? JSON.stringify(b) : undefined });
      return { status: res.status, body: await res.json().catch(() => null) };
    }, [method, route, body]);
    const names = (pg, pool) => pg.locator(`#pool-${pool} .pg-node`).evaluateAll((els) => els.map((e) => e.dataset.member));
    const settled = async (pg, pool) => {
      await pg.waitForFunction((id) => { const c = document.querySelector(`#pool-${id} .pe-check`); return c && c.dataset.check !== "checking"; }, pool, { timeout: 15000 });
      await pg.waitForTimeout(450);
    };
    const open = async (browserCtx, hash = "", graphs = true) => {
      const pg = await browserCtx.newPage();
      pg.on("pageerror", (e) => pageErrors.push(String(e)));
      await pg.goto(`${base}${hash}`);
      await pg.locator('[data-view="pools"]').waitFor({ timeout: 15000 });
      await pg.click('[data-view="pools"]');
      await pg.waitForFunction((sel) => document.querySelectorAll(sel).length >= 3, graphs ? "#view-pools .pg" : "#view-pools .pool", { timeout: 15000 });
      await pg.waitForTimeout(700);
      return pg;
    };
    const rect = (pg, sel) => pg.locator(sel).first().evaluate((el) => { const r = el.getBoundingClientRect(); return { l: r.left, t: r.top, r: r.right, b: r.bottom }; });
    const overlap = (a, b) => !(a.r <= b.l || a.l >= b.r || a.b <= b.t || a.t >= b.b);
    // geometry: no drop label touches a node or another label, in edit mode too.
    const clean = (pg, pool) => pg.evaluate((id) => {
      const root = document.querySelector(`#pool-${id} .pg`);
      const box = (el) => { const r = el.getBoundingClientRect(); return { l: r.left, t: r.top, r: r.right, b: r.bottom }; };
      const hit = (a, b) => !(a.r <= b.l || a.l >= b.r || a.b <= b.t || a.t >= b.b);
      const labels = [...root.querySelectorAll(".pg-label")].map(box);
      const nodes = [...root.querySelectorAll(".pg-node")].map(box);
      return labels.every((l, i) => nodes.every((n) => !hit(l, n)) && labels.every((o, j) => j <= i || !hit(l, o)));
    }, pool);

    const ctx = await browser.newContext({ storageState: state, viewport: { width: 1440, height: 900 }, colorScheme: "dark" });
    const p = await open(ctx);
    const baseAt = async (pool) => (await api(p, "GET", "/pools?since=7d")).body.cookbook.pools_base[pool];

    // Which Pools may be edited: this Host's own, from its pools.json; a peer's view never edits.
    check((await p.locator("#view-pools [data-edit-start]").count()) === 3, "each Pool of this Host's Cookbook has an Edit button");
    check((await p.locator("#pool-auto [data-edit-start]").textContent()) === "Edit auto", "the button names the Pool");
    check((await p.locator("#view-pools .pe").count()) === 0 && (await p.locator("#view-pools .pg-drag").count()) === 0, "nothing is editable until Edit is pressed");

    // Open auto: the nodes get a handle, move up and down, and remove; the first cannot move up, the last cannot move down.
    await p.locator("#pool-auto [data-edit-start]").click();
    await p.waitForFunction(() => document.querySelectorAll("#pool-auto .pg-drag").length === 3, null, { timeout: 10000 });
    check((await p.locator("#pool-auto .pg-node").evaluateAll((els) => els.every((n) => n.querySelector("[data-grip]") && n.querySelector("[data-move='-1']") && n.querySelector("[data-move='1']") && n.querySelector("[data-remove]")))), "every node has a handle, Move up, Move down and Remove");
    check((await p.locator("#pool-auto .pg-node").first().locator("[data-move='-1']").isDisabled()) && (await p.locator("#pool-auto .pg-node").last().locator("[data-move='1']").isDisabled()), "the first node cannot move up and the last cannot move down");
    check((await p.locator("#pool-auto [data-edit-start]").count()) === 0 && (await p.locator("#pool-default [data-edit-start]").isDisabled()), "one Pool is edited at a time");
    check((await p.locator("#pool-auto [data-edit-save]").isDisabled()), "Save is off until the Pool changes");
    check(await p.evaluate(() => document.activeElement?.hasAttribute("data-edit-add")), "the keyboard lands on Add a member");
    const first = await names(p, "auto");
    check(first.join() === "inkling,glimmer,max:claude-sonnet-5-5", `the nodes are the Pool's members in order (got ${first})`);

    // The drag: a lifted node, a dashed insert line, the member moves where it is let go; Escape puts it back.
    const grip = await p.locator("#pool-auto .pg-node").nth(0).locator("[data-grip]").boundingBox();
    const second = await p.locator("#pool-auto .pg-node").nth(1).boundingBox();
    await p.mouse.move(grip.x + 10, grip.y + 20);
    await p.mouse.down();
    await p.mouse.move(grip.x + 10, grip.y + 50, { steps: 4 });
    await p.mouse.move(grip.x + 10, second.y + second.height - 8, { steps: 8 });
    check((await p.locator("#pool-auto .pg-node[data-lifted]").count()) === 1 && (await p.locator("#pool-auto .pg-insert:not([hidden])").count()) === 1, "a dragged node is lifted and a dashed line shows where it lands");
    await p.keyboard.press("Escape");
    await p.mouse.up();
    await p.waitForTimeout(300);
    check((await names(p, "auto")).join() === first.join() && (await p.locator("#pool-auto .pg-insert").count()) === 0, "Escape puts a dragged member back");
    await p.mouse.move(grip.x + 10, grip.y + 20);
    await p.mouse.down();
    await p.mouse.move(grip.x + 10, grip.y + 50, { steps: 4 });
    await p.mouse.move(grip.x + 10, second.y + second.height - 8, { steps: 8 });
    await p.mouse.up();
    await settled(p, "auto");
    check((await names(p, "auto")).join() === "glimmer,inkling,max:claude-sonnet-5-5", `letting go moves the member (got ${await names(p, "auto")})`);
    // The buttons are the keyboard's way, and say what moved.
    await p.locator("#pool-auto .pg-node").nth(1).locator("[data-move='-1']").focus();
    await p.keyboard.press("Enter");
    await settled(p, "auto");
    check((await names(p, "auto")).join() === first.join(), "Move up puts it back");
    check(await p.evaluate(() => document.activeElement?.closest(".pg-node")?.dataset.member === "inkling"), "the keyboard stays on the controls of the member that moved");
    check((await p.locator("#pool-auto [data-edit-save]").isDisabled()) && (await p.locator("#pool-auto .pe-check").textContent()).includes("No change"), "a Pool back as it was has no change to save");

    // The lit path follows the unsaved Pool: without inkling, glimmer answers.
    await p.locator("#pool-auto .pg-node").nth(0).locator("[data-remove]").click();
    await settled(p, "auto");
    check((await p.locator("#pool-auto .pg-sentence").textContent()).includes("glimmer answers") && (await p.locator("#pool-auto .pg-node[data-lit]").getAttribute("data-member")) === "glimmer", "the path lit is the one of the Pool as edited");
    check((await p.locator("#pool-auto .pe-check").getAttribute("data-check")) === "valid" && !(await p.locator("#pool-auto [data-edit-save]").isDisabled()), "a clean change enables Save");
    check((await p.locator("#pool-auto .pe-check").textContent()).includes("vesta cookbook check is clean") && (await p.locator("#pool-auto .pe-check").textContent()).includes("line changed"), "a valid change says the check is clean and how much it changes");
    await p.locator("#pool-auto .pe-details summary").click();
    check((await p.locator("#pool-auto .pe-diff").textContent()).includes('"auto"') && (await p.locator("#pool-auto .pe-dl.add").count()) > 0, "and shows the diff");

    // The picker lists Aliases and Provider models; what cannot join is disabled with the reason.
    await p.locator("#pool-auto [data-edit-add]").click();
    await p.locator("#pool-auto .pe-cand").first().waitFor({ timeout: 10000 });
    const flux = p.locator('#pool-auto [data-add-alias="flux-dev"]');
    check((await flux.isDisabled()) && (await flux.textContent()).includes("serves image models"), "an Alias of another Capability is disabled, with the reason");
    check((await p.locator("#pool-auto .pe-cand[data-add-plan]").count()) >= 3, "the Provider models of the Plans are listed");
    const picker = await rect(p, "#pool-auto .pe-picker");
    const graphBox = await rect(p, "#pool-auto .pg");
    check(picker.t >= graphBox.b - 1, "the picker opens below the graph: the answer and the lit path stay in view");
    await p.keyboard.press("Escape");
    check((await p.locator("#pool-auto .pe-picker").count()) === 0 && (await p.evaluate(() => document.activeElement?.hasAttribute("data-edit-add"))), "Escape closes the picker and goes back to its button");
    await p.locator("#pool-auto [data-edit-add]").click();
    await p.locator('#pool-auto [data-add-alias="coder-3d"]').click();
    await settled(p, "auto");
    check((await names(p, "auto")).join() === "glimmer,max:claude-sonnet-5-5,coder-3d", `an added member is last (got ${await names(p, "auto")})`);

    // The step Strategy: Off, Shadow, On; with it, what a member without evidence does and how many pairs a group needs.
    check((await p.locator("#pool-auto [data-edit-step='off']").getAttribute("aria-pressed")) === "true" && (await p.locator("#pool-auto [data-edit-verdicts]").count()) === 0, "the step Strategy starts Off, with no settings");
    await p.locator("#pool-auto [data-edit-step='shadow']").click();
    await settled(p, "auto");
    check((await p.locator("#pool-auto [data-edit-step='shadow']").getAttribute("aria-pressed")) === "true" && (await p.locator("#pool-auto [data-edit-unknown='keep']").getAttribute("aria-pressed")) === "true", "Shadow shows what a member without evidence does");
    await p.locator("#pool-auto [data-edit-unknown='drop']").click();
    await settled(p, "auto");
    await p.locator("#pool-auto [data-edit-verdicts]").fill("7");
    await p.locator("#pool-auto [data-edit-verdicts]").press("Enter");
    await settled(p, "auto");
    await p.locator("#pool-auto .pe-details summary").click();
    const diffText = (await p.locator("#pool-auto .pe-diff").textContent()) ?? "";
    check(diffText.includes('"step?"') && /"min_verdicts":\s*7/.test(diffText) && /"unknown":\s*"drop"/.test(diffText), `the diff writes the settings the Cookbook's way (${diffText.slice(-160)})`);
    check(await clean(p, "auto"), "edit mode: no label touches a node or another label");

    // The order Strategy: off until chosen; the step Strategy stays as it is, and the graph shows the check it adds.
    check((await p.locator("#pool-auto [data-edit-order='loaded']").getAttribute("aria-pressed")) === "true", "a Pool goes to the loaded member unless told otherwise");
    await p.locator("#pool-auto [data-edit-order='order']").click();
    await settled(p, "auto");
    const orderDiff = (await p.locator("#pool-auto .pe-diff").textContent()) ?? "";
    check(orderDiff.includes('"order"') && orderDiff.includes('"step?"'), `First in the list adds the order Strategy beside the step one (${orderDiff.slice(-160)})`);
    check((await p.locator('#pool-auto [data-check="order"]').count()) > 0, "the graph shows what the order does with each member");
    await p.locator("#pool-auto [data-edit-order='fleet']").click();
    await settled(p, "auto");
    const fleetDiff = (await p.locator("#pool-auto .pe-diff").textContent()) ?? "";
    check(fleetDiff.includes('"fleet"') && !fleetDiff.includes('"order"') && fleetDiff.includes('"step?"'), `First loaded in the Fleet takes the place of the order Strategy (${fleetDiff.slice(-160)})`);

    // Four members, the save bar and the validation line fit one screen.
    await p.locator("#pool-auto [data-edit-discard]").click();
    check((await p.locator("#pool-auto [data-edit-start]").count()) === 1 && (await p.locator("#pool-auto .pe").count()) === 0, "Discard leaves edit mode");
    await p.locator("#pool-default [data-edit-start]").click();
    await p.locator("#pool-default [data-edit-add]").click();
    await p.locator('#pool-default [data-add-alias="coder-3d"]').click();
    await settled(p, "default");
    await p.evaluate(() => document.querySelector("#pool-default .panel-head").scrollIntoView({ block: "start" }));
    const fit = await p.evaluate(() => document.querySelector("#pool-default .pe-foot").getBoundingClientRect().bottom - document.querySelector("#pool-default .panel-head").getBoundingClientRect().top);
    check((await names(p, "default")).length === 5 && fit <= 900, `desktop: five members, the save bar and the validation line fit one 1440 x 900 screen (${Math.round(fit)} px)`);
    await p.locator("#pool-default [data-edit-discard]").click();

    // Save: only that Pool's entry changes; the Hosts' strip says where each one is.
    const before = (await api(p, "GET", "/pools?since=7d")).body.cookbook;
    await p.locator("#pool-auto [data-edit-start]").click();
    await p.locator("#pool-auto .pg-node").nth(0).locator("[data-move='1']").click();
    await settled(p, "auto");
    await p.locator("#pool-auto [data-edit-step='on']").click();
    await settled(p, "auto");
    await p.locator("#pool-auto [data-edit-save]").click();
    await p.locator("#pool-auto .pe-rollout").waitFor({ timeout: 15000 });
    const after = (await api(p, "GET", "/pools?since=7d")).body.cookbook;
    check(after.head !== before.head && after.pools.auto.strategies.join() === "step" && after.pools.auto.members[0] === "glimmer", "Save commits the Pool as edited");
    check(after.pools_base.default === before.pools_base.default && after.pools_base.small === before.pools_base.small && after.pools_base.auto !== before.pools_base.auto, "only that Pool's entry changed");
    check((await p.locator("#pool-auto [data-edit-start]").count()) === 1 && (await p.locator("#pool-auto .pe").count()) === 0 && (await p.locator("#pool-auto .pg-drag").count()) === 0, "a saved Pool leaves edit mode");
    await p.waitForFunction((head) => [...document.querySelectorAll("#pool-auto .pe-rollout li")].some((li) => li.dataset.host === "dev" && li.textContent.includes(head.slice(0, 7))), after.head, { timeout: 15000 });
    const strip = async () => (await p.locator("#pool-auto .pe-rollout li").evaluateAll((els) => els.map((e) => e.textContent))).join(" | ");
    check((await strip()).includes("dev-down: not answering") && (await strip()).includes("dev-old: older vesta"), `the strip says which Hosts do not answer (${await strip()})`);
    check((await strip()).includes("dev-peer: waiting, on ") || (await strip()).includes(`dev-peer: ${after.head.slice(0, 7)}`), `and where the peer is (${await strip()})`);
    await p.waitForFunction((head) => [...document.querySelectorAll("#pool-auto .pe-rollout li")].some((li) => li.dataset.host === "dev-peer" && li.textContent.includes(head.slice(0, 7))), after.head, { timeout: 30000 });
    check((await strip()).includes(`dev-peer: ${after.head.slice(0, 7)}`), `the peer pulls the commit and the strip follows (${await strip()})`);

    // A file with changes that are not committed: the diff, then include them or leave them.
    check((await hand(p, "order")) === 204, "a hand edit leaves pools.json uncommitted");
    await p.reload();
    await p.waitForFunction(() => document.querySelectorAll("#view-pools .pg").length >= 3, null, { timeout: 15000 });
    await p.waitForTimeout(700);
    check((await api(p, "GET", "/pools?since=7d")).body.cookbook.dirty === true, "GET /pools says pools.json is dirty");
    await p.locator("#pool-auto [data-edit-start]").click();
    await p.locator("#pool-auto .pg-node").nth(0).locator("[data-move='1']").click();
    await settled(p, "auto");
    check(!(await p.locator("#pool-auto [data-edit-save]").isDisabled()), "a dirty file does not stop the check: Save is on");
    await p.locator("#pool-auto [data-edit-save]").click();
    await p.locator('#pool-auto .pe-conflict[data-conflict="local_changes"]').waitFor({ timeout: 10000 });
    check((await p.locator("#pool-auto .pe-conflict .pe-diff").textContent()).includes('"default":  ['), "the conflict shows the uncommitted diff");
    await p.locator("#pool-auto [data-conflict-leave]").click();
    check((await p.locator("#pool-auto .pe-conflict").count()) === 0 && (await p.locator("#pool-auto .pg-drag").count()) > 0, "Leave them keeps the edit");
    await p.locator("#pool-auto [data-edit-save]").click();
    await p.locator("#pool-auto [data-conflict-include]").click();
    await p.locator("#pool-auto .pe-rollout").waitFor({ timeout: 15000 });
    check((await api(p, "GET", "/pools?since=7d")).body.cookbook.dirty === false, "Include them commits the file with the edit");

    // A Pool that changed since the editor loaded it: reload and redo; another Pool's change does not conflict.
    await p.locator("#pool-default [data-edit-start]").click();
    const other = await api(p, "POST", "/pools/edit", { pool: "small", base: await baseAt("small"), members: ["coder-3d", "glimmer"], strategies: [], min_verdicts: 0, unknown: "", reserve: false });
    check(other.status === 200, "another tab saves another Pool");
    await p.locator("#pool-default .pg-node").nth(0).locator("[data-move='1']").click();
    await settled(p, "default");
    check((await p.locator("#pool-default [data-edit-save]").isDisabled()) === false && (await p.locator("#pool-default .pe-conflict").count()) === 0, "a change to another Pool does not conflict");
    const swapped = await api(p, "POST", "/pools/edit", { pool: "default", base: await baseAt("default"), members: ["inkling", "atlas"], strategies: [], min_verdicts: 0, unknown: "", reserve: false });
    check(swapped.status === 200, "another tab saves this Pool");
    await p.locator("#pool-default .pg-node").nth(0).locator("[data-move='1']").click();
    await p.locator('#pool-default .pe-conflict[data-conflict="stale"]').waitFor({ timeout: 10000 });
    check((await p.locator("#pool-default [data-edit-save]").isDisabled()) && (await p.locator("#pool-default .pe-conflict").textContent()).includes("inkling, atlas"), "a Pool that changed since it was loaded says so, with its new list, and Save is off");
    await p.locator("#pool-default [data-conflict-reload]").click();
    await p.waitForFunction(() => document.querySelectorAll("#pool-default .pg-node").length === 2, null, { timeout: 10000 });
    check((await names(p, "default")).join() === "inkling,atlas" && (await p.locator("#pool-default .pe-conflict").count()) === 0, "Reload takes the newer list");
    await p.locator("#pool-default [data-edit-discard]").click();

    // A Pool that already mixes models: an edit that changes what the check says of it turns the member red.
    check((await hand(p, "gallery")) === 204, "a hand edit commits a Pool that mixes a chat model with an image model");
    await p.reload();
    await p.waitForFunction(() => document.querySelectorAll("#view-pools .pg").length === 4, null, { timeout: 15000 });
    await p.waitForTimeout(700);
    await p.locator("#pool-gallery [data-edit-start]").click();
    await p.locator("#pool-gallery [data-edit-add]").click();
    await p.locator('#pool-gallery [data-add-alias="coder-3d"]').click();
    await settled(p, "gallery");
    check((await p.locator("#pool-gallery .pe-check").getAttribute("data-check")) === "invalid" && (await p.locator("#pool-gallery .pe-check").textContent()).includes("mixes chat models (inkling, coder-3d) with image models (flux-dev)"), "an invalid change shows the check's own sentence");
    check((await p.locator("#pool-gallery [data-edit-save]").isDisabled()), "and Save is off");
    check((await p.locator("#pool-gallery .pg-node[data-invalid]").evaluateAll((els) => els.map((e) => e.dataset.member))).join() === "flux-dev", "only the member that does not belong is red");
    check((await p.locator('#pool-gallery .pg-node[data-invalid] .pg-pill').textContent()) === "Invalid", "with a word, not only a colour");
    check(await clean(p, "gallery"), "invalid: no label touches a node or another label");
    await p.locator('#pool-gallery .pg-node[data-invalid] [data-remove]').click();
    await settled(p, "gallery");
    check((await p.locator("#pool-gallery .pe-check").getAttribute("data-check")) === "valid" && (await p.locator("#pool-gallery .pg-node[data-invalid]").count()) === 0, "removing it clears the check and the node");
    await p.locator("#pool-gallery [data-edit-discard]").click();

    // Edit is not offered where it cannot be: a peer's view, and a Pool its file does not hold.
    const peer = await open(ctx, "#host=dev-peer&view=pools", false); // a peer here has no explain: no graphs, which is no reason to edit
    check((await peer.locator("#view-pools [data-edit-start]").count()) === 0, "a peer's Pools are never edited from here");
    await peer.close();
    await p.close();
    await ctx.close();

    // The captures, and a phone's sheet.
    for (const [name, width, height] of [["desktop", 1440, 900], ["phone", 390, 844]]) {
      for (const scheme of ["dark", "light"]) {
        const c = await browser.newContext({ storageState: state, viewport: { width, height }, colorScheme: scheme });
        const q = await open(c);
        const shoot = async (what, pool) => {
          await q.evaluate((id) => document.getElementById(`pool-${id}`).scrollIntoView({ block: "start" }), pool);
          await q.mouse.move(0, 0); // no popover open under the pointer
          await q.locator("#toast.show").waitFor({ state: "hidden", timeout: 8000 }).catch(() => {});
          await q.waitForTimeout(500);
          await q.screenshot({ path: path.join(outDir, `pools-edit-${what}-${name}-${scheme}.png`), fullPage: false });
        };
        // a valid edit: a member added and one moved
        const sheet = async (pool) => { if (name === "phone") await q.locator(`#pool-${pool} [data-edit-sheet]`).click(); }; // its controls are in the open sheet
        await q.locator("#pool-small [data-edit-start]").click();
        await sheet("small");
        await q.locator("#pool-small [data-edit-add]").click();
        const cand = q.locator("#pool-small .pe-cand:not([disabled])").first();
        await cand.waitFor({ timeout: 10000 });
        await cand.click();
        await settled(q, "small");
        await sheet("small");
        await q.locator("#pool-small .pg-node").nth(1).locator("[data-move='-1']").click();
        await settled(q, "small");
        if (name === "phone") {
          // The sheet is fixed to the bottom of the screen: collapsed it has the check, Save, Discard, the answer and the requests; open, every control.
          const bar = await rect(q, "#pool-small .pe");
          const fixed = await q.locator("#pool-small .pe").evaluate((el) => getComputedStyle(el).position);
          check(fixed === "fixed" && Math.abs(bar.b - height) < 2, `phone: the edit bar is a sheet fixed to the bottom of the screen (${fixed}, ${Math.round(bar.b)})`);
          check((await q.locator("#pool-small [data-edit-add]").isVisible()) === false && (await q.locator("#pool-small [data-edit-save]").isVisible()) && (await q.locator("#pool-small .pe-sentence").isVisible()) && (await q.locator("#pool-small .pe-phone [data-preset]").first().isVisible()), "phone: collapsed, the sheet shows Save, Discard, the answer and the requests to try");
          check((await rect(q, "#pool-small .pe-actions")).b <= height, "phone: Save is on screen without opening the sheet");
          const grips = await q.locator("#pool-small .pg-node").first().evaluate((n) => [...n.querySelectorAll("[data-grip], [data-move], [data-remove]")].map((b) => Math.min(b.getBoundingClientRect().width, b.getBoundingClientRect().height)));
          check(grips.length === 4 && grips.every((s) => s >= 44), `phone: the controls of a node are 44 px (${grips.map(Math.round)})`);
          check(await clean(q, "small"), "phone: no label touches a node or another label");
          check(await q.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "phone: editing fits the width");
        }
        await shoot("valid", "small");
        if (name === "phone") {
          await q.locator("#pool-small [data-edit-sheet]").click();
          check((await q.locator("#pool-small [data-edit-add]").isVisible()) && (await q.locator("#pool-small [data-edit-step='shadow']").isVisible()), "phone: opened, the sheet has every control");
          check((await rect(q, "#pool-small .pe")).b <= height + 1, "phone: the open sheet is still on screen");
          await q.locator("#pool-small [data-edit-sheet]").click();
        }
        await q.locator("#pool-small [data-edit-discard]").click();
        // an invalid one
        await q.locator("#pool-gallery [data-edit-start]").click();
        await sheet("gallery");
        await q.locator("#pool-gallery [data-edit-add]").click();
        await q.locator('#pool-gallery [data-add-alias="coder-3d"]').click();
        await settled(q, "gallery");
        await sheet("gallery");
        await shoot("invalid", "gallery");
        await q.locator("#pool-gallery [data-edit-discard]").click();
        // the local-changes conflict
        await hand(q, "order");
        await q.locator("#pool-auto [data-edit-start]").click();
        await q.locator("#pool-auto .pg-node").nth(0).locator("[data-move='1']").click();
        await settled(q, "auto");
        await q.locator("#pool-auto [data-edit-save]").click();
        await q.locator('#pool-auto .pe-conflict[data-conflict="local_changes"]').waitFor({ timeout: 10000 });
        await shoot("conflict", "auto");
        if (name === "phone") check((await rect(q, "#pool-auto .pe")).b <= height + 1 && (await q.locator("#pool-auto [data-conflict-include]").isVisible()), "phone: the conflict opens the sheet, with its buttons in reach");
        await q.locator("#pool-auto [data-conflict-include]").click();
        await q.locator("#pool-auto .pe-rollout").waitFor({ timeout: 15000 });
        await c.close();
      }
    }
  }

  // First run: a Host with nothing to run, and a Host with no peers. Each gets its own browser context, so its pairing
  // cookie does not meet the main server's.
  for (const [kind, url] of Object.entries(flagURLs)) {
    if (kind === "unusable") await unusableRun(url);
    else if (kind === "berth") await berthRun(url);
    else if (kind === "foreign") await foreignRun(url);
    else if (kind === "mac") await macRun(url);
    else await firstRun(kind, url);
  }

  check(pageErrors.length === 0, `no page errors${pageErrors.length ? `: ${pageErrors.join(" | ")}` : ""}`);
} catch (err) {
  failures.push(String(err));
  console.log(`FAIL ${err}`);
} finally {
  await browser.close();
}
console.log(failures.length ? `${failures.length} check(s) failed` : "all checks passed");
process.exit(failures.length ? 1 : 0);
