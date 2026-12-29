// The Roles view's evidence for a Role: what each candidate did on whole tasks in an Exam (a row per candidate: Probe,
// completion, silent stops, time, cost per solved task, and whether the report is still good), a run's live progress with
// its cancel, and the human-check page where the few Attempts a person must look at are shown with the diff, the
// reference and the verdict. The Audition's pairwise tally stays below, collapsed (roles.js). The exported helpers are
// pure, for jstest.
import { ApiError, get, post, del } from "./api.js";
import { esc } from "./format.js";

const $ = (id) => document.getElementById(id);

const POLL_MS = 1500;

// ---- pure helpers ----

// pct writes a share (0 to 1) as a whole percent, or an em dash when absent.
export function pct(share) {
  return share === null || share === undefined || Number.isNaN(share) ? "—" : `${Math.round(share * 100)} %`;
}

// wallText writes a duration in milliseconds: "42 s", or "3 min 5 s" from two minutes up.
export function wallText(ms) {
  if (!(ms > 0)) return "—";
  const s = Math.round(ms / 1000);
  return s >= 120 ? `${Math.floor(s / 60)} min ${s % 60} s` : `${s} s`;
}

// usd writes an API-equivalent cost with the precision its size needs.
export function usd(x) {
  if (x === null || x === undefined || Number.isNaN(x)) return "—";
  if (x === 0) return "$0";
  return `$${Number(x).toFixed(x >= 1 ? 2 : x >= 0.01 ? 3 : 4)}`;
}

// costText is a mode's cost per solved task as two figures, never mixed: a local candidate's GPU-seconds (it spends no
// quota), a Provider model's API-equivalent $. Nothing solved is infinite.
export function costText(m, local) {
  if (local) {
    const gpu = m.gpu_seconds_per_solved === null || m.gpu_seconds_per_solved === undefined ? "infinite" : `${Math.round(m.gpu_seconds_per_solved)} GPU-s`;
    return { main: gpu, note: m.quota_saved_usd > 0 ? `quota saved ≥ ${usd(m.quota_saved_usd)}` : "no quota spent" };
  }
  return { main: m.cost_per_solved_usd === null || m.cost_per_solved_usd === undefined ? "infinite" : usd(m.cost_per_solved_usd), note: "API-equivalent" };
}

// statusOf is the chip of a saved report: why it cannot be relied on, or that it can.
export function statusOf(rep) {
  if (rep.probe && !rep.probe.pass) return { text: "probe failed", cls: "need", title: "The Probe ended the Exam: no Exercise ran." };
  if (rep.stale) return { text: "stale", cls: "need", title: `Run it again: ${rep.stale}.` };
  return { text: "fresh", cls: "", title: "The report matches the Exam and the candidate's launch." };
}

// probeText is a report's Probe in a few words.
export function probeText(p) {
  if (!p) return "—";
  return `${p.pass ? "passed" : "failed"} · ${pct(p.accuracy)}${p.silent_stops > 0 ? ` · ${p.silent_stops} silent` : ""}`;
}

// reportsByRole groups saved reports by Role, each Role's candidates in the order given.
export function reportsByRole(reports) {
  const out = new Map();
  for (const r of [...reports].sort((a, b) => a.role.localeCompare(b.role))) {
    if (!out.has(r.role)) out.set(r.role, []);
    out.get(r.role).push(r);
  }
  return out;
}

// solvedText writes the Attempts solved, a partial counting half: "7.5", "8".
export function solvedText(n) {
  return Number.isInteger(n) ? String(n) : String(Math.round(n * 10) / 10);
}

function lines(rep, cell) {
  if (!rep.modes?.length) return `<span class="num">—</span>`;
  return rep.modes.map((m) => {
    const c = cell(m);
    const text = typeof c === "string" ? { main: c } : c;
    return `<span class="ev-line num"><span class="ev-mode">${esc(m.mode)}</span> ${esc(text.main)}${text.note ? ` <span class="fine">${esc(text.note)}</span>` : ""}</span>`;
  }).join("");
}

