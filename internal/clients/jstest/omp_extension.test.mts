// node --test internal/clients/jstest/*.test.mts: the omp extension against a fake omp and a fake Vesta endpoint.
import { test } from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

type Seen = { path: string; auth?: string; body: any };

// load starts a fake endpoint that waits delay ms, claims the Roles default and task (fake.model, Opus through max at first), and records
// every call. It answers 401 to any key but fake.key and a 200 with no JSON to a choice while fake.badJson is set.
// Then it loads a fresh copy of the extension pointed at it, as vesta clients sync writes it.
async function load(delay = 0) {
	const seen: Seen[] = [];
	const fake = { key: "secret-key", badJson: false, model: "anthropic/claude-opus-5-5" };
	const srv = http.createServer((req, res) => {
		let body = "";
		req.on("data", c => (body += c));
		req.on("end", () => {
			// A request may carry no body (a fire-and-forget report can be cut short); record it as {} rather than throw.
			const json = body ? JSON.parse(body) : {};
			seen.push({ path: req.url!, auth: req.headers.authorization, body: json });
			setTimeout(() => {
				if (req.headers.authorization !== `Bearer ${fake.key}`) return res.writeHead(401).end("{}");
				if (req.url !== "/v1/vesta/choose") return res.writeHead(204).end();
				if (fake.badJson) return res.writeHead(200).end("{not json");
				const { role } = json;
				if (role !== "default" && role !== "task") return res.writeHead(404).end("{}");
				res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(
					{ role, pool: role, member: "max:claude-opus-5-5", model: fake.model, why: "behind Pace",
						current: "anthropic/claude-sonnet-5-5" }));
			}, delay);
		});
	});
	await new Promise<void>(r => srv.listen(0, "127.0.0.1", () => r()));
	const dir = await mkdtemp(join(tmpdir(), "vesta-ext-"));
	await writeFile(join(dir, "key"), "secret-key\n");
	const src = (await readFile(new URL("../omp_extension.ts", import.meta.url), "utf8"))
		.replace("__VESTA_BASE_URL__", JSON.stringify(`http://127.0.0.1:${(srv.address() as any).port}/v1`))
		.replace("__VESTA_KEY_FILE__", JSON.stringify(join(dir, "key")));
	await writeFile(join(dir, "vesta.mts"), src);
	const { default: ext } = await import(join(dir, "vesta.mts"));
	const on: Record<string, Function> = {};
	const omp = { set: undefined as any, status: [] as (string | undefined)[], notes: [] as string[], entries: [] as [string, any][] };
	const commands: Record<string, any> = {};
	ext({ on: (e: string, h: Function) => (on[e] = h), registerCommand: (n: string, o: any) => (commands[n] = o), appendEntry: (t: string, d: any) => omp.entries.push([t, d]), setModel: async (m: any) => ((omp.set = m), true), getThinkingLevel: () => "high" });
	// ctx is a session of kind, with used tokens of context, on model now (omp's config gives default Sonnet), whose
	// persisted entries are branch.
	// now may be a function, for a model that changes after the handler returns (omp restoring a resumed session's).
	const ctx = (kind: string, used = 100_000, now: string | (() => string) = "anthropic/claude-sonnet-5-5", branch: any[] = []) => ({
		agent: { kind },
		sessionManager: { getBranch: () => branch, getSessionId: () => "s-1", getCwd: () => "/work/repo" },
		ui: { setStatus: (_: string, v: string | undefined) => omp.status.push(v), notify: (m: string) => omp.notes.push(m) },
		models: {
			resolve: (s: string) => ({ provider: s.split("/")[0], id: s.split("/")[1] }),
			current: () => {
				const n = typeof now === "function" ? now() : now;
				return { provider: n.split("/")[0], id: n.split("/")[1] };
			},
		},
		getContextUsage: () => ({ tokens: used }),
	});
	return { on, commands, omp, ctx, seen, fake, keyFile: join(dir, "key"), close: () => (srv.close(), srv.closeAllConnections()) };
}

