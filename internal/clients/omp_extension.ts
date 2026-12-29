// Vesta for omp, written by `vesta clients sync`: edits are overwritten. It asks Vesta which model each Role the
// Cookbook claims gets now, and omp calls that model with its own logins (ADR 0013): the main session's `default`
// Role when it starts, after a compaction and, while its context is short, before each prompt; a subagent's Role when
// it is spawned. A model the user picked (`--model`, `/model`) is left alone for the session, and a resumed session
// keeps being managed: Vesta records its choice in the session, and /new keeps the model Vesta left. `/vesta off`
// stops all of it for the process (the model stays as it is), `/vesta on` resumes and applies the Choice at once, and
// `/vesta` alone toggles. It tells Vesta, and only Vesta, which directory each session runs in when the session starts, so
// Vesta can say which project a request to one of its models was for: omp sends the session's id with every such request.
// It reports every call omp makes to a cloud Provider, never its content: the Role it was made for, the session and
// directory it belongs to, and whether the user put another model in place of Vesta's Choice (`override`), so
// Vesta can measure how often its choice was kept. When Vesta does not answer within 300 ms, omp keeps the model its config gives
// the Role and Vesta is not asked again for 30 s. The model is set for the session only: omp's config is never
// changed.
import { readFile } from "node:fs/promises";
import type { ExtensionAPI, ExtensionContext } from "@oh-my-pi/pi-coding-agent";

const BASE_URL = __VESTA_BASE_URL__;
const KEY_FILE = __VESTA_KEY_FILE__;
const CHOOSE_MS = 300;
const REPORT_MS = 2_000;
const QUIET_MS = 30_000;
const SHORT_CONTEXT = 64_000; // below it, a switch re-writes little into the new model's cache

// current is the model omp's config gives the Role on this Host, "" when Vesta cannot tell.
type Choice = { role: string; pool: string; member: string; model: string; why: string; current: string };

// Shared by every session of the process: the back-off, the key, and the choices made for subagents by model, so a
// subagent's calls are reported against the Pool member it was spawned on.
let quietUntil = 0;
let paused = false; // `/vesta off`: no choices for the main session or subagents; reports still go out
let key: string | undefined;
const spawned = new Map<string, Choice>();

// post sends body to the endpoint's path within timeout. A choice (quiet) is not asked while Vesta is quiet, and a
// choice that fails, or that Vesta refuses (any answer but ok, except 404: the Cookbook claims no such Role), makes
// it quiet for 30 s; a report is always sent, so no call goes unrecorded while Vesta is up. A 401 drops the cached
// key, so the next call reads the file again: a rotation rewrites it.
async function post(path: string, body: unknown, timeout: number, quiet: boolean): Promise<Response | undefined> {
	if (quiet && Date.now() < quietUntil) return undefined;
	try {
		key ??= (await readFile(KEY_FILE, "utf8")).trim();
		const res = await fetch(BASE_URL + path, {
			method: "POST",
			headers: { Authorization: `Bearer ${key}`, "Content-Type": "application/json" },
			body: JSON.stringify(body),
			signal: AbortSignal.timeout(timeout),
		});
		if (res.status === 401) key = undefined;
		if (quiet && !res.ok && res.status !== 404) quietUntil = Date.now() + QUIET_MS;
		return res;
	} catch {
		if (quiet) quietUntil = Date.now() + QUIET_MS;
		return undefined;
	}
}

// choose returns Vesta's Choice for role, undefined to keep what omp's config gives it: Vesta did not answer, the
// answer was no JSON Choice, the Cookbook claims no such Role, or the Strategies dropped every member.
// tokens is the context the step starts with, which a Pool's step Strategy classifies with the step's tools (an omp
// agent always has them); a step with no context yet counts as 0.
async function choose(role: string, tokens = 0): Promise<Choice | undefined> {
	const res = await post("/vesta/choose", { role, shape: { tools: true, tokens } }, CHOOSE_MS, true);
	if (!res?.ok) return undefined;
	try {
		const c = (await res.json()) as Choice;
		return c.model ? c : undefined;
	} catch {
		quietUntil = Date.now() + QUIET_MS;
		return undefined;
	}
}

// CHOICE_ENTRY is the session entry that records the Choice Vesta put the main session on, so a resumed session knows
// the model it restored is Vesta's and not a user's pick.
const CHOICE_ENTRY = "com.vesta.choice";

function nameOf(m: { provider: string; id: string } | undefined) {
	return m && `${m.provider}/${m.id}`;
}

