// The scenario of the Pools view: the request to try on every Pool (a preset, or a prompt size, Tools and Images, the
// Harness, Role and reasoning effort), and the what-if state of one Pool's members (loaded, Host down, over pace, a game
// holds the card, the Group partner loaded), which POST /pools/explain reads in place of the Host's. Everything here is a
// pure function of the scenario and the replies, for jstest; pools.js owns the state and the requests.
import { compact, esc } from "./format.js";

// ---- the request ----

// The prompt-size slider is logarithmic from 1k to 256k tokens: position 0 to SLIDER_MAX, 100 to a doubling.
export const SLIDER_MAX = 800;
const TOKENS_MIN = 1000;
export const TICKS = [1000, 8000, 64000, 256000];

// tokensAt is the prompt size at a slider position, to three significant figures (a reader does not tell 40,693 from 40,700).
export function tokensAt(pos) {
  const t = TOKENS_MIN * 2 ** (Math.min(Math.max(pos, 0), SLIDER_MAX) / 100);
  return Number(t.toPrecision(3));
}

// posAt is the slider position of a prompt size, clamped to the slider's ends.
export function posAt(tokens) {
  return Math.min(SLIDER_MAX, Math.max(0, Math.round(100 * Math.log2(Math.max(tokens, 1) / TOKENS_MIN))));
}

// EFFORTS are the reasoning efforts a request may carry. No rule reads one yet (ADR 0022, decision 5).
export const EFFORTS = ["low", "medium", "high"];

// scenarioOf is the scenario a preset sets: a copy of its shape and who asks, and the preset's id.
export function scenarioOf(preset) {
  return { preset: preset.id, shape: { ...preset.shape }, client: { ...preset.client } };
}

// change sets one field of a scenario and returns the new one. The scenario is then no preset's, whichever control changed it.
// The Role follows the Harness: it is dropped when the Harness changes, and a scenario without a Harness has none.
export function change(sc, field, value) {
  const shape = { ...sc.shape };
  const client = { ...sc.client };
  switch (field) {
    case "tokens": shape.prompt_tokens = value; break;
    case "tools": shape.tools = Boolean(value); break;
    case "images": shape.images = value ? 1 : 0; break;
    case "effort":
      if (value) shape.effort = value;
      else delete shape.effort;
      break;
    case "harness":
      delete client.role;
      if (value) client.harness = value;
      else delete client.harness;
      break;
    case "role":
      if (value) client.role = value;
      else delete client.role;
      break;
    default: throw new Error(`no scenario field ${field}`);
  }
  return { preset: "", shape, client };
}

// harnessesOf are the Harnesses some Pool's Roles name, in the order they first appear, with the scenario's own last.
export function harnessesOf(pools, sc) {
  const out = [];
  for (const h of [...pools.flatMap((p) => (p.roles || []).map((r) => r.harness)), sc.client.harness || ""]) {
    if (h && !out.includes(h)) out.push(h);
  }
  return out;
}

// rolesOf are the Roles of harness some Pool names, plus the scenario's own.
export function rolesOf(pools, harness, sc) {
  const out = [];
  for (const r of [...pools.flatMap((p) => (p.roles || []).filter((x) => x.harness === harness).map((x) => x.role)), harness === sc.client.harness ? sc.client.role || "" : ""]) {
    if (r && !out.includes(r)) out.push(r);
  }
  return out;
}

// ---- what-if ----

// WHAT-IFS are the switches of a member's popover: key, label, and what it sets in what_if (member state, or the Host's
// card). Which of them a member has depends on what it is (switchesFor).
const LABELS = { loaded: "Loaded", host_down: "Host down", plan_over_pace: "Over pace", card_taken: "Game holds the card", group_partner_loaded: "Group partner loaded" };
const TITLES = {
  loaded: "Whether it holds its Host's card, ready",
  host_down: "Its Host cannot take an engine",
  plan_over_pace: "Its Plan is ahead of Pace",
  card_taken: "A game or another app holds this Host's card: no member that is not loaded fits it",
  group_partner_loaded: "The other members of its Group are loaded with it",
};