// until polls cond every 10 ms for up to 5 s, so a test waits for the requests it expects rather than a fixed time.
async function until(cond: () => boolean, what: string) {
	for (const t0 = Date.now(); !cond(); await new Promise(r => setTimeout(r, 10))) {
		assert.ok(Date.now() - t0 < 5000, `timed out waiting for ${what}`);
	}
}

const chooses = (seen: Seen[]) => seen.filter(s => s.path === "/v1/vesta/choose").length;

test("the main session takes Vesta's model at start, and again before a prompt only while its context is short", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.omp.set?.id, "claude-opus-5-5");
		assert.equal(x.omp.status.at(-1), "Vesta: claude-opus-5-5", "the status line is short");
		assert.deepEqual(x.omp.notes, ["Vesta: anthropic/claude-opus-5-5 (behind Pace)"]);
		x.omp.set = undefined;
		await x.on.session_start({}, x.ctx("sub"));
		assert.equal(x.omp.set, undefined, "a subagent's own session_start changes nothing");
		await x.on.before_agent_start({}, x.ctx("main", 200_000));
		assert.equal(chooses(x.seen), 1);
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-opus-5-5"));
		assert.equal(chooses(x.seen), 2);
		assert.ok(x.seen.every(s => s.auth === "Bearer secret-key"));
	} finally {
		x.close();
	}
});

test("a subagent of a claimed Role is spawned on Vesta's model; other Roles keep theirs", async () => {
	const x = await load();
	try {
		const spawn = await x.on.before_subagent_spawn({ modelRole: "@task", patterns: ["anthropic/claude-sonnet-5-5"] }, x.ctx("main"));
		assert.equal(spawn.model[0], "anthropic/claude-opus-5-5");
		assert.match(spawn.note, /^Vesta: /);
		assert.equal(await x.on.before_subagent_spawn({ modelRole: "smol", patterns: [] }, x.ctx("main")), undefined);
	} finally {
		x.close();
	}
});

test("a subagent keeps omp's fallback chain behind Vesta's model, without repeating it", async () => {
	const x = await load();
	try {
		const patterns = ["anthropic/claude-sonnet-5-5", "anthropic/claude-opus-5-5", "openai-codex/gpt"];
		const spawn = await x.on.before_subagent_spawn({ modelRole: "task", patterns }, x.ctx("main"));
		assert.deepEqual(spawn.model, ["anthropic/claude-opus-5-5", "anthropic/claude-sonnet-5-5", "openai-codex/gpt"]);
	} finally {
		x.close();
	}
});

test("Provider calls are reported with their Pool member, Vesta's own are not", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		await x.on.before_subagent_spawn({ modelRole: "task", patterns: [] }, x.ctx("main"));
		const call = { role: "assistant", provider: "anthropic", model: "claude-opus-5-5" };
		x.on.message_end({ message: { ...call, usage: { input: 10, cacheRead: 1000, cacheWrite: 5, output: 40 },
			stopReason: "stop", duration: 3000, ttft: 800 } }, x.ctx("main"));
		x.on.message_end({ message: { role: "assistant", provider: "vesta", model: "inkling" } }, x.ctx("main"));
		x.on.message_end({ message: { ...call, stopReason: "aborted" } }, x.ctx("sub"));
		x.on.message_end({ message: { role: "assistant", provider: "openai-codex", model: "gpt" } }, x.ctx("main"));
		const isReport = (s: Seen) => s.path === "/v1/vesta/report";
		await until(() => x.seen.filter(isReport).length >= 3, "3 reports");
		const reports = x.seen.filter(isReport).map(s => s.body);
		assert.equal(reports.length, 3);
		assert.deepEqual(reports[0], { model: "anthropic/claude-opus-5-5", pool: "default", member: "max:claude-opus-5-5",
			why: "behind Pace", role: "default", status: 200, outcome: "ok", prompt_tokens: 1015, cached_tokens: 1000, output_tokens: 40,
			ttft_ms: 800, duration_ms: 3000, effort: "high", session: "s-1", cwd: "/work/repo" });
		assert.equal(reports[1].pool, "task", "a subagent's call is matched to its spawn");
		assert.equal(reports[1].role, "task", "and reported for its Role");
		assert.equal(reports[1].outcome, "cancelled");
		assert.equal(reports[2].model, "openai-codex/gpt");
		assert.equal(reports[2].override, "picked", "a main-session call on a model other than Vesta's Choice is the user's");
		assert.equal(reports[2].pool, "default", "and names the Choice it displaced");
	} finally {
		x.close();
	}
});