export default function vesta(pi: ExtensionAPI) {
	let chosen: Choice | undefined; // the Choice the main session's model came from
	let held: string | undefined; // the model Vesta left the session on, or found it on when resumed
	let picked = false; // the user chose the model: Vesta leaves the session alone until it ends
	let unrecorded = false; // the session holds Vesta's model but not its Choice entry (a /new that kept the model)
	let declared = ""; // the session and directory Vesta was last told

	// declare tells Vesta which directory the session runs in, once per session and directory; a subagent has a session
	// of its own. One that Vesta did not take is told again before the next prompt.
	async function declare(ctx: ExtensionContext) {
		const body = { session: ctx.sessionManager.getSessionId(), cwd: ctx.sessionManager.getCwd() };
		const now = JSON.stringify(body);
		if (now === declared || Date.now() < quietUntil) return;
		if ((await post("/vesta/session", body, CHOOSE_MS, false))?.ok) declared = now;
	}

	// begin starts the main session's state: empty for a new session; for a resumed one, Vesta's recorded Choice,
	// unless the user picked a model after it (a model_change entry later than the record). A new session (keep) has no
	// record, but omp carries the model over from the old one: when that is the model Vesta left, it stays Vesta's.
	// A resumed session (resume) is begun while omp still has the old session's model, which it restores after
	// session_switch: Vesta left the model the record names, so that is what the session is held on.
	function begin(ctx: ExtensionContext, how?: "new" | "resume") {
		if (ctx.agent.kind !== "main") return;
		const before = { chosen, held, picked };
		chosen = held = undefined;
		picked = unrecorded = false;
		let recorded: Choice | undefined;
		let changed = false;
		for (const e of ctx.sessionManager.getBranch() as any[]) {
			if (e.type === "custom" && e.customType === CHOICE_ENTRY) {
				recorded = e.data;
				changed = false;
			} else if (e.type === "model_change" && (e.role ?? "default") === "default") changed = true;
		}
		if (!recorded) {
			if (how === "new" && !before.picked && before.held !== undefined && nameOf(ctx.models.current()) === before.held) {
				({ chosen, held } = before);
				unrecorded = true;
			}
			return;
		}
		if (changed) {
			picked = true;
		} else {
			chosen = recorded;
			held = how === "resume" ? recorded.model : nameOf(ctx.models.current());
		}
	}

	// decide puts the main session on Vesta's model for the `default` Role. The status line names the model while
	// Vesta acts and is cleared when it does not (no answer, no model, a model the user picked); omp is told once,
	// with the reason, each time the model actually changes. A model the user picked stays for the session, even when
	// it is the one omp's config gives the Role.
	// A forced decide (`/vesta on`) is the user's explicit ask: it skips the checks that read a model change as the
	// user's pick, since the user is the one asking Vesta to take over.
	async function decide(ctx: ExtensionContext, force = false) {
		if (ctx.agent.kind !== "main") return;
		if (paused) return ctx.ui.setStatus("vesta", "Vesta: off");
		if (force) picked = false;
		if (picked) return;
		const unpick = () => ((picked = true), ctx.ui.setStatus("vesta", undefined));
		const now = nameOf(ctx.models.current());
		// The model is not the one Vesta left: the user switched it.
		if (!force && held !== undefined && now !== held) return unpick();
		const c = await choose("default", ctx.getContextUsage?.()?.tokens ?? 0);
		const model = c && ctx.models.resolve(c.model);
		if (!c || !model) return ctx.ui.setStatus("vesta", undefined);
		// A new session on a model that is neither omp's config's nor Vesta's: `--model`, so it stays.
		if (!force && held === undefined && now && c.current && now !== c.current && now !== c.model) {
			chosen = c; // the Choice the user's pick displaced, for reports
			return unpick();
		}
		const switched = now !== c.model;
		if (switched && !(await pi.setModel(model))) return ctx.ui.setStatus("vesta", undefined);
		if (held !== c.model || unrecorded) pi.appendEntry(CHOICE_ENTRY, c);
		unrecorded = false;
		chosen = c;
		held = c.model;
		ctx.ui.setStatus("vesta", `Vesta: ${c.model.split("/").pop()}`);
		if (switched) ctx.ui.notify(`Vesta: ${c.model} (${c.why})`, "info");
	}

	pi.on("session_start", (_event, ctx) => (begin(ctx), Promise.all([declare(ctx), decide(ctx)])));
	pi.on("session_branch", (_event, ctx) => declare(ctx));
	pi.on("session_switch", async (event, ctx) => {
		if (ctx.agent.kind !== "main") return declare(ctx);
		if (event.reason !== "resume") {
			begin(ctx, event.reason === "new" ? "new" : undefined);
			await Promise.all([declare(ctx), decide(ctx)]);
			return;
		}
		// The model now is the old session's: decide waits for the next prompt, when omp has restored the resumed one's.
		begin(ctx, "resume");
		ctx.ui.setStatus("vesta", undefined);
		await declare(ctx);
	});
	pi.on("session_compact", (_event, ctx) => decide(ctx));
	pi.on("before_agent_start", async (_event, ctx) => {
		await declare(ctx);
		const used = ctx.getContextUsage()?.tokens;
		if (typeof used === "number" && used < SHORT_CONTEXT) await decide(ctx);
	});

	pi.on("before_subagent_spawn", async event => {
		if (paused) return;
		const role = event.modelRole?.replace(/^@/, "");
		if (!role) return;
		const c = await choose(role);
		if (!c) return;
		spawned.set(c.model, c);
		// omp's patterns after the first are the child's retry fallback chain: keep them behind Vesta's model.
		return { model: [c.model, ...event.patterns.filter((p: string) => p !== c.model)], note: `Vesta: ${c.why}` };
	});

	pi.on("message_end", (event, ctx) => {
		const m = event.message as {
			role?: string;
			provider?: string;
			model?: string;
			usage?: { input?: number; output?: number; cacheRead?: number; cacheWrite?: number };
			stopReason?: string;
			duration?: number;
			ttft?: number;
		};
		if (m.role !== "assistant" || !m.provider || !m.model || m.provider === "vesta") return;
		const model = `${m.provider}/${m.model}`;
		const main = ctx.agent.kind === "main";
		const c = main ? chosen : spawned.get(model);
		const role = main ? "default" : c?.role;
		// The main session's call went to another model than Vesta's Choice because the user said so (`/model`,
		// `--model`, `/vesta off`): the report names the Choice it displaced. A model that is Vesta's is no override,
		// even when the user picked it.
		const override = !main || c?.model === model ? "" : paused ? "off" : c || picked ? "picked" : "";
		const u = m.usage ?? {};
		const outcome = m.stopReason === "error" ? "error" : m.stopReason === "aborted" ? "cancelled" : "ok";
		void post(
			"/vesta/report",
			{
				model,
				...(c && (c.model === model || override) ? { pool: c.pool, member: c.member, why: c.why } : {}),
				...(role ? { role } : {}),
				...(override ? { override } : {}),
				status: outcome === "ok" ? 200 : 0,
				outcome,
				prompt_tokens: (u.input ?? 0) + (u.cacheRead ?? 0) + (u.cacheWrite ?? 0),
				cached_tokens: u.cacheRead ?? 0,
				output_tokens: u.output ?? 0,
				ttft_ms: Math.round(m.ttft ?? 0),
				duration_ms: Math.round(m.duration ?? 0),
				effort: pi.getThinkingLevel() ?? "",
				session: ctx.sessionManager.getSessionId(),
				cwd: ctx.sessionManager.getCwd(),
			},
			REPORT_MS,
			false,
		);
	});

	pi.registerCommand("vesta", {
		description: "Vesta model selection: on, off, or status (no argument toggles)",
		getArgumentCompletions: prefix =>
			["on", "off", "status"].filter(a => a.startsWith(prefix)).map(a => ({ value: a, label: a })),
		handler: async (args, ctx) => {
			const arg = args.trim().toLowerCase();
			if (arg !== "" && arg !== "on" && arg !== "off" && arg !== "status") {
				return ctx.ui.notify("Vesta: use /vesta on, off or status", "error");
			}
			if (arg === "status") {
				const how = paused ? "off" : picked ? "on, leaving this session on the model you picked" : "on";
				return ctx.ui.notify(`Vesta model selection: ${how}`, "info");
			}
			paused = arg === "" ? !paused : arg === "off";
			if (paused) {
				ctx.ui.setStatus("vesta", "Vesta: off");
				return ctx.ui.notify("Vesta model selection off: omp keeps its own models until /vesta on", "info");
			}
			ctx.ui.setStatus("vesta", undefined);
			ctx.ui.notify("Vesta model selection on", "info");
			await decide(ctx, true);
		},
	});
}