// reportRowHTML is one candidate's row of a Role's table.
export function reportRowHTML(rep) {
  const st = statusOf(rep);
  const exercises = rep.modes?.[0]?.exercises?.length ?? 0;
  return `<tr data-candidate="${esc(rep.candidate)}">` +
    `<td class="strong" data-label="Candidate"><span class="mono id">${esc(rep.candidate)}</span>` +
    `<span class="fine">Exam ${esc(rep.exam)} v${esc(rep.version)}${exercises ? ` · ${exercises} Exercises` : ""}${rep.reference ? ` · against ${esc(rep.reference)}` : ""}</span></td>` +
    `<td class="wrap" data-label="Probe">${esc(probeText(rep.probe))}</td>` +
    `<td class="wrap" data-label="Completion">${lines(rep, (m) => ({ main: pct(m.completion_rate), note: `${solvedText(m.solved)} of ${m.attempts}${m.partial ? `, ${m.partial} partial` : ""}` }))}</td>` +
    `<td class="wrap" data-label="Silent stops">${lines(rep, (m) => pct(m.silent_stop_rate))}</td>` +
    `<td class="wrap" data-label="Median time">${lines(rep, (m) => wallText(m.median_wall_ms))}</td>` +
    `<td class="wrap" data-label="Per solved task">${lines(rep, (m) => costText(m, rep.local))}</td>` +
    `<td class="wrap" data-label="Status"><span class="tag ${st.cls}" title="${esc(st.title)}">${esc(st.text)}</span></td></tr>`;
}

// roleTableHTML is one Role's evidence: a table of its candidates' reports.
export function roleTableHTML(role, reports) {
  return `<section class="ev-role" aria-label="${esc(role)} Exam results"><h3>${esc(role)}</h3>` +
    `<div class="ev-wrap"><div class="table-wrap" role="region" tabindex="0" aria-label="Exam results for ${esc(role)}"><table class="ev-table"><thead><tr>` +
    `<th scope="col">Candidate</th><th scope="col">Probe</th><th scope="col">Completion</th><th scope="col">Silent stops</th>` +
    `<th scope="col">Median time</th><th scope="col">Per solved task</th><th scope="col">Status</th></tr></thead>` +
    `<tbody>${reports.map(reportRowHTML).join("")}</tbody></table></div></div>` +
    `<p class="fine ev-legend">Completion, time and cost read per Harness mode: strict is the parser as is, forgiving repairs the slips of local models.</p></section>`;
}

// stepMark is the sign and word of a graded Attempt.
export function stepMark(s) {
  if (s.ungraded) return { sign: "?", word: "ungraded", cls: "bad" };
  if (s.solved >= 1) return { sign: "✓", word: "solved", cls: "ok" };
  if (s.solved > 0) return { sign: "½", word: "partial", cls: "half" };
  return { sign: "×", word: s.stop === "done" ? "failed" : `failed (${s.stop})`, cls: "bad" };
}

// progressText says where a running Run is.
export function progressText(run) {
  if (run.status !== "running") return "";
  if (run.phase === "probe") {
    const p = run.probe;
    return `Probe: ${p ? p.ran : 0} turns asked${p?.total ? ` of ${p.total}` : ""}`;
  }
  const c = run.current;
  if (!c) return `${run.done} of ${run.planned} Attempts`;
  return `Exercise ${c.exercise_n} of ${c.exercises} · Attempt ${c.attempt} of ${c.attempts} (${c.mode}) · ${run.done} of ${run.planned} done`;
}

// runBody is the POST /exams/runs body for the form's values.
export function runBody(f) {
  const body = { exam: f.exam, role: f.role, candidate: f.candidate.trim(), attempts: Number(f.attempts) || 3, mode: f.mode || "both" };
  if (f.reference.trim()) body.reference = f.reference.trim();
  if (f.judge.trim()) body.judge = f.judge.trim();
  if (f.confirm) body.confirm_quota = true;
  return body;
}