test("a model the user picked stays: --model at start, /model later", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main", 100_000, "anthropic/claude-haiku-5-5"));
		assert.equal(x.omp.set, undefined, "--model haiku is neither omp's config nor Vesta's choice");
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.omp.set?.id, "claude-opus-5-5", "omp's config model gives way to Vesta's");
		x.omp.set = undefined;
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "openai-codex/gpt"));
		assert.equal(x.omp.set, undefined, "a /model switch away from Vesta's choice stays");
		await x.on.before_agent_start({}, x.ctx("main", 50_000, "anthropic/claude-opus-5-5"));
		assert.equal(x.omp.set, undefined, "Vesta's own choice needs no new switch");
		assert.equal(chooses(x.seen), 2, "once the user switched, Vesta is not asked again");
	} finally {
		x.close();
	}
});

const record = { type: "custom", customType: "com.vesta.choice", data: { role: "default", pool: "default",
	member: "max:claude-opus-5-5", model: "anthropic/claude-opus-5-5", why: "behind Pace", current: "anthropic/claude-sonnet-5-5" } };

test("Vesta records its choice in the session, once per model", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		assert.deepEqual(x.omp.entries, [[record.customType, record.data]]);
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-opus-5-5"));
		assert.equal(x.omp.entries.length, 1, "the same model is not recorded again");
		x.fake.model = "anthropic/claude-haiku-5-5";
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-opus-5-5"));
		assert.equal(x.omp.entries.length, 2);
		assert.equal(x.omp.entries[1][1].model, "anthropic/claude-haiku-5-5");
	} finally {
		x.close();
	}
});

test("a resumed session on Vesta's recorded model is still managed", async () => {
	const x = await load();
	try {
		x.fake.model = "anthropic/claude-haiku-5-5"; // Vesta now chooses another model than the one recorded
		await x.on.session_start({}, x.ctx("main", 100_000, "anthropic/claude-opus-5-5", [record]));
		assert.equal(x.omp.set?.id, "claude-haiku-5-5", "the restored model is not mistaken for a user's pick");
		assert.equal(x.omp.status.at(-1), "Vesta: claude-haiku-5-5");
	} finally {
		x.close();
	}
});

test("a resumed session omp restored on its config's model, after Vesta's record, is switched again", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main", 100_000, "anthropic/claude-sonnet-5-5", [record]));
		assert.equal(x.omp.set?.id, "claude-opus-5-5");
	} finally {
		x.close();
	}
});

test("a resumed session where the user picked a model after Vesta's record stays on it", async () => {
	const x = await load();
	try {
		const pick = { type: "model_change", model: "anthropic/claude-sonnet-5-5" };
		await x.on.session_start({}, x.ctx("main", 100_000, "anthropic/claude-sonnet-5-5", [record, pick]));
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-sonnet-5-5", [record, pick]));
		assert.equal(x.omp.set, undefined);
		assert.equal(chooses(x.seen), 0);
	} finally {
		x.close();
	}
});

test("a /model back to omp's config model is a user pick too, and holds for the rest of the session", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.omp.set?.id, "claude-opus-5-5");
		x.omp.set = undefined;
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-sonnet-5-5"));
		await x.on.session_compact({}, x.ctx("main", 10_000, "anthropic/claude-sonnet-5-5"));
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-opus-5-5"));
		assert.equal(x.omp.set, undefined, "not even after the user's model equals Vesta's again");
		assert.equal(chooses(x.seen), 1);
		assert.equal(x.omp.status.at(-1), undefined);
		x.omp.set = undefined;
		await x.on.session_start({}, x.ctx("main")); // a new session is Vesta's again
		assert.equal(x.omp.set?.id, "claude-opus-5-5");
	} finally {
		x.close();
	}
});

