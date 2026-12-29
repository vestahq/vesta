// /docs/llms-full.txt, every page above Optional in one file (scripts/llms.mjs).
import type { APIRoute } from "astro";
import { getCollection } from "astro:content";
import { llmsFullTxt } from "../../scripts/llms.mjs";

export const GET: APIRoute = async ({ site }) =>
  new Response(llmsFullTxt(await getCollection("docs"), site!.origin), { headers: { "Content-Type": "text/plain; charset=utf-8" } });
