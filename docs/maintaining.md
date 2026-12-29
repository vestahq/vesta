# Maintaining the landing page, the documentation site and the Registry check

Notes for the maintainer. Everything a user needs is in the [documentation](https://getvesta.app/docs); nothing here is
published on the site.

## Landing page

`site/index.html` is the landing page, served at https://getvesta.app/ (Cloudflare Pages, project `getvesta`), with its
images in `site/assets/`: the hero art and screenshots of the web UI, captured from the isolated dev server
(`internal/ui/devserver`). It never names the real Hosts. It links this repo (nav, footer) and shows the `install.sh`
line under the hero and under "Good to know". `site/install.sh` is published with it, at `/install.sh`.

Two terminal blocks (`vesta clients check`, `vesta fit inkling`) and the figures of the games sequence are real `vesta`
output, rewritten by a script: do not edit the blocks marked `data-vesta*` by hand. From the repo root:

```
node scripts/landing/landing.mjs refresh          # rewrite the vesta blocks from a running Host, only when presentable
node scripts/landing/landing.mjs od --brief FILE  # one OpenDesign iteration over the page with this brief
node scripts/landing/landing.mjs check            # no private names, data consistent, links alive, no overflow
node scripts/landing/landing.mjs deploy           # check, then publish the committed site/
```

`refresh` keeps the previous capture of a block when the live state would look broken (no Deployment ready, `fits: no`,
a failed client check) and says so. The blocks and the publishing target live in `scripts/landing/config.json`. The real
Host names, their addresses and aliases, the private repositories the pages must never name, and the OpenDesign Host and
project live in the gitignored `scripts/landing/config.local.json`, which only the maintainer's clone has.
`scripts/landing/od-constraints.md` is appended to every brief. `deploy` needs a logged-in `wrangler`
(`npx wrangler login`). `check` also fails when the page names a local file that is not under `site/`, except under
`docs/`, which is the documentation site, and when its text uses a word the house style bans (`landing.mjs check` lists
them).

## Documentation site

`docs-site/` is the documentation, a [Starlight](https://starlight.astro.build) (Astro) site built to static files and
served at https://getvesta.app/docs next to the landing page.

Most pages are written by hand under `docs-site/src/content/docs/`: `start/`, `guides/`, `reference/` (the CLI reference,
checked by `cmd/vesta/docs_test.go`, the control API, the settings and the Cookbook files) and `index.mdx`. A page's
`sidebar.order` sets its place. Three groups are generated at build time by `docs-site/scripts/sync.mjs`, so edit their
sources and never the copies: the glossary from `CONTEXT.md`, the decisions from `docs/adr`, and the agent skill page from
`skills/vesta/SKILL.md` with `docs-site/skill-intro.md` as its introduction. Their paths are listed in
`src/content/docs/.gitignore`.

For agents, the build also writes every page as Markdown at its URL with `.md` (`/docs/start/quick-start.md`), and
`/docs/llms.txt` and `/docs/llms-full.txt` ([llmstxt.org](https://llmstxt.org)), from the same pages
(`docs-site/scripts/llms.mjs`, routes in `docs-site/src/pages/`); `assemble.mjs` copies the two files to the site's root.
The sidebar's groups are `sections` in `llms.mjs`: a new top-level directory of pages goes there, or the build fails.
`start/install-with-an-agent.md` is what an agent installing Vesta follows; the landing page's first comment and
`llms.txt` point at it. `cmd/vesta/docs_test.go` checks its commands and flags, like the skill's.

The generator applies the landing page's privacy rules (`scripts/landing/config.json`): Host names become the landing's
aliases, and the build fails when any page, written by hand or generated, names something on the list
(`forbidden` in `sync.mjs`). A link that does not resolve to a page fails the build, and so does a built page that shows a
missing image.

The site wears the landing page's design: its fonts, colors and terminal come from the tokens of `site/index.html`, read
at build time (`src/styles/landing.css` is generated from them, `src/styles/vesta.css` builds on it). The screenshots in
`docs-site/public/shots/` are the web UI over the fake engines of the dev server, captured by
`docs-site/scripts/shots.mjs`, light, at twice the pixel density; recapture the ones a UI change alters. From the repo root:

```
scripts/docscheck.sh                           # install, test the generator, build, link, image and privacy checks
cd docs-site && npm run dev                    # live preview at http://localhost:4321/docs/
node docs-site/scripts/assemble.mjs OUT        # the landing page and /docs together, as deployed
node docs-site/scripts/shots.mjs [NAME...]     # recapture the web UI screenshots (Go, playwright-core, Chromium)
```

`landing.mjs deploy` publishes the assembled directory, the landing page and `/docs` in one Pages deployment, so a landing
deploy never drops `/docs`. Nothing deploys without that command; `docscheck.sh` only builds.

## Registry format drift

Vesta renders and pins the Registry's launches in Go, so a change upstream can silently diverge
([ADR 0016](adr/0016-registry-is-shared-cookbook-is-yours.md)). `scripts/registrydrift.sh` clones the Registry's HEAD
(`REGISTRY=DIR` uses a checkout), loads it, regenerates the `lab.py render` golden for every recipe and fails on a load
error, a render mismatch, or a top-level key of a launch, recipe or card that Vesta neither reads nor lists in
`internal/cookbook/testdata/registry-ignored-keys.json`. The `registry-drift` GitHub Actions workflow runs it daily. A
launch with `resources`, `prepare` or `companion` is refused (`vesta cookbook check` says so, and it does not start):
Vesta applies none of them.