test("omp is told once per actual switch; the status stays while Vesta acts and clears when it stops", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.omp.notes.length, 1);
		x.omp.status.length = 0;
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-opus-5-5"));
		assert.equal(x.omp.notes.length, 1, "the model is already Vesta's: nothing to tell");
		assert.deepEqual(x.omp.status, ["Vesta: claude-opus-5-5"]);
		x.fake.key = "rotated-key"; // Vesta stops answering
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "anthropic/claude-opus-5-5"));
		assert.equal(x.omp.status.at(-1), undefined, "status cleared");
		assert.equal(x.omp.notes.length, 1);
	} finally {
		x.close();
	}
});

test("a model the user picked clears the status line", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main", 100_000, "anthropic/claude-haiku-5-5"));
		assert.deepEqual(x.omp.status, [undefined]);
		assert.deepEqual(x.omp.notes, []);
	} finally {
		x.close();
	}
});

test("a 401 drops the cached key and starts the quiet period; the next call reads the rotated key", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.omp.set?.id, "claude-opus-5-5");
		x.omp.set = undefined;
		x.fake.key = "rotated-key"; // Vesta now knows another key; the file still holds the old one
		const opus = "anthropic/claude-opus-5-5";
		await x.on.before_agent_start({}, x.ctx("main", 10_000, opus));
		assert.equal(chooses(x.seen), 2);
		assert.equal(x.seen.at(-1)!.auth, "Bearer secret-key");
		await x.on.before_agent_start({}, x.ctx("main", 10_000, opus));
		assert.equal(chooses(x.seen), 2, "a refused choice makes Vesta quiet");
		await writeFile(x.keyFile, "rotated-key\n");
		x.on.message_end({ message: { role: "assistant", provider: "anthropic", model: "claude-haiku-5-5" } }, x.ctx("main"));
		await until(() => x.seen.some(s => s.path === "/v1/vesta/report"), "the report");
		assert.equal(x.seen.at(-1)!.auth, "Bearer rotated-key", "the next call, a report, read the file again");
	} finally {
		x.close();
	}
});

test("an answer that is no JSON does not throw, keeps omp's model and makes Vesta quiet", async () => {
	const x = await load();
	try {
		x.fake.badJson = true;
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.omp.set, undefined);
		assert.equal(await x.on.before_subagent_spawn({ modelRole: "task", patterns: [] }, x.ctx("main")), undefined);
		assert.equal(chooses(x.seen), 1, "the bad answer started the quiet period");
	} finally {
		x.close();
	}
});

test("a Role the Cookbook does not claim (404) does not make Vesta quiet", async () => {
	const x = await load();
	try {
		await x.on.before_subagent_spawn({ modelRole: "smol", patterns: [] }, x.ctx("main"));
		const spawn = await x.on.before_subagent_spawn({ modelRole: "task", patterns: [] }, x.ctx("main"));
		assert.equal(spawn.model[0], "anthropic/claude-opus-5-5");
	} finally {
		x.close();
	}
});

test("when Vesta is slower than 300 ms omp keeps its model, and Vesta is left alone for 30 s", async () => {
	const x = await load(1000);
	try {
		const t0 = Date.now();
		await x.on.session_start({}, x.ctx("main"));
		assert.ok(Date.now() - t0 < 600);
		assert.equal(x.omp.set, undefined);
		const asked = x.seen.length;
		await x.on.session_start({}, x.ctx("main"));
		assert.equal(x.seen.length, asked);
		x.on.message_end({ message: { role: "assistant", provider: "anthropic", model: "claude-haiku-5-5" } }, x.ctx("main"));
		await until(() => x.seen.length >= asked + 1, "the report");
		assert.equal(x.seen.length, asked + 1, "calls are still reported while Vesta is not asked");
	} finally {
		x.close();
	}
});

const OPUS = "anthropic/claude-opus-5-5";
const HAIKU = "anthropic/claude-haiku-5-5";

test("/new keeps managing the session on the model Vesta left, and records its choice in the new session", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		x.omp.set = undefined;
		x.fake.model = HAIKU; // Vesta now chooses another model than the one omp carries into the new session
		await x.on.session_switch({ reason: "new" }, x.ctx("main", 0, OPUS, []));
		assert.equal(x.omp.set?.id, "claude-haiku-5-5", "the carried-over model is not mistaken for a user's pick");
		assert.equal(x.omp.entries.length, 2);
		assert.equal(x.omp.entries[1][1].model, HAIKU);
		x.omp.set = undefined;
		await x.on.before_agent_start({}, x.ctx("main", 10_000, HAIKU));
		assert.equal(x.omp.set, undefined);
		assert.equal(chooses(x.seen), 3, "still managed: asked before the prompt");
	} finally {
		x.close();
	}
});

