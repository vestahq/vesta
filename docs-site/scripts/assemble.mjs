// Puts the landing page (../site) and the built docs together in one directory, the way getvesta.app serves them:
//
//   OUT/index.html, OUT/assets/…   the landing page, as committed in site/
//   OUT/docs/…                     this site, built with base /docs
//   OUT/gpu/…, OUT/models/…        the hardware pages, written by cmd/sitegen from the Registry's proven recipes
//   OUT/llms.txt, llms-full.txt    the docs' own (/docs/llms.txt, scripts/llms.mjs), so an agent finds them at the root too
//   OUT/404.html                   the docs' 404 page: without one at the root, Pages answers a missing path with the
//                                  landing page and a 200, which an agent takes for the file it asked for
//
// The Registry is read from $VESTA_REGISTRY_DIR (its recipes/, cards/…) or, when that is not set, cloned shallow from
// the public repository.
//
// Usage: node docs-site/scripts/assemble.mjs OUT
// It builds the docs first (installing the packages when they are not there), so it needs node and the network once.
import { cpSync, existsSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const site = resolve(root, "../site");

export function assemble(out) {
  const run = (cmd, args) => {
    const r = spawnSync(cmd, args, { cwd: root, stdio: "inherit" });
    if (r.status !== 0) throw new Error(`${cmd} ${args.join(" ")} failed`);
  };
  if (!existsSync(join(root, "node_modules"))) run("npm", ["ci"]);
  run("npm", ["run", "build"]);
  const claimed = ["docs", "gpu", "models", "llms.txt", "llms-full.txt", "404.html"];
  for (const p of claimed) if (existsSync(join(site, p))) throw new Error(`site/${p} exists: the landing page may not claim /${p}`);
  rmSync(out, { recursive: true, force: true });
  mkdirSync(out, { recursive: true });
  cpSync(site, out, { recursive: true });
  cpSync(join(root, "dist"), join(out, "docs"), { recursive: true });
  for (const f of ["llms.txt", "llms-full.txt", "404.html"]) cpSync(join(root, "dist", f), join(out, f));
  let registry = process.env.VESTA_REGISTRY_DIR;
  const clone = registry ? null : mkdtempSync(join(tmpdir(), "vesta-registry-"));
  try {
    if (clone) {
      const r = spawnSync("git", ["clone", "--depth", "1", "https://github.com/sybil-solutions/local-ai-registry", clone], { stdio: "inherit" });
      if (r.status !== 0) throw new Error("cloning the Registry failed");
      registry = join(clone, "registry");
    }
    const r = spawnSync("go", ["run", "./cmd/sitegen", "-registry", registry, "-out", out], { cwd: resolve(root, ".."), stdio: "inherit" });
    if (r.status !== 0) throw new Error("writing the hardware pages failed");
  } finally {
    if (clone) rmSync(clone, { recursive: true, force: true });
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const out = process.argv[2];
  if (!out) {
    console.error("usage: assemble.mjs OUT");
    process.exit(2);
  }
  assemble(resolve(out));
  console.log(`assemble: ${resolve(out)} holds the landing page and /docs`);
}
