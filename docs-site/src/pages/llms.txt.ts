// /docs/llms.txt, the index of the docs for agents (scripts/llms.mjs).
import type { APIRoute } from "astro";
import { getCollection } from "astro:content";
import { llmsTxt } from "../../scripts/llms.mjs";

export const GET: APIRoute = async ({ site }) =>
  new Response(llmsTxt(await getCollection("docs"), site!.origin), { headers: { "Content-Type": "text/plain; charset=utf-8" } });