test("/new on Vesta's model records the choice in the new session and keeps reports attributed when Vesta is quiet", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		x.fake.key = "rotated-key"; // Vesta stops answering: the new session cannot be asked
		await x.on.session_switch({ reason: "new" }, x.ctx("main", 0, OPUS, []));
		x.on.message_end({ message: { role: "assistant", provider: "anthropic", model: "claude-opus-5-5" } }, x.ctx("main"));
		await until(() => x.seen.some(s => s.path === "/v1/vesta/report"), "the report");
		assert.equal(x.seen.at(-1)!.body.pool, "default", "the call is still matched to Vesta's Pool member");
	} finally {
		x.close();
	}
});

test("/new after the user picked a model, or on a model Vesta did not leave, starts as any new session", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "openai-codex/gpt")); // the user switched
		x.omp.set = undefined;
		await x.on.session_switch({ reason: "new" }, x.ctx("main", 0, "openai-codex/gpt", []));
		assert.equal(x.omp.set, undefined, "--model style: neither omp's config's nor Vesta's model stays");
		await x.on.session_switch({ reason: "new" }, x.ctx("main", 0, "anthropic/claude-sonnet-5-5", []));
		assert.equal(x.omp.set?.id, "claude-opus-5-5", "omp's config model gives way to Vesta's, as at a start");
	} finally {
		x.close();
	}
});

test("/resume waits for omp to restore the session's model, then manages it", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		x.omp.set = undefined;
		x.fake.model = HAIKU;
		const asked = chooses(x.seen);
		let model = "anthropic/claude-sonnet-5-5"; // the old session's model while session_switch runs
		const ctx = () => x.ctx("main", 10_000, () => model, [record]);
		await x.on.session_switch({ reason: "resume" }, ctx());
		assert.equal(x.omp.set, undefined, "nothing is set before omp restores the model, or it would be overwritten");
		assert.equal(chooses(x.seen), asked);
		assert.equal(x.omp.status.at(-1), undefined);
		model = OPUS; // omp restores the model Vesta recorded
		await x.on.before_agent_start({}, ctx());
		assert.equal(x.omp.set?.id, "claude-haiku-5-5", "the restored model is Vesta's, not a user's pick");
		assert.equal(x.omp.status.at(-1), "Vesta: claude-haiku-5-5");
	} finally {
		x.close();
	}
});

test("/new right after a /resume, before any prompt, keeps managing the session on the model Vesta left", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		await x.on.session_switch({ reason: "resume" }, x.ctx("main", 10_000, "anthropic/claude-sonnet-5-5", [record]));
		x.omp.set = undefined;
		x.fake.model = HAIKU;
		const asked = chooses(x.seen);
		await x.on.session_switch({ reason: "new" }, x.ctx("main", 0, OPUS, [])); // omp restored the resumed model by now
		assert.equal(chooses(x.seen), asked + 1);
		assert.equal(x.omp.set?.id, "claude-haiku-5-5", "still managed, not taken for a user's pick");
		assert.equal(x.omp.status.at(-1), "Vesta: claude-haiku-5-5");
	} finally {
		x.close();
	}
});

test("/resume into a session where the user picked a model leaves it alone, even with a long context", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		x.omp.set = undefined;
		const pick = { type: "model_change", model: "openai-codex/gpt" };
		let model = OPUS;
		const ctx = (used: number) => x.ctx("main", used, () => model, [record, pick]);
		await x.on.session_switch({ reason: "resume" }, ctx(0));
		model = "openai-codex/gpt";
		const asked = chooses(x.seen);
		await x.on.before_agent_start({}, ctx(200_000)); // too long for decide: begin must still run
		await x.on.session_compact({}, ctx(10_000));
		assert.equal(x.omp.set, undefined);
		assert.equal(chooses(x.seen), asked);
	} finally {
		x.close();
	}
});

