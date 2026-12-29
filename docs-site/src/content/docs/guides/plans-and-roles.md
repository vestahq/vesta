---
title: "Plans and Roles"
description: "Cloud Plans and their Pace, and the Roles Harnesses ask for, which Vesta recommends a model for."
sidebar:
  order: 6
editUrl: false
---
## Plans

A Plan is how a cloud Provider is paid for ([ADR 0013](/docs/adr/0013-pools-choose-subscription-models-harnesses-call-them/)). The Cookbook declares them in
`vesta/plans.json`, keys never included:

```json
{
  "max": {"provider": "anthropic", "kind": "subscription", "models": ["claude-opus-5-5", "claude-sonnet-5-5"],
          "quota": {"limit": "anthropic:7d", "days": 7}, "ceiling": {"limit": "anthropic:5h"}}
}
```

`kind` is `subscription`, `coding-plan` or `pay-per-token` (which takes no windows); `provider` and each `limit` are
omp's names for them. Vesta never asks a Provider: it reads the newest readings omp keeps in
`~/.omp/agent/agent.db` (table `usage_history`, opened read-only), so a Host without omp has none, and takes for
each window the freshest reading of any Host of the Fleet.

`vesta plans` shows each Plan's quota window (used, share of the window passed, Pace in points, the reset, which Host
read it and when) and its ceiling, and what that does to its models, read-only for now. The thresholds are the
[Pace settings](/docs/reference/settings/#pace-pacejson), at their defaults here:

- the ceiling is at 95 % or omp says it is exhausted: its models are out until it resets;
- the quota window is used up (used 1, or omp says it is exhausted): its models are out until it resets, however
  close the reset is and whatever the Pace says;
- ahead of Pace by more than 10 points: its models give way;
- behind by more than 10 points and with a Surplus: its models go first and Roles may move up to stronger ones, since
  the Surplus, what would be left at the reset at the rate used so far minus a 10 % reserve for the main session
  (released in the last 24 h), is lost; behind with no Surplus (only with a `margin` under the reserve) moves nothing;
- otherwise, or when the reading is older than 10 minutes or from before the window renewed, nothing moves.

`--json` prints the reply of `GET /plans?fleet=1`, which also lists the readings, the Hosts whose omp database could
not be read and the peers that did not answer. `vesta cookbook check` validates `plans.json`.

## Roles

`vesta/roles.json` names the Roles the Cookbook claims, per Harness, and the Pool each points at:
`{"omp": {"default": "default", "plan": "plan"}, "claude-code": {"opus": "plan", "sonnet": "default"}}`. Vesta reads
the Roles of omp (`modelRoles` in its `config.yml`), Claude Code (`ANTHROPIC_DEFAULT_OPUS_MODEL`, `_SONNET_`,
`_HAIKU_` in `settings.json`) and Codex (`model` in `config.toml`); each Plan lists the Harnesses that hold it
(`"harnesses": ["omp", "claude-code"]`).

`vesta roles` shows, per Harness on this Host, each claimed Role's model now and the one its Pool recommends: the first
member, in order, that is a Fleet model or that the Harness holds the Plan of, whose Plan's ceiling is not full and is
not ahead of Pace, with a Surplus if the member asks for one, and outside the reserve unless the Pool may spend it. A
Pool that may spend the reserve (`"reserve": true`) keeps a Plan's members while all but the reserve is used, ahead of
Pace or not, until a window is full or exhausted. A Plan with no fresh reading keeps its members, so nothing moves. It shows the members dropped on the way and why, and
changes no Harness config: apply a recommendation by hand.

On a Host with omp, `vesta roles` and `vesta cookbook check` also print warnings (`vesta roles --json` has `warnings`; `vesta cookbook check` has them as `warn` findings of check `omp`), never errors:
a Plan omp holds whose Provider or model is not in omp's model cache (`~/.omp/agent/models.db`), so omp's extension
cannot resolve it; a quota or ceiling limit with no reading in omp's `usage_history`, so `vesta plans` shows none, or whose newest
reading is older than its window (the quota's days; for a ceiling the hours or days its limit id ends in, as in
`anthropic:5h`), so omp has stopped polling it; and a
member of a Role's Pool with no evidence for it (membership is approval): for a Role an [Exam](/docs/guides/exams/) covers, a member
whose saved Exam report is missing, stale or below the Role's bar (`exam failed`, `exam missing`, `exam stale`, with the
reason; see [Bars](/docs/guides/exams/#bars-what-a-pool-member-must-show)); for the `default` and `task` Roles no Exam covers, a member with no saved Audition for that Role in the
Cookbook, or one that has gone stale. The model the Role uses now (else the Pool's first member) is the reference and
needs none. A failed Exam only warns: Pool membership stays a hand edit and `vesta pools` never refuses a member. The
files are read-only, and a Host without omp gets no warnings.

omp applies its claimed Roles by itself. `vesta clients sync` writes `extensions/vesta.ts` in omp's agent directory
(`vesta clients check` says when it differs from this `vesta`); omp loads it in every session:

- The main session asks for its `default` Role when it starts and after a compaction, and before each prompt while its
  context is under 64k tokens; a long session keeps its model, since a switch re-writes its whole context into the
  new model's cache. A subagent spawned for a claimed Role (`task`) is spawned on the chosen model, with omp's own
  models behind it as its fallbacks, and the task list shows why.
- A model you picked (`--model`, `/model`, even `/model` back to the config's model) stays for the rest of the session.
  Vesta records its choice in the session, so a resumed session on that model is still managed.
- `/vesta off` turns the selection off for the omp process: no choice for the main session or subagents, the model stays
  as it is and the status line says `Vesta: off`; calls are still reported. `/vesta on` turns it on and applies the
  Choice at once, even over a model you picked; `/vesta` alone toggles and `/vesta status` says which. It is not
  remembered: a new omp process starts with the selection on.
- omp sets the model for that session only, with its own logins; its `config.yml` is never changed, and it is what omp
  uses when Vesta does not answer within 300 ms (then Vesta is not asked again for 30 s, though calls are still
  reported). The status line names the model while Vesta acts, and omp says once, with the reason, when the model
  changes. A key Vesta refuses (after a rotation) is read from the file again.
- Each call omp makes to a cloud Provider is reported, never its content, and recorded as a Request record with API
  `provider`, under the Pool member it came from; `vesta pools` shows the calls, tokens and time of each Provider
  member, summed over the Fleet. Every call (a Vesta model's too) is also reported as a Step for its Role, and one on a
  model you picked or with Vesta off names the Choice it displaced as an override (see
  [Was Vesta's choice right?](/docs/guides/pools/#was-vestas-choice-right)).

The extension uses three endpoint routes with omp's Client key: `POST /v1/vesta/choose` (`{"role": "default"}`, answers
the Role's Choice as `vesta roles` shows it, 404 for a Role the Cookbook does not claim for that Harness) and `POST
/v1/vesta/report`. A report also names the omp session and directory the call belongs to (an id and a path, never
content), which `vesta exam propose` reads. A third, `POST /v1/vesta/session`, tells the Host which folder a session runs in
when it starts, for [Telemetry](/docs/guides/web-ui/).

The web UI's Roles view starts with the Plans card (what `vesta plans` shows: per Plan its quota used against Pace, what
that does to its models in words, when the window resets and its ceiling, a stale reading marked), then shows, per
Harness, each Role the Cookbook claims with the model it uses now and the one its Pool recommends, under a Role an Exam
covers a tag per Pool member with its Exam status and the advice. Under the Roles is the Evidence card: the Exam results of
each Role first (see [Run an Exam from the web UI](/docs/guides/exams/#run-an-exam-from-the-web-ui)), then each Audition's tally collapsed as
"Pairwise (optional)", with the blind pair page where the judge picks a side. The Pools view tags each member with the
status per Role.

<figure class="vesta-shot"><a href="/docs/shots/roles.png"><img class="shot" src="/docs/shots/roles.png" width="1084" height="1599" alt="The Roles view: the Plans card with each Plan's quota against Pace, what that does to its models, the reset and the ceiling, then each Harness's Roles with the model now and the one recommended" loading="lazy" decoding="async"></a></figure>