// diffHTML marks the lines of a diff: added, removed, hunk and file headers. Every text is escaped.
export function diffHTML(text) {
  if (!text) return `<span class="muted">(nothing)</span>`;
  return text.split("\n").map((l) => {
    const cls = l.startsWith("+++") || l.startsWith("---") || l.startsWith("diff ") || l.startsWith("index ") ? "d-file"
      : l.startsWith("@@") ? "d-hunk" : l.startsWith("+") ? "d-add" : l.startsWith("-") ? "d-del" : "";
    return cls ? `<span class="${cls}">${esc(l)}</span>` : esc(l);
  }).join("\n");
}

// The reasons of exam.Review's Why, in a sentence of what to look for.
const WHY = {
  "tests failed, judge accepted": "The check failed and the judge accepted: either the test or the judge is wrong.",
  "the judge's answer was invalid": "The judge gave no valid verdict, so the Attempt counts as failed.",
  "judge-graded sample": "A random judge-graded Attempt, for a spot check.",
};

// whyText says in a sentence why an Attempt is on the human-check list; an unknown reason is shown as it is.
export function whyText(why) {
  return WHY[why] || why;
}

// gradeLines says how an Attempt was graded, one line per source.
export function gradeLines(g) {
  const out = [];
  if (g?.tests) out.push(g.tests.passed ? "The check passed." : `The check failed: ${g.tests.error || "see the output"}.`);
  if (g?.judge) {
    out.push(g.judge.verdict === "ungraded"
      ? `The judge (${g.judge.model}) gave no valid verdict.`
      : `The judge (${g.judge.model}) says ${g.judge.verdict}: ${g.judge.reason}`);
  }
  return out;
}

// reviewHTML is the human-check page for one item: the task, how it was graded, and the candidate's diff beside the
// reference. i is the item's place in the list of n.
export function reviewHTML(item, i, n) {
  const meta = [
    `<span class="tag">${esc(item.exercise)}</span>`, item.kind && `<span class="tag q">${esc(item.kind)}</span>`,
    item.repo && `<span class="tag q">${esc(item.repo)}</span>`, `<span class="tag q">${esc(item.mode)} · Attempt ${esc(item.attempt)}</span>`,
  ].filter(Boolean).join("");
  const grade = gradeLines(item.grade).map((l) => `<li>${esc(l)}</li>`).join("");
  const out = item.grade?.tests?.output
    ? `<details class="ctx"><summary>Check output</summary><pre role="region" tabindex="0" aria-label="Check output">${esc(item.grade.tests.output)}</pre></details>` : "";
  const pane = (title, id, body) => `<section class="answer" aria-labelledby="${id}"><h3 id="${id}">${title}</h3>` +
    `<pre role="region" tabindex="0" aria-label="${title}">${body}</pre></section>`;
  return `<p class="pnotice" role="status">${esc(whyText(item.why))}</p><div class="tags">${meta}</div>` +
    `<h3 class="ctx-h">Task</h3><pre class="task" role="region" tabindex="0" aria-label="Task">${esc(item.instructions)}</pre>` +
    `<h3 class="ctx-h">How it was graded</h3><ul class="ev-grade">${grade || "<li>Not graded.</li>"}</ul>${out}` +
    `<p class="fine">Attempt ended: ${esc(item.stop)}${item.detail ? ` — ${esc(item.detail)}` : ""}. ${item.files_changed?.length ? `Changed ${esc(item.files_changed.join(", "))}.` : "It changed nothing."}</p>` +
    `<div class="ab">${pane("Candidate's change", "rv-cand", diffHTML(item.diff))}${pane("Reference", "rv-ref", diffHTML(item.reference_diff))}</div>` +
    `<p class="fine num">${i + 1} of ${n}</p>`;
}