test("/resume into a session Vesta managed attributes its calls to the recorded Choice from the first prompt on", async () => {
	const x = await load();
	try {
		await x.on.session_start({}, x.ctx("main"));
		await x.on.session_switch({ reason: "resume" }, x.ctx("main", 10_000, () => OPUS, [record]));
		await x.on.before_agent_start({}, x.ctx("main", 200_000, () => OPUS, [record]));
		x.on.message_end({ message: { role: "assistant", provider: "anthropic", model: "claude-opus-5-5" } }, x.ctx("main"));
		await until(() => x.seen.some(s => s.path === "/v1/vesta/report"), "the report");
		assert.equal(x.seen.at(-1)!.body.pool, "default");
	} finally {
		x.close();
	}
});

test("/vesta off stops choices for the main session and subagents but not reports; on takes over again, even after a pick", async () => {
	const x = await load();
	try {
		const cmd = (a: string, c = x.ctx("main")) => x.commands.vesta.handler(a, c);
		await x.on.session_start({}, x.ctx("main"));
		x.omp.set = undefined;
		await cmd("off");
		assert.equal(x.omp.status.at(-1), "Vesta: off");
		const asked = chooses(x.seen);
		await x.on.session_compact({}, x.ctx("main", 10_000));
		await x.on.before_agent_start({}, x.ctx("main", 10_000));
		assert.equal(await x.on.before_subagent_spawn({ modelRole: "task", patterns: [] }, x.ctx("main")), undefined);
		assert.equal(chooses(x.seen), asked, "no choice is asked while off");
		assert.equal(x.omp.set, undefined);
		x.on.message_end({ message: { role: "assistant", provider: "anthropic", model: "claude-opus-5-5" } }, x.ctx("main"));
		await until(() => x.seen.some(s => s.path === "/v1/vesta/report"), "the report");
		// The user picked another model meanwhile; turning on is an explicit ask, so Vesta takes over.
		await cmd("on", x.ctx("main", 200_000, "openai-codex/gpt"));
		assert.equal(x.omp.set?.id, "claude-opus-5-5");
		assert.equal(x.omp.status.at(-1), "Vesta: claude-opus-5-5");
		await cmd("");
		assert.equal(x.omp.status.at(-1), "Vesta: off", "no argument toggles");
		await cmd("bogus");
		assert.match(x.omp.notes.at(-1)!, /use \/vesta on, off or status/);
	} finally {
		x.close();
	}
});

const reportsOf = (x: { seen: Seen[] }) => x.seen.filter(s => s.path === "/v1/vesta/report").map(s => s.body);

test("a call on a model the user put in place of Vesta's Choice is reported as an override of that Choice", async () => {
	const x = await load();
	try {
		const call = (model: string) => ({ message: { role: "assistant", provider: model.split("/")[0], model: model.split("/")[1], stopReason: "stop" } });
		await x.on.session_start({}, x.ctx("main"));
		x.on.message_end(call("anthropic/claude-opus-5-5"), x.ctx("main")); // Vesta's Choice, kept
		// /model: the next prompt finds the session on another model, and so does the call even on a long context
		await x.on.before_agent_start({}, x.ctx("main", 10_000, "openai-codex/gpt"));
		x.on.message_end(call("openai-codex/gpt"), x.ctx("main", 200_000, "openai-codex/gpt"));
		x.on.message_end(call("openai-codex/gpt"), x.ctx("sub")); // a subagent is never overridden
		await until(() => reportsOf(x).length >= 3, "3 reports");
		const [kept, picked, sub] = reportsOf(x);
		assert.equal(kept.override, undefined);
		assert.deepEqual([kept.role, kept.pool, kept.member], ["default", "default", "max:claude-opus-5-5"]);
		assert.deepEqual([picked.override, picked.role, picked.pool, picked.member, picked.model],
			["picked", "default", "default", "max:claude-opus-5-5", "openai-codex/gpt"], "the Choice it displaced is named");
		assert.equal(sub.override, undefined);
	} finally {
		x.close();
	}
});

