// The Exams view: the Exams of the Cookbook with their Exercises, and the "Add exercise" action, the web form of
// `vesta exam add`: an Exercise from a commit, a merged pull request or a task written by hand, verified on this Host
// and saved as the Exam's next version. The data is GET /exams; the action is POST /exams/exercises. The exported helpers
// at the top are pure, for jstest.
import { ApiError, get, post } from "./api.js";
import { esc } from "./format.js";

const $ = (id) => document.getElementById(id);

// ENTRIES are the places an Exercise can start from, as [value, label].
export const ENTRIES = [
  ["commit", "A commit"],
  ["pr", "A merged pull request"],
  ["task", "A task I write"],
];

const KINDS = ["fix", "feature", "refactor", "docs"];

// gradedText says how an Exercise is graded.
export function gradedText(graded) {
  return graded === "tests" ? "Tests" : "Judge";
}

// sourceText says how an Exercise was made; one `vesta exam build` mined has no source.
export function sourceText(source) {
  return { commit: "Commit", pr: "Pull request", scratch: "Written by hand", session: "omp session" }[source] || "Mined";
}

// examSummary is the line under an Exam's name: its version, its hash and what its Exercises are graded by.
export function examSummary(e) {
  const n = e.exercises.length;
  const tests = e.exercises.filter((x) => x.graded === "tests").length;
  return `version ${e.version} · ${e.hash.slice(0, 12)} · ${n} Exercise${n === 1 ? "" : "s"}, ${tests} graded by tests`;
}

// repoOf is the repository to start the form with for Exam name: where its newest Exercise's repo is, else where any
// Exam's is, else "".
export function repoOf(exams, name) {
  const last = (e) => [...(e?.exercises ?? [])].reverse().find((x) => x.path)?.path ?? "";
  return last(exams.find((e) => e.name === name)) || exams.map(last).find(Boolean) || "";
}