// ---- state ----

const ev = {
  reports: null, // GET /exams/reports, or {error}
  runs: null, // GET /exams/runs, or {error}
  exams: null, // GET /exams, or {error}
  roles: [], // the Roles' Choices of GET /roles
  form: { exam: "", role: "", candidate: "", reference: "", judge: "", attempts: "3", mode: "both", confirm: false },
  formOpen: false,
  formError: "",
  starting: false,
  dismissed: new Set(),
  saved: new Map(), // run id -> what saving answered
  review: null, // {run, n, item, error} while the human-check page is open
  timer: 0,
  seq: 0,
};
let notify = () => {};
let fail = () => {};
let repaint = () => {}; // the Roles view's full render
let onReview = () => {}; // told when the human-check page opens or closes

async function load(path) {
  try {
    return { data: await get(path) };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    return { error: err.message };
  }
}

// setEvidenceRoles gives the form the Roles' Choices of GET /roles.
export function setEvidenceRoles(roles) {
  ev.roles = roles || [];
}

// loadEvidence reads what the card shows. It returns false when a newer load has begun.
export async function loadEvidence() {
  const seq = ++ev.seq;
  const [reports, runs, exams] = await Promise.all([load("/exams/reports"), load("/exams/runs"), load("/exams")]);
  if (seq !== ev.seq) return false;
  ev.reports = reports;
  ev.runs = runs;
  ev.exams = exams;
  return true;
}

// evidenceReady is whether the card has what it shows.
export function evidenceReady() {
  return Boolean(ev.reports && ev.runs && ev.exams);
}

// resetEvidence drops everything loaded, for a Host switch.
export function resetEvidence() {
  ev.seq++;
  clearTimeout(ev.timer);
  ev.reports = ev.runs = ev.exams = null;
  ev.review = null;
  ev.formError = "";
  ev.starting = false;
  ev.saved.clear();
  ev.dismissed.clear();
  const el = $("exam-review");
  if (el) el.hidden = true;
}

// reviewing is whether the human-check page is open.
export function reviewing() {
  return Boolean(ev.review);
}

// ---- the card ----

function noticeHTML(text, bad) {
  return `<p class="pnotice${bad ? " bad" : ""}" role="status">${esc(text)}</p>`;
}

const NO_EXAMS = "does not run Exams";

function latestRun() {
  return (ev.runs?.data?.runs || []).find((r) => !ev.dismissed.has(r.id));
}