test("--model at start and /vesta off are overrides; Vesta's own model picked by the user is not", async () => {
	const x = await load();
	try {
		const call = (model: string) => ({ message: { role: "assistant", provider: model.split("/")[0], model: model.split("/")[1] } });
		await x.on.session_start({}, x.ctx("main", 100_000, "anthropic/claude-haiku-5-5")); // --model haiku
		x.on.message_end(call("anthropic/claude-haiku-5-5"), x.ctx("main"));
		await until(() => reportsOf(x).length >= 1, "the report");
		let [r] = reportsOf(x);
		assert.deepEqual([r.override, r.pool, r.member], ["picked", "default", "max:claude-opus-5-5"], "--model displaces the Choice Vesta made");

		const y = await load();
		try {
			await y.on.session_start({}, y.ctx("main"));
			await y.commands.vesta.handler("off", y.ctx("main"));
			y.on.message_end(call("openai-codex/gpt"), y.ctx("main"));
			y.on.message_end(call("anthropic/claude-opus-5-5"), y.ctx("main")); // still Vesta's model: kept
			await until(() => reportsOf(y).length >= 2, "2 reports");
			const [off, same] = reportsOf(y);
			assert.deepEqual([off.override, off.pool], ["off", "default"]);
			assert.equal(same.override, undefined, "the model Vesta chose is kept even while Vesta is off");
		} finally {
			y.close();
		}

		// Vesta never answered (quiet): the step has a Role and, when paused, an override, but no Pool to displace.
		const z = await load();
		try {
			z.fake.badJson = true;
			await z.on.session_start({}, z.ctx("main"));
			await z.commands.vesta.handler("off", z.ctx("main"));
			z.on.message_end(call("openai-codex/gpt"), z.ctx("main"));
			await until(() => reportsOf(z).length >= 1, "the report");
			[r] = reportsOf(z);
			assert.deepEqual([r.role, r.override, r.pool], ["default", "off", undefined]);
		} finally {
			z.close();
		}
	} finally {
		x.close();
	}
});

const declaredOf = (x: { seen: Seen[] }) => x.seen.filter(s => s.path === "/v1/vesta/session").map(s => s.body);

test("each session's directory is told to Vesta when it starts, before its first call, and once", async () => {
	const x = await load();
	try {
		const ctx = (kind: string, id: string, cwd = "/work/repo") =>
			({ ...x.ctx(kind), sessionManager: { getBranch: () => [], getSessionId: () => id, getCwd: () => cwd } });
		await x.on.session_start({}, ctx("main", "s-1"));
		assert.deepEqual(declaredOf(x), [{ session: "s-1", cwd: "/work/repo" }]);
		await x.on.before_agent_start({}, ctx("main", "s-1"));
		assert.equal(declaredOf(x).length, 1, "a prompt of the same session says nothing new");
		await x.on.session_switch({ reason: "new" }, ctx("main", "s-2"));
		await x.on.session_switch({ reason: "resume" }, ctx("main", "s-1"));
		await x.on.session_branch({}, ctx("main", "s-3"));
		await x.on.before_agent_start({}, ctx("main", "s-3", "/work/moved"));
		assert.deepEqual(declaredOf(x).slice(1).map(d => [d.session, d.cwd]),
			[["s-2", "/work/repo"], ["s-1", "/work/repo"], ["s-3", "/work/repo"], ["s-3", "/work/moved"]]);
		await x.commands.vesta.handler("off", ctx("main", "s-3", "/work/moved"));
		await x.on.session_start({}, ctx("sub", "s-4"));
		assert.equal(declaredOf(x).at(-1).session, "s-4", "a subagent has a session of its own, and /vesta off stops choices only");
	} finally {
		x.close();
	}
});

test("a directory Vesta did not take is told again before the next prompt, and stops no choice", async () => {
	const x = await load();
	try {
		x.fake.key = "rotated"; // the key the extension read is refused
		await x.on.session_start({}, x.ctx("sub"));
		x.fake.key = "secret-key";
		await x.on.before_agent_start({}, x.ctx("sub"));
		assert.equal(declaredOf(x).length, 2);
		await x.on.before_agent_start({}, x.ctx("main", 10_000));
		assert.equal(chooses(x.seen), 1, "a refused declaration does not make Vesta quiet");
	} finally {
		x.close();
	}
});
