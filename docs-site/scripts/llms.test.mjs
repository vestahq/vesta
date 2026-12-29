import assert from "node:assert/strict";
import test from "node:test";
import { grouped, installPage, llmsFullTxt, llmsTxt, pageMarkdown } from "./llms.mjs";

const origin = "https://getvesta.app";
const page = (id, body = "", order, title = id) => ({ id, body, data: { title, description: `About ${id}.`, sidebar: { order } } });
const ids = new Set(["index", "start/quick-start", "guides/pools", "adr"]);

test("a page's Markdown links pages to their Markdown, files and the landing page to absolute URLs, and leaves code alone", () => {
  const body = [
    "See [Pools](/docs/guides/pools/#roles), the [home](/docs/), the [ADRs](/docs/adr/) and [getvesta.app](/).",
    "The [skill file](/docs/skills/vesta/SKILL.md) and [GitHub](https://github.com/vestahq/vesta).",
    "```sh",
    "curl /docs/guides/pools/",
    "```",
  ].join("\n");
  assert.equal(
    pageMarkdown(page("start/quick-start", body, 1, "Quick start"), origin, ids),
    [
      "# Quick start",
      "",
      "> About start/quick-start.",
      "",
      "See [Pools](https://getvesta.app/docs/guides/pools.md#roles), the [home](https://getvesta.app/docs/index.md), the " +
        "[ADRs](https://getvesta.app/docs/adr.md) and [getvesta.app](https://getvesta.app/).",
      "The [skill file](https://getvesta.app/docs/skills/vesta/SKILL.md) and [GitHub](https://github.com/vestahq/vesta).",
      "```sh",
      "curl /docs/guides/pools/",
      "```",
      "",
    ].join("\n"),
  );
});

test("HTML in a page becomes Markdown: a screenshot an image, the home page's map headings and links", () => {
  const body = [
    '<figure class="vesta-shot"><a href="/docs/shots/fleet.png"><img class="shot" src="/docs/shots/fleet.png" width="1440" alt="The &quot;Fleet&quot; view" loading="lazy"></a></figure>',
    "<ol class=\"doc-map\">",
    "  <li>",
    '    <span class="num" aria-hidden="true">01</span>',
    "    <h2>Start</h2>",
    '    <p>The <a href="/docs/start/quick-start/">Quick start</a> and <code>vesta try</code>.</p>',
    "  </li>",
    "</ol>",
  ].join("\n");
  assert.equal(
    pageMarkdown(page("index", body), origin, ids),
    [
      "# index",
      "",
      "> About index.",
      "",
      '![The "Fleet" view](https://getvesta.app/docs/shots/fleet.png)',
      "",
      "## Start",
      "",
      "The [Quick start](https://getvesta.app/docs/start/quick-start.md) and `vesta try`.",
      "",
    ].join("\n"),
  );
});

test("llms.txt names the install page first, lists every page by section in sidebar order, and the ADRs as Optional", () => {
  const entries = [
    page("index", "", undefined, "Vesta documentation"),
    page("start/quick-start", "", 2, "Quick start"),
    page(installPage, "", 3, "Install Vesta with an agent"),
    page("start/overview", "", 1, "Overview"),
    page("adr", "", 0, "Decisions"),
    page("adr/0001-x", "", 1, "ADR 0001"),
  ];
  const txt = llmsTxt(entries, origin);
  assert.match(txt, /^# Vesta\n\n> About index\.\n\nInstalling or setting up Vesta for someone\? Read \[Install Vesta with an agent\]\(https:\/\/getvesta\.app\/docs\/start\/install-with-an-agent\.md\) first/);
  const lists = txt.slice(txt.indexOf("## Start"));
  assert.equal(
    lists,
    [
      "## Start",
      "",
      "- [Overview](https://getvesta.app/docs/start/overview.md): About start/overview.",
      "- [Quick start](https://getvesta.app/docs/start/quick-start.md): About start/quick-start.",
      "- [Install Vesta with an agent](https://getvesta.app/docs/start/install-with-an-agent.md): About start/install-with-an-agent.",
      "",
      "## Guides",
      "",
      "",
      "## Reference",
      "",
      "",
      "## Concepts",
      "",
      "",
      "## For agents",
      "",
      "",
      "## Optional",
      "",
      "- [Decisions](https://getvesta.app/docs/adr.md): About adr.",
      "- [ADR 0001](https://getvesta.app/docs/adr/0001-x.md): About adr/0001-x.",
      "",
    ].join("\n"),
  );
  const full = llmsFullTxt(entries, origin);
  assert.ok(full.includes("# Install Vesta with an agent") && full.includes("# Vesta documentation"));
  assert.ok(!full.includes("# ADR 0001"), "llms-full.txt leaves the Optional section out");
});

test("a page in no section fails the build rather than going missing from llms.txt", () => {
  assert.throws(() => grouped([page("index"), page("misc/x")]), /no section for misc\/x/);
});