function runHTML(run) {
  const who = `<b class="mono clip">${esc(run.request.candidate)}</b><span class="fine clip">for ${esc(run.request.role)} · Exam ${esc(run.request.exam)} v${esc(run.version)}</span>`;
  const forWhom = `${run.request.candidate} for ${run.request.role}`;
  const marks = run.steps.map((s) => {
    const m = stepMark(s);
    return `<li class="ev-step ${m.cls}" title="${esc(`${s.exercise}, ${s.mode} Attempt ${s.attempt}: ${m.word}${s.verdict ? ` (judge ${s.verdict})` : ""}`)}"><span aria-hidden="true">${m.sign}</span>` +
      `<span class="vh">${esc(`${s.exercise} ${s.mode} ${s.attempt}: ${m.word}`)}</span></li>`;
  }).join("");
  let state;
  let body = "";
  let acts = "";
  if (run.status === "running") {
    state = `<span class="tag q">running</span>`;
    const done = run.phase === "probe" ? run.probe?.ran || 0 : run.done;
    const total = run.phase === "probe" ? run.probe?.total || 20 : run.planned;
    body = `<div class="ev-bar" role="progressbar" aria-label="Progress of ${esc(forWhom)}" aria-valuemin="0" aria-valuemax="${total}" aria-valuenow="${done}"><span style="width:${Math.min(100, (100 * done) / Math.max(1, total)).toFixed(1)}%"></span></div>` +
      `<p class="fine num ev-progress" role="status">${esc(progressText(run))}</p>`;
    acts = `<button class="btn sm" type="button" data-ev-cancel="${esc(run.id)}" aria-label="Cancel the run of ${esc(forWhom)}">Cancel</button>`;
  } else if (run.status === "done") {
    const rep = run.report;
    const probeFailed = rep?.probe && !rep.probe.pass;
    state = `<span class="tag${probeFailed ? " need" : ""}">${probeFailed ? "probe failed" : "done"}</span>`;
    if (probeFailed) {
      body = noticeHTML(`The Probe failed: ${rep.probe.passed} of ${rep.probe.ran} turns right, ${rep.probe.silent_stops} silent stops. No Exercise ran. ` +
        `A failed Probe usually means a broken chat template, tool parser or Dialect.`, true);
    } else {
      body = `<ul class="ev-sum num">${rep.modes.map((m) => `<li><b>${esc(m.mode)}</b> completion ${esc(pct(m.completion_rate))} (${esc(solvedText(m.solved))} of ${esc(m.attempts)}${m.partial ? `, ${m.partial} partial` : ""}${m.ungraded ? `, ${m.ungraded} ungraded` : ""})</li>`).join("")}</ul>`;
    }
    const s = ev.saved.get(run.id);
    const saved = run.saved || s;
    const label = saved ? "Saved to Cookbook" : "Save to Cookbook";
    acts = `<button class="btn sm primary" type="button" data-ev-save="${esc(run.id)}" aria-label="${label}: ${esc(forWhom)}"${saved ? " disabled" : ""}>${label}</button>`;
    if (run.human_check.length) {
      acts += `<button class="btn sm" type="button" data-ev-review="${esc(run.id)}" aria-label="Human check of ${esc(forWhom)}">Human check (${run.human_check.length})</button>`;
    }
    acts += `<button class="btn sm" type="button" data-ev-dismiss="${esc(run.id)}" aria-label="Dismiss the run of ${esc(forWhom)}">Dismiss</button>`;
    if (s?.push_error) body += noticeHTML(`Saved and committed, but not pushed: ${s.push_error}`, true);
  } else {
    state = `<span class="tag need">${esc(run.status)}</span>`;
    body = noticeHTML(run.error || run.status, run.status === "failed");
    acts = `<button class="btn sm" type="button" data-ev-dismiss="${esc(run.id)}" aria-label="Dismiss the run of ${esc(forWhom)}">Dismiss</button>`;
  }
  return `<article class="ev-run" data-run="${esc(run.id)}"><header class="aud-head"><div class="aud-names">${who}</div><div class="tags">${state}</div></header>` +
    body + (marks ? `<ol class="ev-steps" aria-label="Attempts so far">${marks}</ol>` : "") +
    (acts ? `<div class="aud-actions" role="group" aria-label="Actions for ${esc(forWhom)}">${acts}</div>` : "") + `</article>`;
}

function runPanelHTML() {
  if (ev.runs.error) return ev.runs.error.includes(NO_EXAMS) ? "" : noticeHTML(`Could not load Exam runs: ${ev.runs.error}`, true);
  const run = latestRun();
  return run ? runHTML(run) : "";
}

function reportsHTML() {
  if (ev.reports.error) {
    return ev.reports.error.includes(NO_EXAMS)
      ? noticeHTML("This Host does not run Exams.", false)
      : noticeHTML(`Could not load Exam reports: ${ev.reports.error}`, true);
  }
  const reps = ev.reports.data.reports || [];
  if (!reps.length) {
    return `<p class="empty lead"><span class="empty-h">No Exam report yet</span><span class="empty-p">An Exam runs a candidate through the Harness on real tasks. ` +
      `Add Exercises on the Exams view, then run one below.</span></p>`;
  }
  return [...reportsByRole(reps)].map(([role, rs]) => roleTableHTML(role, rs)).join("");
}