// emptyWhatIf is the state of a scenario that changes nothing.
export const emptyWhatIf = () => ({ card_taken: false, members: {} });

// whatIfBody is the what_if of a POST /pools/explain body for a Pool's state, or undefined when it changes nothing.
export function whatIfBody(state) {
  if (!state) return undefined;
  const members = Object.fromEntries(Object.entries(state.members).filter(([, s]) => Object.keys(s).length));
  if (!state.card_taken && !Object.keys(members).length) return undefined;
  const out = {};
  if (state.card_taken) out.card_taken = true;
  if (Object.keys(members).length) out.members = members;
  return out;
}

// whatIfCount is how many switches the state has turned away from the real state.
export function whatIfCount(state) {
  if (!state) return 0;
  return (state.card_taken ? 1 : 0) + Object.values(state.members).reduce((n, s) => n + Object.keys(s).length, 0);
}

const isLocal = (m, reply) => m.kind === "alias" && m.host === reply.host;

// LOADED_CHECKS are the ids of the checks that say the member is ready, by "goes first": loaded on this Host, ready on a
// peer. In a Pool that goes by its order, loaded moves nobody ahead and says it by passing.
const LOADED_CHECKS = ["loaded", "ready_on_peer"];

// realLoaded is whether the member holds its Host's card in the reply it is given (the real state when the reply has no what-if).
export function realLoaded(m) {
  return (m?.checks || []).some((c) => LOADED_CHECKS.includes(c.id) && (c.verdict === "prefer" || c.verdict === "pass"));
}

// realGroupLoaded is whether the member's Group partner is loaded, as the reply says.
function realGroupLoaded(m) {
  return (m?.checks || []).some((c) => c.id === "group" && c.verdict === "prefer");
}

// switchesFor are the what-if switches of member m of reply: [key, label, title].
export function switchesFor(m, reply) {
  const keys = m.kind === "provider"
    ? ["plan_over_pace"]
    : ["loaded", "host_down", ...(isLocal(m, reply) ? ["card_taken"] : []), ...(m.group?.length ? ["group_partner_loaded"] : [])];
  return keys.map((k) => [k, LABELS[k], TITLES[k]]);
}

// switchOn is the value a member's switch shows: what the scenario sets, else the real state (real is the reply of the
// Pool without what-if). A Group partner that really is loaded cannot be switched off: the switch is fixed on.
export function switchOn(state, key, m, real) {
  const own = state?.members[m.member] || {};
  switch (key) {
    case "card_taken": return Boolean(state?.card_taken);
    case "loaded": return own.loaded ?? realLoaded(real);
    case "group_partner_loaded": return Boolean(own.group_partner_loaded) || realGroupLoaded(real);
    default: return Boolean(own[key]);
  }
}

// switchFixed is whether a switch cannot be turned: a Group partner the Host really has loaded.
export function switchFixed(state, key, m, real) {
  return key === "group_partner_loaded" && realGroupLoaded(real) && !state?.members[m.member]?.group_partner_loaded;
}

// setSwitch returns the state with member's key turned on or off. A game that holds the card has taken it from what Vesta
// loaded: turning it on unloads the members of this Host in the Pool, turning it off gives their state back.
export function setSwitch(state, member, key, on, reply) {
  const next = { card_taken: state.card_taken, members: Object.fromEntries(Object.entries(state.members).map(([k, v]) => [k, { ...v }])) };
  const own = (name) => (next.members[name] ??= {});
  if (key === "card_taken") {
    next.card_taken = on;
    for (const m of reply.members.filter((x) => isLocal(x, reply))) {
      if (on) own(m.member).loaded = false;
      else delete own(m.member).loaded;
    }
  } else if (key === "loaded") {
    own(member).loaded = on;
  } else if (on) {
    own(member)[key] = true;
  } else {
    delete own(member)[key];
  }
  for (const [name, s] of Object.entries(next.members)) if (!Object.keys(s).length) delete next.members[name];
  return next;
}

