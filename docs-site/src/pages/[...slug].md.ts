// Every page of the docs as Markdown, at its URL with `.md` (scripts/llms.mjs).
import type { APIRoute, GetStaticPaths } from "astro";
import { getCollection } from "astro:content";
import { pageMarkdown } from "../../scripts/llms.mjs";

export const getStaticPaths = (async () => {
  const entries = await getCollection("docs");
  const ids = new Set(entries.map((e) => e.id));
  return entries.map((entry) => ({ params: { slug: entry.id }, props: { entry, ids } }));
}) satisfies GetStaticPaths;

export const GET: APIRoute = ({ props, site }) =>
  new Response(pageMarkdown(props.entry, site!.origin, props.ids), { headers: { "Content-Type": "text/markdown; charset=utf-8" } });