function fieldHTML(id, label, input, hint = "") {
  return `<div class="pfield"><label class="pfield-k" for="${id}">${label}</label>${input}${hint ? `<p class="pdef">${esc(hint)}</p>` : ""}</div>`;
}

function formHTML() {
  if (ev.runs.error?.includes(NO_EXAMS)) return "";
  const f = ev.form;
  const exams = ev.exams.data?.exams || [];
  const roles = [...new Set(ev.roles.map((c) => c.role))];
  if (!roles.includes(f.role)) f.role = roles[0] || "";
  if (!exams.some((e) => e.name === f.exam)) f.exam = exams[0]?.name || "";
  if (!exams.length || !roles.length) {
    return `<p class="fine ev-none">${roles.length ? "There is no Exam to run yet: add Exercises on the Exams view first." : "No Role is claimed on this Host, so there is nothing to run an Exam for."}</p>`;
  }
  const opts = (xs, cur) => xs.map((x) => `<option value="${esc(x)}"${x === cur ? " selected" : ""}>${esc(x)}</option>`).join("");
  const currents = [...new Set(ev.roles.map((c) => c.current).filter(Boolean))].map((m) => `<option value="${esc(m)}"></option>`).join("");
  const text = (id, key, ph, list = "") => `<div class="pbox"><input type="text" id="${id}" class="pinput mono" data-ev="${key}" value="${esc(f[key])}" placeholder="${esc(ph)}"${list ? ` list="${list}"` : ""} autocomplete="off" spellcheck="false"></div>`;
  return `<details class="pmore ev-form"${ev.formOpen ? " open" : ""}><summary>Run an Exam</summary>` +
    `<form id="ev-run-form" novalidate><div class="pfields">` +
    fieldHTML("ev-role", "Role", `<div class="pbox"><select id="ev-role" class="pinput" data-ev="role">${opts(roles, f.role)}</select></div>`) +
    fieldHTML("ev-exam", "Exam", `<div class="pbox"><select id="ev-exam" class="pinput" data-ev="exam">${opts(exams.map((e) => e.name), f.exam)}</select></div>`) +
    fieldHTML("ev-candidate", "Candidate", text("ev-candidate", "candidate", "a Cookbook alias or Pool"), "The model the endpoint serves. It sits the Exam through the Harness as the exam Client.") +
    fieldHTML("ev-reference", "Reference (optional)", text("ev-reference", "reference", "provider/model", "ev-currents") + `<datalist id="ev-currents">${currents}</datalist>`, "The model the Role uses now: the quota a local candidate saves is priced at it.") +
    fieldHTML("ev-judge", "Judge", text("ev-judge", "judge", "anthropic/claude-sonnet-5-5"), "Grades the judge-graded Exercises and second-guesses a failed check. Another family than the candidate; needed unless every Exercise has a check.") +
    fieldHTML("ev-attempts", "Attempts per Exercise", `<div class="pbox"><input type="number" id="ev-attempts" class="pinput" data-ev="attempts" min="1" max="10" value="${esc(f.attempts)}"></div>`) +
    fieldHTML("ev-mode", "Harness mode", `<div class="pbox"><select id="ev-mode" class="pinput" data-ev="mode">${["both", "strict", "forgiving"].map((m) => `<option value="${m}"${m === f.mode ? " selected" : ""}>${m}</option>`).join("")}</select></div>`) +
    `</div><label class="pradio ev-confirm"><input type="checkbox" id="ev-confirm" data-ev="confirm"${f.confirm ? " checked" : ""}> I agree to spend the quota of a Plan (a judge, or a candidate that runs on one)</label>` +
    `<p class="pfield-err" id="ev-err" role="alert" tabindex="-1"${ev.formError ? "" : " hidden"}>${esc(ev.formError)}</p>` +
    `<div class="pform-acts"><button class="btn primary" type="submit" id="ev-go"${ev.starting ? " disabled" : ""}>Run Exam</button></div>` +
    `<p class="fine">A run probes the candidate for about a minute, then runs its Attempts one at a time on the card, grading each as it ends. ` +
    `It can be cancelled, and nothing is saved until you save it.</p></form></details>`;
}