// resetMember returns the state with everything the scenario sets on member taken back to the real state; a member on
// this Host also gives back the card a game held.
export function resetMember(state, member, reply) {
  const m = reply.members.find((x) => x.member === member);
  if (m && isLocal(m, reply) && state.card_taken) state = setSwitch(state, member, "card_taken", false, reply);
  const next = { card_taken: state.card_taken, members: { ...state.members } };
  delete next.members[member];
  return next;
}

// changedMembers are the members whose state the scenario sets differently from the real one: they carry a dot.
export function changedMembers(state, reply, real) {
  const out = new Set();
  if (!whatIfCount(state)) return out;
  for (const m of reply.members || []) {
    const own = state.members[m.member] || {};
    const r = (real?.members || []).find((x) => x.member === m.member);
    const differs =
      (own.loaded !== undefined && (!r || own.loaded !== realLoaded(r))) ||
      Boolean(own.host_down) || Boolean(own.plan_over_pace) ||
      (Boolean(own.group_partner_loaded) && !(r && realGroupLoaded(r))) ||
      (state.card_taken && isLocal(m, reply));
    if (differs) out.add(m.member);
  }
  return out;
}

// whatIfHTML is the switches at the foot of a member's popover: one switch for each state it can be in, and the way back
// to the real state. real is the reply of the Pool without what-if. "" for a member with no switches.
export function whatIfHTML(state, m, reply, real, pool) {
  const rm = (real?.members || []).find((x) => x.member === m.member);
  const rows = switchesFor(m, reply).map(([key, label, title]) => {
    const fixed = switchFixed(state, key, m, rm);
    return `<label class="pg-sw${fixed ? " fixed" : ""}" title="${esc(fixed ? `${title}: it is, on the Host` : title)}"><span>${esc(label)}</span>` +
      `<input type="checkbox" role="switch" data-whatif="${esc(key)}" data-pool="${esc(pool)}" data-member="${esc(m.member)}"${switchOn(state, key, m, rm) ? " checked" : ""}${fixed ? " disabled" : ""}></label>`;
  }).join("");
  if (!rows) return "";
  const own = state?.members[m.member];
  const dirty = Boolean((own && Object.keys(own).length) || (state?.card_taken && isLocal(m, reply)));
  return `<fieldset class="pg-whatif"><legend>What if</legend><div class="pg-sws">${rows}</div>` +
    `<button type="button" class="pg-reset" data-whatif-reset data-pool="${esc(pool)}" data-member="${esc(m.member)}"${dirty ? "" : " disabled"}>Reset to real state</button>` +
    `<p class="fsub">Changes only what this dry run reads, never the Host.</p></fieldset>`;
}

// whatIfNote is the line under a Pool's graph while its what-if state changes anything: the graph is not the real one.
export function whatIfNote(state, pool) {
  const n = whatIfCount(state);
  if (!n) return "";
  return `<p class="pg-whatif-note" role="status"><span class="pg-dot" aria-hidden="true"></span>The graph is a what-if: ${n} state${n === 1 ? "" : "s"} set away from the real one. ` +
    `<button type="button" class="pg-reset" data-whatif-reset-all data-pool="${esc(pool)}">Reset to real state</button></p>`;
}

// ---- the bar ----

// peerNote says how old the peers' state the replies read is: "" when no peer was asked.
export function peerNote(replies) {
  const asked = replies.flatMap((r) => (r?.peers || []).filter((p) => p.answered));
  if (!asked.length) return "";
  const age = Math.max(...asked.map((p) => p.age_ms || 0));
  return age < 1000 ? "Peers asked just now." : `Peers' state is ${Math.round(age / 1000)} s old.`;
}

// winnerLine is the one sentence the collapsed sheet of a phone shows: the Pool and what answers it.
export function winnerLine(name, text) {
  return name && text ? `${name}: ${text}` : "";
}

const opt = (value, label, current) => `<option value="${esc(value)}"${value === current ? " selected" : ""}>${esc(label)}</option>`;

