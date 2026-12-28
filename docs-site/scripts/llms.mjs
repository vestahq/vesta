// The docs for agents: every page as Markdown at its URL with `.md` (getvesta.app/docs/start/quick-start.md), and
// /docs/llms.txt and /docs/llms-full.txt in the llmstxt.org format, an index of those Markdown pages and all of them in
// one file. The routes in src/pages call these functions at build time over the same content collection the HTML pages
// are built from, so the Markdown cannot drift from the site; scripts/assemble.mjs copies the two files to the site's
// root as well.
//
// The sidebar's groups are defined here once (`sections`): astro.config.mjs builds the sidebar from them and llms.txt
// lists the pages in the same groups and order.
import { BASE, scan } from "./sync.mjs";

/** The sidebar's groups, in order: each one is a directory under src/content/docs. `optional` ones are collapsed in the
 * sidebar and listed under llms.txt's "Optional" heading, which an agent short of context may skip. */
export const sections = [
  { label: "Start", dir: "start" },
  { label: "Guides", dir: "guides" },
  { label: "Reference", dir: "reference" },
  { label: "Concepts", dir: "concepts" },
  { label: "For agents", dir: "agents" },
  { label: "Decisions (ADRs)", dir: "adr", optional: true },
];

/** The page an agent installing Vesta reads first; llms.txt names it above its lists. */
export const installPage = "start/install-with-an-agent";

const decode = (s) => s.replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");

/** The URL of a page's Markdown: `start/quick-start` is ORIGIN/docs/start/quick-start.md, the home page ORIGIN/docs/index.md. */
export const mdUrl = (origin, id) => `${origin}${BASE}/${id}.md`;

/**
 * Rewrites the site-relative URLs of one line so they work outside the site: a page (`/docs/start/quick-start/`) becomes
 * its Markdown URL, a file under /docs (`/docs/shots/fleet.png`) and the landing page (`/`) an absolute URL.
 */
function absolute(line, origin, ids) {
  return line.replace(/(\]\(|href="|src=")(\/[^)"\s]*)/g, (all, lead, path) => {
    const [, p, frag = ""] = /^([^#]*)(#.*)?$/.exec(path);
    if (p === `${BASE}/`) return lead + mdUrl(origin, "index") + frag;
    const page = new RegExp(`^${BASE}/(.+?)/?$`).exec(p)?.[1];
    if (page && ids.has(page)) return lead + mdUrl(origin, page) + frag;
    return lead + origin + path;
  });
}

/**
 * HTML written in a page (the home page's map, the screenshots' figures) as Markdown: a link stays a link, an image
 * becomes `![alt](src)`, a heading a heading; the other tags are dropped.
 */
function htmlLine(line) {
  return decode(
    line
      .trim()
      .replace(/<span class="num"[^>]*>.*?<\/span>/g, "")
      .replace(/<img\b[^>]*?\ssrc="([^"]+)"[^>]*?\salt="([^"]*)"[^>]*>/g, "![$2]($1)")
      .replace(/<a\b[^>]*?\shref="([^"]+)"[^>]*>(!\[[^\]]*\]\([^)]*\))<\/a>/g, "$2")
      .replace(/<a\b[^>]*?\shref="([^"]+)"[^>]*>(.*?)<\/a>/g, "[$2]($1)")
      .replace(/<code>(.*?)<\/code>/g, "`$1`")
      .replace(/<h2>(.*?)<\/h2>/g, "## $1")
      .replace(/<\/?[a-z][^>]*>/g, ""),
  ).trim();
}

/**
 * One page as Markdown: `# title`, the description as a quote, then its body, with HTML lines turned into Markdown and
 * site links made absolute. `entry` is a docs collection entry ({ id, body, data: { title, description } }); `ids` holds
 * the id of every page.
 */
export function pageMarkdown(entry, origin, ids) {
  const lines = [];
  for (const l of scan(entry.body ?? "")) {
    if (l.code) lines.push(l.text);
    else if (/^\s*</.test(l.text)) {
      // A line of HTML is a block of its own: a figure, a heading or a paragraph of the home page's map.
      const md = htmlLine(l.text);
      if (md) lines.push("", absolute(md, origin, ids), "");
    } else lines.push(absolute(l.text, origin, ids));
  }
  const body = lines.join("\n").replace(/\n{3,}/g, "\n\n").trim();
  const desc = entry.data.description ? `> ${entry.data.description}\n\n` : "";
  return `# ${entry.data.title}\n\n${desc}${body}\n`;
}

/** The page's place in the sidebar: its order, then its id. */
const byOrder = (a, b) => (a.data.sidebar?.order ?? Infinity) - (b.data.sidebar?.order ?? Infinity) || a.id.localeCompare(b.id);

/** The pages of each section in sidebar order; a page outside every section is an error, so none goes missing. */
export function grouped(entries) {
  const pages = entries.filter((e) => e.id !== "index" && e.id !== "404");
  const inside = (e, s) => e.id === s.dir || e.id.startsWith(`${s.dir}/`);
  const groups = sections.map((s) => ({ ...s, pages: pages.filter((e) => inside(e, s)).sort(byOrder) }));
  const stray = pages.filter((e) => !sections.some((s) => inside(e, s)));
  if (stray.length) throw new Error(`llms.txt: no section for ${stray.map((e) => e.id).join(", ")} (add it to sections in scripts/llms.mjs)`);
  return groups;
}

/** /docs/llms.txt: what Vesta is, the page to install it with, then a link to every page's Markdown, by section. */
export function llmsTxt(entries, origin) {
  const home = entries.find((e) => e.id === "index");
  const install = entries.find((e) => e.id === installPage);
  if (!home || !install) throw new Error(`llms.txt: the docs have no ${home ? installPage : "index"} page`);
  const out = [
    "# Vesta",
    "",
    `> ${home.data.description}`,
    "",
    `Installing or setting up Vesta for someone? Read [${install.data.title}](${mdUrl(origin, installPage)}) first: the ` +
      "commands in order, what to ask the person, how to check that it works and what to do when a step fails.",
    "",
    `Every page below is Markdown; drop \`.md\` and add \`/\` for its HTML page. [llms-full.txt](${origin}${BASE}/llms-full.txt) ` +
      "is every page above Optional in one file. The `vesta` command prints its own usage: `vesta help COMMAND`.",
    "",
    `- [${home.data.title}](${mdUrl(origin, "index")}): ${home.data.description}`,
  ];
  for (const g of grouped(entries)) {
    out.push("", `## ${g.optional ? "Optional" : g.label}`, "");
    for (const e of g.pages) out.push(`- [${e.data.title}](${mdUrl(origin, e.id)})${e.data.description ? `: ${e.data.description}` : ""}`);
  }
  return out.join("\n") + "\n";
}

/** /docs/llms-full.txt: the home page and every page of the sections above Optional, as Markdown, in llms.txt's order. */
export function llmsFullTxt(entries, origin) {
  const ids = new Set(entries.map((e) => e.id));
  const pages = [entries.find((e) => e.id === "index"), ...grouped(entries).filter((g) => !g.optional).flatMap((g) => g.pages)];
  return pages.map((e) => `<!-- ${mdUrl(origin, e.id)} -->\n${pageMarkdown(e, origin, ids)}`).join("\n\n");
}
