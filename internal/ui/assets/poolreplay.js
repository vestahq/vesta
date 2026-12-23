// Replay of a Pool's recent requests on its graph: a strip of the newest requests under the graph; choosing one tries its
// shape on the Pool now (POST /pools/explain, drawn by poolgraph.js) and "Then vs now" sets what the Pool recorded for it
// against what the dry run says. Everything here is pure, for jstest; pools.js holds the state and the clicks.
import { compact, esc, stamp, unixSec } from "./format.js";
import { litMember, reasonLine } from "./poolgraph.js";
import { poolReasonText } from "./reasons.js";
import { clientLabel } from "./requests.js";

export const REPLAY_SHOWN = 6;
const REPLY_TOKENS = 1024; // a Pool's record keeps no reply size, so every replay asks for a short reply

// replayKey names a recorded request; the id is "" for one recorded before ids were kept, so the time is part of it.
export function replayKey(r) {
  return `${r.at}|${r.request_id || ""}`;
}

// replayBody is the POST /pools/explain body that tries recorded request r on pool again: its prompt size, effort and, when
// the record has them, its image count and whether it was a tool step (its class says so). Images stay 0 for a request
// recorded before they were kept. The Client is the Harness the record names; the record keeps no Role.
export function replayBody(pool, r) {
  const shape = { prompt_tokens: r.prompt_tokens || 0, reply_tokens: REPLY_TOKENS, images: r.images ?? 0, tools: (r.class || "").startsWith("tool") };
  if (r.effort) shape.effort = r.effort;
  const harness = clientLabel(r.client || "").name;
  return { model: pool.name, shape, client: harness ? { harness } : {} };
}

const recipeName = (id) => (id || "").slice((id || "").lastIndexOf("/") + 1);

// memberText is a recorded member for the screen: an Alias or plan:model as it is, a recipe that is no member any more by
// its name without the card.
export function memberText(m) {
  return /^[^:/]+:/.test(m || "") ? m : recipeName(m);
}

// thenOf is what the Pool recorded: the member, the reason in words and what held the card then (""; the record may not
// say).
export function thenOf(r) {
  const reason = [r.reason ? poolReasonText(r.reason) : "", r.why].filter(Boolean).join(": ");
  return { member: r.member, name: memberText(r.member), reason, code: r.reason || "", held: r.held ? recipeName(r.held) : "" };
}

// nowOf is what the dry run says: the member that answers and how, or "" and why not.
export function nowOf(reply) {
  const member = litMember(reply);
  if (!member) return { member: "", reason: reply.endpoint?.error?.text || reply.choice?.why || "no member can answer", code: "" };
  const step = (reply.endpoint?.order ?? []).find((s) => s.member === member);
  return { member, reason: reasonLine(step), code: step?.reason || "" };
}

// whyText is the one sentence on why then and now differ, or "Same member, same reason." when they do not.
export function whyText(then, now, reply) {
  if (!now.member) return `Nothing answers now: ${now.reason}.`;
  if (then.member !== now.member) {
    const m = (reply.members ?? []).find((x) => x.member === then.member);
    if (!m) return `${then.name} is not a member of ${reply.pool} now, so ${now.member} answers.`;
    const c = (m.checks ?? []).find((x) => x.id === m.dropped_by) ?? (m.checks ?? []).find((x) => x.verdict === "fail");
    if (m.standing === "dropped") return `${then.member} is dropped now${c ? `: ${c.strategy}, ${c.why}` : ""}, so ${now.member} answers.`;
    return `${now.member} comes before ${then.member} now.`;
  }
  if (then.code === now.code) return "Same member, same reason.";
  return then.held
    ? `The card changed hands: ${then.held} held it then, ${now.member} is ${poolReasonText(now.code) || "chosen"} now.`
    : `The card changed hands: it was ${poolReasonText(then.code) || "chosen"} then, ${poolReasonText(now.code) || "chosen"} now.`;
}

// shapeText is the recorded shape in words: "148k tokens · high effort · tool-long · 1 image".
export function shapeText(r) {
  const img = r.images ? `${r.images} image${r.images === 1 ? "" : "s"}` : "";
  return [`${compact(r.prompt_tokens || 0)} tokens`, r.effort ? `${r.effort} effort` : "", r.class, img].filter(Boolean).join(" · ");
}

// stripHTML is the strip of a Pool's newest requests; the one replayed (key) is pressed.
export function stripHTML(pool, key = "") {
  const list = (pool.recent || []).slice(0, REPLAY_SHOWN);
  if (!list.length) return "";
  const items = list.map((r) => {
    const k = replayKey(r);
    return `<button type="button" class="pg-req" data-replay="${esc(k)}" data-pool="${esc(pool.name)}" aria-pressed="${k === key}" title="${esc(shapeText(r))}">` +
      `<span class="num">${esc(stamp(unixSec(r.at), "24h"))}</span><span>${esc(clientLabel(r.client || "").name)}</span>` +
      `<span class="num">${esc(compact(r.prompt_tokens || 0))}</span><b class="mono">${esc(memberText(r.member))}</b></button>`;
  }).join("");
  return `<div class="pg-recent" role="group" aria-label="Replay a recent request on ${esc(pool.name)}"><span class="pg-k">Recent requests</span>${items}</div>`;
}

// vsHTML is Then vs now for recorded request r and the dry run's reply; "" with no replay, and a wait while the reply is
// still the one of another request (reply null).
export function vsHTML(pool, r, reply) {
  if (!r) return "";
  const back = `<button type="button" class="btn sm" data-replay-back>Back to now</button>`;
  if (!reply) return `<div class="pg-vs-in"><p class="fsub pg-wait" role="status">Replaying…</p>${back}</div>`;
  const then = thenOf(r);
  const now = nowOf(reply);
  const same = Boolean(now.member) && then.member === now.member;
  const held = r.held === undefined || r.held === null ? "what held the card is not recorded" : then.held ? `${then.held} held the card` : "the card was free";
  const col = (k, member, lines) => `<div class="pg-vs-col"><span class="pg-k">${k}</span><b class="mono">${esc(member || "No answer")}</b>${lines.filter(Boolean).map((l) => `<span class="pg-s">${esc(l)}</span>`).join("")}</div>`;
  return `<div class="pg-vs-in" data-same="${same}"><div class="pg-vs-h"><b>Then vs now</b>${back}</div>` +
    `<div class="pg-vs-grid">${col("Then", then.name, [stamp(unixSec(r.at), "24h") + " · " + shapeText(r), then.reason, held])}` +
    `${col("Now", now.member, [now.reason])}</div><p class="pg-why">${esc(whyText(then, now, reply))}</p></div>`;
}