// addProblem is why the form's values cannot be sent yet, as {field, text} (field is the control to focus), or null when
// they can. values holds the form's fields: entry, exam, repo, commit, pr, base, task, reference, check.
export function addProblem(v) {
  const filled = (x) => String(x ?? "").trim() !== "";
  const no = (field, text) => ({ field, text });
  if (!filled(v.exam)) return no("exam", "Name the Exam: a new name starts one.");
  if (!/^[a-z0-9_-][a-z0-9._-]*$/.test(v.exam.trim()) || v.exam.trim().length > 64) return no("exam", "An Exam's name uses lowercase letters, digits, - _ and .");
  if (!filled(v.repo)) return no("repo", "Give the repository's path on this Host.");
  if (!v.repo.trim().startsWith("/")) return no("repo", "The repository's path starts with /: it is a folder on this Host.");
  if (v.entry === "commit" && !filled(v.commit)) return no("commit", "Give the commit.");
  if (v.entry === "pr" && !/^\d+$/.test(String(v.pr ?? "").trim().replace(/^#/, ""))) return no("pr", "Give the pull request's number.");
  if (v.entry === "task") {
    if (!filled(v.base)) return no("base", "Give the commit the task starts from.");
    if (!filled(v.task)) return no("task", "Write the task.");
    if (filled(v.check) && !filled(v.reference)) return no("reference", "A check is verified against the commit that does the task: give it, or leave the check out.");
  }
  return null;
}

// addBody is the POST /exams/exercises body for the form's values; fields of another entry are left out.
export function addBody(v) {
  const t = (s) => String(s ?? "").trim();
  const body = { exam: t(v.exam), repo: t(v.repo) };
  if (v.entry === "commit") body.commit = t(v.commit);
  if (v.entry === "pr") body.pr = Number(t(v.pr).replace(/^#/, ""));
  if (v.entry === "task") {
    body.base = t(v.base);
    if (t(v.reference)) body.reference = t(v.reference);
  }
  if (t(v.task)) body.task = v.task.trim();
  if (t(v.check)) body.check = t(v.check);
  if (t(v.build)) body.build = t(v.build);
  if (KINDS.includes(v.kind)) body.kind = v.kind;
  return body;
}

// addedHTML is what an add did, for the form: the Exercise, the new version of the Exam and what was verified.
export function addedHTML(r) {
  const head = r.unchanged
    ? `Exercise <code>${esc(r.id)}</code> is already in ${esc(r.exam)} (version ${r.version}): nothing changed.`
    : `Added Exercise <code>${esc(r.id)}</code> to ${esc(r.exam)}: now version ${r.version} with ${r.exercises} Exercise${r.exercises === 1 ? "" : "s"}. Reports compare only within one version.`;
  const how = r.graded === "tests"
    ? "Graded by tests."
    : `Graded by a judge${r.note ? `: ${esc(r.note)}` : ""}.`;
  const checked = (r.verified || []).map((s) => `<li>${esc(s)}</li>`).join("");
  return `<p>${head}</p><p>${how}</p>${checked ? `<p class="fine">Verified:</p><ul class="verified">${checked}</ul>` : ""}` +
    (r.commit ? `<p class="fine">Committed <code>${esc(String(r.commit).slice(0, 7))}</code> in the Cookbook.</p>` : "");
}

function exerciseRowHTML(x) {
  const held = x.heldout ? ` <span class="tag q" title="Kept out of any prompt tuning">held out</span>` : "";
  return `<tr><td class="strong" data-label="Exercise"><span class="mono">${esc(x.id)}</span></td>` +
    `<td class="wrap" data-label="Task"><span class="clip-2" title="${esc(x.title)}">${esc(x.title)}</span></td>` +
    `<td class="wrap" data-label="Kind"><span class="tag">${esc(x.kind)}</span></td>` +
    `<td class="wrap" data-label="Graded by"><span class="tag${x.graded === "tests" ? "" : " q"}">${gradedText(x.graded)}</span>${held}</td>` +
    `<td class="wrap" data-label="Source">${esc(sourceText(x.source))}</td>` +
    `<td class="wrap" data-label="Repo"><span class="mono">${esc(x.repo)}</span></td></tr>`;
}

// examHTML is one Exam: its name, its version and a table of its Exercises. withAdd gives it an Add exercise button of
// its own, for a page with several Exams (one Exam has the page's).
export function examHTML(e, withAdd = false) {
  const rows = e.exercises.map(exerciseRowHTML).join("");
  const id = `exam-${e.name.replace(/[^a-z0-9_-]/g, "-")}-h`;
  return `<section class="exam" aria-labelledby="${esc(id)}" data-exam="${esc(e.name)}">` +
    `<div class="exam-head"><div class="exam-names"><h3 id="${esc(id)}" class="mono">${esc(e.name)}</h3><span class="fine num">${esc(examSummary(e))}</span></div>` +
    `${withAdd ? `<button class="btn sm" type="button" data-add="${esc(e.name)}" aria-label="Add exercise to ${esc(e.name)}">Add exercise</button>` : ""}</div>` +
    `<div class="exams-wrap"><div class="table-wrap" role="region" tabindex="0" aria-label="Exercises of ${esc(e.name)}"><table class="exam-table"><thead><tr>` +
    `<th scope="col">Exercise</th><th scope="col">Task</th><th scope="col">Kind</th><th scope="col">Graded by</th><th scope="col">Source</th><th scope="col">Repo</th>` +
    `</tr></thead><tbody>${rows}</tbody></table></div></div></section>`;
}

function fieldHTML(id, label, input, { hint = "", wide = false, entry = "" } = {}) {
  return `<div class="pfield${wide ? " wide" : ""}"${entry ? ` data-for="${entry}" hidden` : ""}><label class="pfield-k" for="${id}">${label}</label>${input}` +
    `${hint ? `<p class="pdef">${hint}</p>` : ""}</div>`;
}

function textBox(id, value = "", placeholder = "", mono = true) {
  return `<div class="pbox"><input type="text" id="${id}" class="pinput${mono ? " mono" : ""}" value="${esc(value)}" placeholder="${esc(placeholder)}" autocomplete="off" spellcheck="false"></div>`;
}

// formHTML is the "Add exercise" form for the Exams that exist; exam is the name it starts with.
export function formHTML(exams, exam, entry) {
  const names = exams.map((e) => `<option value="${esc(e.name)}"></option>`).join("");
  const entries = ENTRIES.map(([value, label]) =>
    `<label class="pradio"><input type="radio" name="exam-entry" value="${value}"${value === entry ? " checked" : ""}> ${esc(label)}</label>`).join("");
  const kinds = [`<option value="">guess from the task</option>`, ...KINDS.map((k) => `<option value="${k}">${k}</option>`)].join("");
  return `<section class="card panel exam-add" id="exam-add" aria-labelledby="exam-add-h">` +
    `<div class="panel-head"><h2 id="exam-add-h" tabindex="-1">Add exercise</h2><button class="link-btn" type="button" data-add-close>Close</button></div>` +
    `<form id="exam-add-form" novalidate>` +
    `<fieldset class="pset"><legend>Start from</legend><div class="pradios">${entries}</div></fieldset>` +
    `<div class="pfields">` +
    fieldHTML("ex-exam", "Exam", `<div class="pbox"><input type="text" id="ex-exam" class="pinput mono" list="ex-exams" value="${esc(exam)}" placeholder="main" autocomplete="off" spellcheck="false"><datalist id="ex-exams">${names}</datalist></div>`,
      { hint: "A name that exists makes its next version; a new one starts an Exam." }) +
    fieldHTML("ex-commit", "Commit", textBox("ex-commit", "", "a1b2c3d or a branch name"), { entry: "commit" }) +
    fieldHTML("ex-pr", "Pull request", textBox("ex-pr", "", "42"), { entry: "pr" }) +
    fieldHTML("ex-base", "Starts from commit", textBox("ex-base", "", "a1b2c3d"), { entry: "task" }) +
    fieldHTML("ex-reference", "Commit that does it (optional)", textBox("ex-reference", "", "a1b2c3d"),
      { entry: "task", hint: "Its diff is the reference; a check must pass at it." }) +
    fieldHTML("ex-repo", "Repository", textBox("ex-repo", repoOf(exams, exam), "/home/you/src/project"), { wide: true, hint: "A git folder on this Host." }) +
    `<div class="pfield wide"><label class="pfield-k" for="ex-task"><span id="ex-task-l">Instructions</span></label>` +
    `<textarea id="ex-task" class="ptext" rows="3"></textarea></div>` +
    fieldHTML("ex-check", "Check command (optional)", textBox("ex-check", "", "go test ./internal/foo"),
      { wide: true, hint: "Must fail at the start and pass at the reference; if not, a judge grades it." }) +
    `</div>` +
    `<details class="pmore"><summary>More options</summary><div class="pfields">` +
    fieldHTML("ex-build", "Build command", textBox("ex-build", "", "go build ./..."), { hint: "Must pass at the start. A Go module's default is go build ./..." }) +
    fieldHTML("ex-kind", "Kind", `<div class="pbox"><select id="ex-kind" class="pinput">${kinds}</select></div>`) +
    `</div></details>` +
    `<p class="pfield-err" id="exam-add-err" role="alert" hidden></p>` +
    `<div class="pform-acts"><button class="btn primary" type="submit" id="exam-add-go">Add and verify</button></div>` +
    `<p class="fine" id="exam-add-wait" role="status" hidden>Verifying in a copy of the repository: building, then running the check at both commits. This can take a few minutes.</p>` +
    `<div class="exam-added" id="exam-added" role="status" tabindex="-1" hidden></div>` +
    `</form></section>`;
}

// ---- the view ----

const view = {
  visible: false,
  exams: null, // GET /exams, or {error}
  seq: 0, // bumped on every load; older replies are dropped
  form: null, // {exam, entry} while the form is open
  busy: false,
  added: null, // what the last add answered, shown in the form
};
let notify = () => {};
let fail = () => {};

async function refresh() {
  const seq = ++view.seq;
  let exams;
  try {
    exams = { data: await get("/exams") };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) throw err;
    exams = { error: err.message };
  }
  if (seq !== view.seq) return;
  view.exams = exams;
  render();
}

function noticeHTML(text, bad) {
  return `<p class="pnotice${bad ? " bad" : ""}" role="status">${esc(text)}</p>`;
}

// render draws the Exams and, under them, the form when it is open. The form keeps its DOM (so a typed value survives a
// refresh) unless it was not drawn yet or its Exam list changed.
function render() {
  const el = $("exams-body");
  if (!view.exams) {
    el.innerHTML = `<p class="empty"><span class="empty-p">Loading…</span></p>`;
    return;
  }
  if (view.exams.error) {
    el.innerHTML = `<section class="card panel" aria-labelledby="exams-h"><div class="panel-head"><h2 id="exams-h" tabindex="-1">Exams</h2></div>${noticeHTML(`Could not load Exams: ${view.exams.error}`, true)}</section>`;
    return;
  }
  const { exams, errors } = view.exams.data;
  const notes = (errors || []).map((e) => noticeHTML(e, true)).join("");
  const head = (button) => `<div class="panel-head"><h2 id="exams-h" tabindex="-1">Exams</h2>${button}</div>`;
  // With no Exam the page's title already says Exams, so the panel opens on the first-run state with its own heading.
  const list = exams.length
    ? head(`<button class="btn sm" type="button" data-add="">Add exercise</button>`) + exams.map((e) => examHTML(e, exams.length > 1)).join("")
    : `<div class="empty lead"><h2 class="empty-h" id="exams-h" tabindex="-1">No Exam yet</h2><span class="empty-p">An Exam is a fixed set of Exercises: tasks a model is asked to do in your code. ` +
      `Build one from your merged history with <code>vesta exam build</code>, or add your own Exercise.</span>` +
      `<div class="empty-acts"><button class="btn primary" type="button" data-add="">Add exercise</button></div></div>`;
  const draft = $("exam-add-form") ? readForm() : null;
  el.innerHTML = notes + `<section class="card panel" aria-labelledby="exams-h">${list}</section><div id="exam-form"></div>`;
  if (view.form) {
    $("exam-form").innerHTML = formHTML(exams, view.form.exam, view.form.entry);
    if (draft) writeForm(draft);
    showEntry(view.form.entry);
    paintAdded();
  }
}

// readForm reads the form's values.
function readForm() {
  const v = (id) => $(id)?.value ?? "";
  return { entry: document.querySelector('input[name="exam-entry"]:checked')?.value ?? "commit", exam: v("ex-exam"), repo: v("ex-repo"),
    commit: v("ex-commit"), pr: v("ex-pr"), base: v("ex-base"), reference: v("ex-reference"), task: v("ex-task"), check: v("ex-check"),
    build: v("ex-build"), kind: v("ex-kind") };
}

function writeForm(d) {
  for (const [id, value] of Object.entries({ "ex-exam": d.exam, "ex-repo": d.repo, "ex-commit": d.commit, "ex-pr": d.pr, "ex-base": d.base,
    "ex-reference": d.reference, "ex-task": d.task, "ex-check": d.check, "ex-build": d.build, "ex-kind": d.kind })) {
    if ($(id)) $(id).value = value;
  }
}

// showEntry shows the fields of one entry point.
function showEntry(entry) {
  for (const f of $("exam-add-form").querySelectorAll("[data-for]")) f.hidden = f.dataset.for !== entry;
  $("ex-task-l").textContent = entry === "task" ? "Task" : "Instructions (optional)";
  $("ex-task").placeholder = entry === "task" ? "What the model is to do, as you would tell a colleague" : "Leave empty to use the commit message or the pull request's text";
}

function paintAdded() {
  const box = $("exam-added");
  if (!box) return;
  box.hidden = !view.added;
  box.innerHTML = view.added ? addedHTML(view.added) : "";
}

function openForm(exam) {
  $("exam-form")?.replaceChildren(); // a form already open starts again, not from what was typed in it
  const exams = view.exams?.data?.exams ?? [];
  view.form = { exam: exam || exams[0]?.name || "main", entry: "commit" };
  view.added = null;
  render();
  $("exam-add-h")?.focus();
  $("exam-add")?.scrollIntoView({ block: "nearest" });
}

function closeForm() {
  view.form = null;
  view.added = null;
  render();
}

function problem(text) {
  const el = $("exam-add-err");
  el.textContent = text;
  el.hidden = !text;
}

async function submit() {
  if (view.busy) return;
  const values = readForm();
  const why = addProblem(values);
  problem(why?.text ?? "");
  if (why) {
    $({ exam: "ex-exam", repo: "ex-repo", commit: "ex-commit", pr: "ex-pr", base: "ex-base", reference: "ex-reference", task: "ex-task" }[why.field]).focus();
    return;
  }
  view.busy = true;
  view.added = null;
  paintAdded();
  $("exam-add-go").disabled = true;
  $("exam-add-go").textContent = "Verifying…";
  $("exam-add-wait").hidden = false;
  let reply;
  try {
    reply = await post("/exams/exercises", addBody(values));
  } catch (err) {
    view.busy = false;
    if (!$("exam-add-form")) return;
    $("exam-add-go").disabled = false;
    $("exam-add-go").textContent = "Add and verify";
    $("exam-add-wait").hidden = true;
    problem(err.message);
    fail(`Could not add the Exercise: ${err.message}`);
    return;
  }
  view.busy = false;
  view.added = reply;
  notify(reply.unchanged ? "Already in the Exam" : `Added to ${reply.exam}, version ${reply.version}`);
  // The next Exercise starts empty, in the same Exam.
  view.form = { exam: reply.exam, entry: values.entry };
  await refresh();
  if ($("exam-add-form")) {
    for (const id of ["ex-commit", "ex-pr", "ex-base", "ex-reference", "ex-task"]) $(id).value = "";
    $("exam-added").focus();
  }
}

function onClick(event) {
  const add = event.target.closest("button[data-add]");
  if (add) openForm(add.dataset.add);
  else if (event.target.closest("[data-add-close]")) closeForm();
}

function onChange(event) {
  if (event.target.name === "exam-entry") {
    view.form.entry = event.target.value;
    showEntry(event.target.value);
    problem("");
  }
}

// initExams wires the view. deps.notify and deps.fail show messages.
export function initExams(deps) {
  notify = deps.notify;
  fail = deps.fail;
  $("exams-body").addEventListener("click", onClick);
  $("exams-body").addEventListener("change", onChange);
  $("exams-body").addEventListener("submit", (event) => {
    event.preventDefault();
    submit().catch((e) => fail(e.message));
  });
}

// showExams loads and draws the view.
export async function showExams() {
  view.visible = true;
  render();
  await refresh();
}

export function hideExams() {
  view.visible = false;
}

// setExamsHost drops everything loaded for the Host before, so a switch never shows one Host's Exams as another's.
export function setExamsHost() {
  view.seq++;
  view.exams = null;
  view.form = null;
  view.added = null;
  view.busy = false;
  render();
}