// evidenceHTML is the card: the Role's Exam results first, then pairwise (the Audition's section, drawn by the caller)
// collapsed under them.
export function evidenceHTML(pairwise) {
  return `<section class="card panel" id="evidence" aria-labelledby="ev-h"><div class="panel-head"><h2 id="ev-h" tabindex="-1">Evidence</h2></div>` +
    `<p class="fine ev-intro">Exam results come first: whether a candidate finishes real tasks through the Harness. A failed Exam only warns; it never refuses a Pool member.</p>` +
    `<div id="ev-run">${runPanelHTML()}</div><div id="ev-reports">${reportsHTML()}</div>${formHTML()}${pairwise}</section>`;
}

// drawRuns redraws the run's panel and the reports in place, leaving the form alone: a poll must not take the focus
// from a field being typed in.
function drawRuns() {
  const r = $("ev-run");
  const t = $("ev-reports");
  if (!r || !t || !evidenceReady()) return;
  r.innerHTML = runPanelHTML();
  t.innerHTML = reportsHTML();
}

// afterRender starts or stops the poll that follows a running Run.
export function afterRender() {
  clearTimeout(ev.timer);
  if (!evidenceReady() || !(ev.runs.data?.runs || []).some((r) => r.status === "running")) return;
  ev.timer = setTimeout(poll, POLL_MS);
}

async function poll() {
  const seq = ev.seq;
  const wasRunning = (ev.runs.data?.runs || []).filter((r) => r.status === "running").map((r) => r.id);
  const runs = await load("/exams/runs");
  if (seq !== ev.seq) return;
  if (!runs.data) {
    afterRender();
    return;
  }
  ev.runs = runs;
  if (wasRunning.some((id) => runs.data.runs.find((r) => r.id === id)?.status !== "running")) ev.reports = await load("/exams/reports");
  if (seq !== ev.seq) return;
  drawRuns();
  afterRender();
}

// ---- the human-check page ----

function renderReview() {
  const el = $("exam-review");
  const r = ev.review;
  el.hidden = !r;
  if (!r) return;
  const run = (ev.runs?.data?.runs || []).find((x) => x.id === r.run);
  const list = run?.human_check || [];
  const title = run ? `Human check · ${run.request.candidate} for ${run.request.role}` : "Human check";
  const nav = `<div class="panel-head"><h2 id="rv-h" tabindex="-1">${esc(title)}</h2>` +
    `<button class="btn sm" type="button" data-rv-prev${r.n > 0 ? "" : " disabled"}>Previous</button>` +
    `<button class="btn sm" type="button" data-rv-next${r.n < list.length - 1 ? "" : " disabled"}>Next</button>` +
    `<button class="link-btn" type="button" data-rv-back>Back to the summary</button></div>`;
  let body;
  if (r.error) body = noticeHTML(`Could not load the Attempt: ${r.error}`, true);
  else if (!r.item) body = `<p class="empty"><span class="empty-p">Loading…</span></p>`;
  else body = reviewHTML(r.item, r.n, list.length);
  el.innerHTML = nav + body;
}

async function openReview(runId, n) {
  const r = { run: runId, n, item: null, error: "" };
  ev.review = r;
  onReview();
  renderReview();
  $("rv-h")?.focus({ preventScroll: true });
  try {
    r.item = await get(`/exams/runs/review?id=${encodeURIComponent(runId)}&n=${n}`);
  } catch (err) {
    r.error = err.message;
  }
  if (ev.review !== r) return;
  renderReview();
  $("rv-h")?.focus({ preventScroll: true });
  window.scrollTo({ top: 0 });
}