// scenarioHTML is the scenario bar: the presets, the prompt-size slider, the Tools and Images switches, the Harness, Role and
// reasoning effort, asking the peers again, and what the dry run is. On a phone it is a sheet fixed to the bottom of the
// screen with a handle: o.open shows every control, else the presets and the winner sentence. o.pools are the Pools (for the
// Harnesses and Roles), o.presets the presets, o.win the winner sentence and o.peers the note on the peers' state.
export function scenarioHTML(sc, o) {
  const harness = sc.client.harness || "";
  const roles = harness ? rolesOf(o.pools, harness, sc) : [];
  const tokens = sc.shape.prompt_tokens;
  const presets = o.presets.map((p) => `<button type="button" data-preset="${esc(p.id)}" aria-pressed="${p.id === sc.preset}">${esc(p.label)}</button>`).join("");
  const ticks = TICKS.map((t) => `<span style="left:${(posAt(t) / SLIDER_MAX) * 100}%">${compact(t)}</span>`).join("");
  const sw = (key, label, on) => `<label class="pg-sw"><span>${label}</span><input type="checkbox" role="switch" data-sc="${key}"${on ? " checked" : ""}></label>`;
  return `<section class="pg-scenario" data-open="${Boolean(o.open)}" aria-label="The request to try on every Pool">` +
    `<button type="button" class="pg-handle" data-sheet aria-expanded="${Boolean(o.open)}" aria-controls="pg-sc-more"><span class="pg-grip" aria-hidden="true"></span><span class="pg-handle-t">Scenario · ${o.open ? "collapse" : "expand"} controls</span></button>` +
    `<div class="pg-sc-presets"><div class="seg" role="group" aria-label="Request to try on every Pool">${presets}</div></div>` +
    `<p class="pg-sc-win fsub" role="status" aria-live="polite">${esc(o.win || "")}</p>` +
    `<div class="pg-sc-more" id="pg-sc-more">` +
    `<div class="pg-sc-row">` +
    `<div class="pg-size"><label for="pg-tokens">Prompt size <output id="pg-tokens-out" for="pg-tokens">${compact(tokens)} tokens</output></label>` +
    `<input type="range" id="pg-tokens" data-sc="tokens" min="0" max="${SLIDER_MAX}" step="1" value="${posAt(tokens)}" aria-valuetext="${compact(tokens)} tokens"><div class="pg-ticks" aria-hidden="true">${ticks}</div></div>` +
    `${sw("tools", "Tools", sc.shape.tools)}${sw("images", "Images", sc.shape.images > 0)}</div>` +
    `<div class="pg-sc-row pg-sc-who">` +
    `<div class="pfield"><label class="pfield-k" for="pg-harness">Harness</label><div class="pbox"><select id="pg-harness" class="pinput" data-sc="harness">${opt("", "Endpoint", harness)}${harnessesOf(o.pools, sc).map((h) => opt(h, h, harness)).join("")}</select></div></div>` +
    `<div class="pfield"><label class="pfield-k" for="pg-role">Role</label><div class="pbox"><select id="pg-role" class="pinput" data-sc="role"${harness ? "" : " disabled"}>${opt("", harness ? "no Role" : "none", sc.client.role || "")}${roles.map((r) => opt(r, r, sc.client.role || "")).join("")}</select></div></div>` +
    `<div class="pfield"><label class="pfield-k" for="pg-effort">Reasoning effort <code>no rule reads it yet</code></label><div class="pbox"><select id="pg-effort" class="pinput" data-sc="effort">${opt("", "not set", sc.shape.effort || "")}${EFFORTS.map((e) => opt(e, e, sc.shape.effort || "")).join("")}</select></div></div></div>` +
    `<div class="pg-sc-foot"><div class="pg-ask"><button type="button" class="btn sm" data-sc-fresh>Ask the peers again now</button>` +
    `<span class="fsub pg-peers" role="status">${esc(o.peers || "")}</span></div>` +
    `<span class="fsub pg-dry">A dry run on this Host: nothing is started, loaded or recorded.</span></div>` +
    `</div></section>`;
}
