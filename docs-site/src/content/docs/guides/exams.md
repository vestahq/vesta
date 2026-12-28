---
title: "Exams"
description: "Fixed sets of Exercises a candidate model sits through a Role's Harness: the Probe, Attempts, grading, reports and Bars."
sidebar:
  order: 8
editUrl: false
---
An Exam is a fixed set of Exercises that a candidate model sits through a Role's Harness. It is the main evidence for a
model joining a Role's Pool: a Probe, then Exercises built from your merged commits or added by hand, each run as three
Attempts and graded by the Exercise's tests or by a judge. Unlike an [Audition](/docs/guides/auditions/), it judges
whole tasks, not single steps.

**Status.** All of it described on this page exists: the Probe, the builder of Exercises, adding your own, the Attempt
runner, the grader, saved reports with their status in `vesta roles` and `vesta pools` against the Role's Bar,
`vesta exam calibrate` and `vesta exam propose` online, and the web UI's run. What an Exam does not do is edit a Pool: it
advises and warns, and Pool membership stays a hand edit.

## Build an Exam

`vesta exam build --repo PATH [--repo PATH...] [--name main] [--since 90d] [--n 20]
[--build CMD] [--test CMD] [--timeout 600] [--replace]` reads the first-parent history of each repo (a merge commit or a
squash commit is one merge; the PR's title and body come from `gh` when it answers, else the commit message) and keeps
merges that touch 1 to 8 files and under 300 lines, state a goal in 40 or more characters, and are not a revert, bump,
release, bot change, format-only change, lockfile, vendored or generated file. Each one is verified in a throwaway
clone: the parent must build (`--build`, default `go build ./...` for a Go module), and when the merge added or changed
tests the check (`--test`, default `go test` of their packages for a Go module) must **fail at the parent with those tests
applied and pass at the merge**; otherwise the Exercise is judge-graded and marked so. Exercises are spread over repos and
kinds (fix, feature, refactor, docs), half are marked held out, and the instructions have the PR's own links, mentions and
trailers stripped. The reference diff stays in the Exercise file, so the Cookbook stays private.

The Exam is written to the Cookbook as `vesta/exams/<name>/exam.json` and `exercises/<id>.json` and committed when the
Cookbook is a git repository. `exam.json` holds a content hash of every Exercise file: building the same set again leaves
it as is, another set is refused (`--replace` makes the next version, since reports compare only within one), and an
edited Exercise file fails `vesta exam ls`, which lists the Exams (`vesta exam ls NAME` lists the Exercises of one).

## The Probe

`vesta exam probe --candidate MODEL [--client exam] [--url URL] [--timeout 120]` is the one-minute check that gates an Exam.
It asks the model, through this Host's endpoint and as the Client `exam` (make it once with `vesta clients add exam
--harness other`, so telemetry marks the calls), 20 scripted single turns with a list of eight tools: 16 are due a tool
call and 4 are due plain text, one of them after a tool result. A turn is right when the model calls the tool that is due
with arguments that fit its schema and say what was asked, or answers in text where text is due, and stops. It is a
**silent stop** when the turn ends with neither text nor a call. The Probe passes with at least 90 % right turns and no
silent stop; a call written as text, arguments that are not a JSON string of an object, a reply cut at the token limit
and an engine error each count as a wrong turn. It stops asking once the floor is out of reach (a third wrong turn, or the
first silent stop), prints each turn and exits 1 on a failure: a broken chat template or tool parser shows up here
before any GPU hours go to Exercises. `MODEL` is an alias or Pool the endpoint serves; a refused request (an unknown model,
a held card, a bad key) is an error, not a failed Probe.

## Attempts

`vesta exam attempt --candidate MODEL [--exam main] [--exercise ID...] [--attempts 3] [--mode both] [--wall 1200] [--turns 60]
[--network] [--client exam] [--url URL] [--omp omp]` runs the Attempts of an Exam's Exercises, one at a time, through one
Harness for every model: `omp -p` with its tools, pointed at this Host's endpoint as the Client `exam`, the model forced to
`MODEL`. Each Attempt gets a new directory with a shallow clone of the Exercise's parent commit (no later history, no
remote, so no reference diff), a `HOME`, `TMPDIR` and omp agent directory of its own and an environment that passes on
only `PATH` and what Go needs, and on Linux it runs in a jail that shows it nothing of yours (see
[Isolation](#isolation)); the directory and any process the Harness left are removed when the Attempt ends. A wall-time cap
(`--wall`, 20 minutes) and a turn cap (`--turns`, 60) end it, and Ctrl-C cancels the run. Unless `--network` is given, the
Harness's proxy variables point at a closed port and only the endpoint is exempt, so a tool that honors them cannot
reach anything else (a process that ignores proxies is not stopped: the jail is about files, not the network). `--mode`
is `strict` (omp's own tool-call parser sees the model's reply as is), `forgiving` (a loopback proxy first repairs a
call's arguments given as an object, in a code fence, with a trailing comma or encoded twice, and a tool name in the
wrong case, and counts the calls it changed) or `both`, the default, which runs every Exercise in each; the gap between
them says whether a model is poor or only badly parsed. Each Attempt prints how it ended (`done`, `wall`, `turns`,
`cancelled` or `error`), its turns, tool calls and failed ones, silent stops and files changed; `--json` also carries
the diff it left, output tokens, cost and the Harness version for grading. It does not grade.

### Isolation

A candidate that could read your files could solve an Exercise by reading its fix in your clone of the repo, or in the
Cookbook, which holds every reference diff. So on Linux the Harness, the Exercise's setup and the check that grades the
Attempt run under [bubblewrap](https://github.com/containers/bubblewrap) (`bwrap`): the filesystem is read-only, your
home directory, `/tmp`, `/var/tmp`, `/run` (your runtime directory, the Docker socket), Vesta's own directories and the
Exercise's repo are empty, and the processes get their own PIDs and `/proc`. What they need to run comes back
read-only: each directory on `PATH` that was hidden (with its prefix, so `~/.cargo` or a node install keeps its
libraries), the programs linked from there, omp itself, `GOROOT`, `GOPATH` and the Go module cache; the Attempt's
directory and the Go build cache are the only places it can write. A toolchain you reach some other way (a shell
function, an `nvm` hook) is not there.

Without a working `bwrap`, `vesta exam attempt`, `vesta exam grade` and the web UI's run refuse, saying why. Install it
with your package manager (`apt install bubblewrap`, `dnf install bubblewrap`, `pacman -S bubblewrap`). On Ubuntu 23.10
and later, AppArmor stops unprivileged programs from making the user namespace `bwrap` needs ("setting up uid map:
Permission denied"); give `bwrap` a profile that allows it:

```sh
sudo tee /etc/apparmor.d/bwrap >/dev/null <<'EOF'
abi <abi/4.0>,
include <tunables/global>
profile bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
  include if exists <local/bwrap>
}
EOF
sudo apparmor_parser -r /etc/apparmor.d/bwrap
```

That lets any program use `bwrap` to make a user namespace, which is what the restriction was keeping from them; the
other way, `sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0`, lifts it for every program.

On a Mac there is no jail yet: the Attempts and checks can read whatever you can, so keep that in mind before trusting a
report built there.

An Exercise names its repo twice: `repo.path`, where it was built, and `repo.url`, its origin. An Attempt uses the path
when it is a repository on this Host that holds the Exercise's commit; otherwise it fetches that commit from the url into
`~/.local/share/vesta/exam-repos/cache/` once and keeps it there, so an Exam built on one Host runs on another, and
survives the repo moving. A repo with no origin makes an Exam that runs only where it was built.

## Grading

`vesta exam grade [--exam main] [--attempts FILE] [--judge MODEL] [--confirm-quota] [--force] [--check-timeout 600]
[--judge-timeout 600] [--seed N]` grades what `vesta exam attempt --json` wrote (`FILE`, or standard input). An Exercise with
a check is graded by running it: a shallow clone of the Exercise's parent commit (a new directory, the Harness's environment
with the network denied), the Attempt's diff applied except for the files the merge's tests own (the Attempt's own version of
a test file is dropped, so a test it wrote earns nothing), those test files from the merge, then the check; it passes or it
does not, a diff that no longer applies or a check over `--check-timeout` fails. An Exercise without one is graded by a
**judge**, a model of another family and another Provider than the candidate (`--judge`; a judge sharing a family word or a
Provider with any candidate is refused before anything runs), given the instructions, the reference diff and the
candidate's diff; it answers `accept`, `partial` or `fail` with a one-sentence reason as JSON. An invalid answer is asked
for once more, then the Attempt is **ungraded**: it counts as failed and is listed. An accept solves the Attempt, a partial
counts half, and an Attempt that changed nothing fails without asking the judge. When a check fails and a judge is given it
is asked too, a second opinion that catches a bad test: the check still decides, but a judge's accept on a failed check is a
**disagreement**. The output ends with the **human-check list**, the only Attempts a person needs to look at: every
disagreement, every ungraded Attempt and 3 judge-graded ones picked at random (`--seed` repeats the pick; the output names
the seed). The judge runs through `omp -p` with omp's own logins and no tools. A judge that is a Plan model spends that
Plan's quota, so it needs `--confirm-quota` and stops, as an Audition does, when the Plan is ahead of Pace (`--force`).
`--json` carries every grade, the list and the judge's cost.

## Reports

`vesta exam report --role ROLE --candidate MODEL --attempts FILE --grades FILE [--exam main] [--probe FILE]
[--reference MODEL] [--harness VERSION] [--remote] [--save]` makes the Exam report from the files `exam attempt --json`,
`exam grade --json` and `exam probe --json` wrote: per Harness mode the completion rate (a judge's partial counts half and
is shown apart), `pass@1` (Attempts that solved fully), `pass^3` (the chance all three Attempts at an Exercise solve it, over the Exercises with three: consistency), the
share of Attempts that changed a file that is neither a test nor one the reference changes (out of scope), tool-call accuracy and tool errors per Attempt, silent-stop rate, median wall time (also of the solved Attempts), turns and output
tokens, and the cost per solved task, which counts every Attempt, failed ones included (infinite when nothing was solved).
Two figures, never added: the quota/API-equivalent $ (a Provider model's recorded cost; 0 for a local one, whose quota saved
is priced at `--reference` from the learned prices, as a lower bound) and, for a local model, the GPU-seconds its Deployment
served the Attempts (they run one at a time) per solved task. `--save` commits it to the Cookbook as
`vesta/exams/<exam>/reports/<role>/<model>.json`, with the Exam's hash and a digest of the candidate's recipe and launch
pin. `vesta exam reports [EXAM]` lists the saved ones; a report is `stale` when the Exam's Exercises changed or the
candidate's launch did (a new quant or engine bump).

## Bars: what a Pool member must show

`vesta/exams/<name>/bars.json` names the Roles an Exam is the evidence for and the bar each must clear. An Exam covers a
Role when its `bars.json` lists it or it holds a saved report for it; the first Exam (by name) that does is the Role's.

```json
{"roles": {"default": {"completion": 0.85, "silent_stops": 0.05}, "task": {}}}
```

A candidate passes when its Probe passed (at least 90 % of calls right, no silent stop in 20), its silent-stop rate is at
most `silent_stops` (default 0.05) and its completion rate is at least `completion` (default 0.85) of the reference's, the
model the Role uses now (the Pool's first member when the Harness sets none), from a fresh saved report of that Exam; the
numbers are the strict Harness mode's. Cost per solved task never excludes a model; it orders those that passed. A member
is `passed`, `failed` (the reasons are listed, and a model that fails strict and passes forgiving mode is called out: a
Dialect or chat template fix would admit it), `missing` (no saved report, or none of the reference to compare with),
`stale` (the Exam's Exercises or the candidate's launch changed since) or the `reference`. `vesta roles` and `vesta pools`
(and `--json`: `exam` on a Role, `exams` on a Pool member) show each status with its reason, and an advice line such as
`inkling solves 71 % against the reference anthropic/opus's 78 %, no quota, 31 GPU-seconds per solved task: add as last
member of pool default` for a candidate with a saved report outside the Pool, or `list inkling ahead of anthropic/opus`
when the cheapest member that passed is not first. They advise and warn only; they never edit `pools.json`.

## Write your own Exercises

`vesta exam build` finds Exercises in your history. You know better what "good" means for your code, so you can add
Exercises by hand, from a commit you point at, from a task you write, or from an omp session. Each goes through the
builder's own verification and is saved in the Exam as its next version.

`vesta exam add EXAM` takes exactly one entry
point (`--repo PATH` is the repository, the current directory by default):

- **A commit or a merged pull request**: `vesta exam add main --commit SHA` (or `--pr 42`, found with `gh`). The commit's
  parent is the start, its message (or the PR's title and body, with the links to its own diff taken out) the
  instructions, its diff without the test files the reference. The size, goal and kind filters of `build` do not apply:
  you chose it. `--task TEXT` replaces the instructions.
- **A task you write**: `vesta exam add main --base SHA --task 'Make the export skip empty rows'`, for work not done yet or
  not code. `--reference SHA` names the commit that does it (its diff is the reference, and a check must pass at it).
- **An omp session**: `vesta exam add main --session ID` (a unique part of the id, or the path of the session file) takes
  the session's first message as the task, the commit before the session started as the start and the last commit made
  while it ran as the reference, your own fix. `--base`, `--reference` and `--task` replace any of them; `--repo` replaces
  the directory the session ran in.

`--check COMMAND` is how an Exercise is graded by tests: with it, the check must **fail at the start (with the reference's
test files applied) and pass at the reference**, so it needs a reference commit; `{files}` stands for the reference's
test files. `--build COMMAND` must pass at the start (`go build ./...` for a Go module by default). `--setup COMMAND` runs in
each fresh clone before an Attempt and before its check, with the network off, and after each checkout of the verification:
a repo whose dependencies git does not hold (a `node_modules`) needs it, or the model could not run the tests. When the check does
not hold, or there is none and the reference changed no test, a judge grades the Exercise and the command says so and
why. It prints what it verified. `--kind fix|feature|refactor|docs` replaces the guessed kind.

Adding makes a new version of the Exam (a new hash) with the Exercise in it; adding the same Exercise again changes
nothing, and another Exercise under the same id is refused. Reports compare only within one version of an Exam: a saved Exam report records the Exam's hash, so one made before an Exercise was added reads as "older Exam version"
instead of becoming invalid. `vesta exam rm EXAM ID...` takes Exercises out the same
way (an Exam keeps at least one) and `vesta exam ls EXAM` lists them. Both commit to the Cookbook like `build` does.

The web UI's Exams view lists the Exams of the Host's Cookbook, each with its Exercises, and its **Add exercise** action
is the same for the first two entry points: pick a commit, a pull request or a task you write, give the repository's path on
the Host (it starts at the one the Exam's Exercises came from), and press Add and verify. It runs the build and the check
in a copy of the repository on the Host, which can take a few minutes, then shows what was verified and the Exam's new
version. The check and build commands run on the Host as the user running `vesta serve`, like the ones you type
at the CLI, so a browser paired with the Host can run commands there through this form.

<figure class="vesta-shot"><a href="/docs/shots/exams.png"><img class="shot" src="/docs/shots/exams.png" width="1084" height="1152" alt="The Exams view: the Exam main with its Exercises, how each is graded and where it came from, and the Add exercise form after adding a commit with a check: version 3, graded by tests, what was verified" loading="lazy" decoding="async"></a></figure>


## Online signals close the loop


An Exam predicts; the Steps Harnesses report say whether the prediction held. `vesta exam calibrate [--exam main]
[--since 7d] [--pass 0.5] [--min-steps 20] [--kept 0.6]` sets each saved report beside what you did with its
candidate as that report's Role: of the Steps the candidate was chosen for, the share you kept (not overridden, not
cancelled, not retried; [Was Vesta's choice right?](/docs/guides/pools/#was-vestas-choice-right)). A report passes the Role's bar in
`bars.json` when the report of the model it was measured against is saved too; else it passes when its Probe passed and
its better Harness mode completed at least `--pass` of the Attempts. A passed report whose member got at least
`--min-steps` Steps and had fewer than `--kept` of them kept is `contested`: `exam passed, online poor`, with the
Exercises it did not solve every time to look at first and the commands that re-run the Exam. It is never an automatic
Pool edit, and a failed Exam still only warns. Other statuses: `confirmed`, `unconfirmed` (too few Steps), `failed`,
`stale`.

`vesta exam propose [--exam main] [--since 7d]` lists the omp sessions that struggled (an override, a cancel, a retry or an
error) in a repo of the Exam, so the Exam follows what went wrong: the extension reports each call's session id and
directory with its Step. A session is `ready` when its file is on this Host, a commit from before it started exists and
you made a fix commit while it ran, and then prints the `vesta exam add --session` command that makes its
Exercise from the session's task, that start commit and that fix; otherwise it says what is missing. Nothing is added
until you run it.

## Run an Exam from the web UI

The Roles view's **Evidence** card shows, per Role, a row for each candidate with a saved Exam report: the Probe's result,
the completion rate, silent-stop rate, median time and cost per solved task of each Harness mode (a local model's cost is
GPU-seconds, a Provider model's API-equivalent $, never added), and a status: `fresh`, `stale` (the Exam's Exercises or the
candidate's launch changed since) or `probe failed`. A failed or stale Exam only shows; nothing refuses a Pool member.
The Audition's tallies sit under it, collapsed, as "Pairwise (optional)".

<figure class="vesta-shot"><a href="/docs/shots/evidence.png"><img class="shot" src="/docs/shots/evidence.png" width="1084" height="1080" alt="The Roles view's Evidence card: a finished run with its Attempts, and the candidates of the Role task with their Probe, completion, silent stops, median time and cost per solved task in each Harness mode, and their status" loading="lazy" decoding="async"></a></figure>

**Run an Exam** on the card does what `vesta exam probe`, `attempt`, `grade` and `report` do in a row: pick the Role, the
Exam, the candidate (an Alias or Pool this Host serves), a judge of another family (needed while any Exercise has no check),
the Attempts per Exercise and the Harness mode. One run goes at a time, because the Attempts hold the card; it needs the
Client `exam` (`vesta clients add exam --harness other`). The card shows the Probe's turns, then the Exercise and Attempt
it is on, with each Attempt's graded result as it ends (solved, partial, failed), and a Cancel that stops the Attempt on
screen and deletes its checkout. A candidate that fails the Probe ends there, with no Exercise run. A judge or a candidate
that spends a Plan's quota is refused until the box saying so is ticked, as `--confirm-quota` does on the CLI. A finished
run is kept in memory (the last eight, until a restart): **Save to Cookbook** commits its report like `vesta exam report
--save`, and **Human check** opens the list of Attempts a person should look at (the check and the judge disagree, an
invalid judge answer, and three random judge-graded ones) with the task, how each was graded, the candidate's diff and the
reference side by side.