function closeReview() {
  ev.review = null;
  renderReview();
  onReview();
}

// ---- actions ----

async function start() {
  const f = ev.form;
  ev.formError = "";
  if (!f.candidate.trim()) ev.formError = "Name the candidate model.";
  if (ev.formError) {
    repaint();
    $("ev-err")?.focus();
    return;
  }
  ev.starting = true;
  repaint();
  try {
    await post("/exams/runs", runBody(f));
    ev.dismissed.clear();
    ev.runs = await load("/exams/runs");
  } catch (err) {
    ev.formError = err.message;
  }
  ev.starting = false;
  if (!ev.formError) ev.formOpen = false;
  repaint();
  if (ev.formError) $("ev-err")?.focus();
}

async function cancel(id) {
  try {
    await del(`/exams/runs?id=${encodeURIComponent(id)}`);
  } catch (err) {
    fail(`Could not cancel: ${err.message}`);
  }
  ev.runs = await load("/exams/runs");
  drawRuns();
  afterRender();
}

async function save(id) {
  try {
    const reply = await post("/exams/runs/save", { id });
    ev.saved.set(id, reply || {});
    if (reply?.push_error) fail("Saved and committed, but not pushed");
    else notify("Saved to the Cookbook");
  } catch (err) {
    fail(`Could not save: ${err.message}`);
  }
  ev.reports = await load("/exams/reports");
  ev.runs = await load("/exams/runs");
  repaint();
}

// onClick handles the card's and the review page's buttons; it returns whether the click was one of theirs.
export function onClick(event) {
  const t = event.target;
  let b;
  if ((b = t.closest("button[data-ev-cancel]"))) cancel(b.dataset.evCancel).catch((e) => fail(e.message));
  else if ((b = t.closest("button[data-ev-save]"))) save(b.dataset.evSave).catch((e) => fail(e.message));
  else if ((b = t.closest("button[data-ev-dismiss]"))) {
    ev.dismissed.add(b.dataset.evDismiss);
    repaint();
  } else if ((b = t.closest("button[data-ev-review]"))) openReview(b.dataset.evReview, 0).catch((e) => fail(e.message));
  else if (t.closest("button[data-rv-back]")) closeReview();
  else if ((b = t.closest("button[data-rv-prev]")) && !b.disabled) openReview(ev.review.run, ev.review.n - 1).catch((e) => fail(e.message));
  else if ((b = t.closest("button[data-rv-next]")) && !b.disabled) openReview(ev.review.run, ev.review.n + 1).catch((e) => fail(e.message));
  else return false;
  return true;
}

function onInput(event) {
  const el = event.target.closest?.("[data-ev]");
  if (!el) return;
  ev.form[el.dataset.ev] = el.type === "checkbox" ? el.checked : el.value;
}

function onSubmit(event) {
  if (event.target.id !== "ev-run-form") return;
  event.preventDefault();
  start().catch((e) => fail(e.message));
}

function onToggle(event) {
  if (event.target.classList?.contains("ev-form")) ev.formOpen = event.target.open;
}

// initEvidence wires the card and the review page. deps: notify and fail show messages; repaint redraws the Roles view;
// onReview is told when the human-check page opens or closes, so the view can hide what it replaces.
export function initEvidence(deps) {
  notify = deps.notify;
  fail = deps.fail;
  repaint = deps.repaint;
  onReview = deps.onReview;
  const summary = $("roles-summary");
  summary.addEventListener("input", onInput);
  summary.addEventListener("change", onInput);
  summary.addEventListener("submit", onSubmit);
  summary.addEventListener("toggle", onToggle, true);
  const review = $("exam-review");
  review.addEventListener("click", onClick);
  review.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && ev.review) closeReview();
  });
}

// stopEvidence ends the poll when the view is left.
export function stopEvidence() {
  clearTimeout(ev.timer);
}
