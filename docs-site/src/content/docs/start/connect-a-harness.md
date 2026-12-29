---
title: "Connect a Harness"
description: "Register omp, Claude Code, OpenCode, Pi, Codex or Hermes as Clients and let Vesta write their config."
sidebar:
  order: 6
editUrl: false
---
`vesta connect [HARNESS...|--all] [--test]` does the three steps below for each Harness and prints the command that
starts it with Vesta: `vesta connect claude-code` ends with `claude --settings ~/.config/vesta/claude-code.settings.json`,
`vesta connect codex` with `codex --profile vesta`. Without names it takes the Harnesses it finds on `PATH`; a named one
that is not installed is skipped with its install link (`--force` writes its config anyway). `--test` sends one request
with each Harness's own key. `vesta connect other` makes a key and prints the base URL, the key file and a `curl` for
anything else. It needs one alias, and without one it says to run `vesta try` or `vesta alias add`.

By hand: `vesta clients add NAME --harness omp|claude-code|opencode|pi|codex|hermes|other` registers each tool that will call the
Host and makes its key (`other` gets a key only). `vesta clients sync` writes the Harness configs and `vesta clients
check` verifies them: it reports where they differ and whether the default alias and each Harness's Vesta model is
served.

A Harness has nothing to ask for until the Cookbook has an alias: `vesta alias add NAME RECIPE` makes one (see
[Commands](/docs/reference/cli/)). `vesta clients sync` with no alias says so, and still writes the section for the Harnesses that
can be configured without a model (Claude Code cannot).

Each Harness's `vesta` section lists the Fleet's models. `vesta serve` rewrites it when the Cookbook moves (a `git pull`
on that Host) or the Fleet changes. The Harnesses written are:

- omp, and Claude Code (see below);
- OpenCode (`opencode.jsonc` if it exists, else `opencode.json`, edited in place; it keeps its comments and trailing commas.
  OpenCode merges `config.json`, `opencode.json` and `opencode.jsonc`, the last one winning; `vesta clients check` warns about
  a `vesta` provider in another of them);
- Pi (`~/.pi/agent/models.json`);
- Codex (profiles `vesta` and `vesta-<alias>` in `~/.codex`: `codex --profile vesta-qwen`);
- Hermes Agent (`providers.vesta` in `~/.hermes/config.yaml`: `/model custom:vesta:auto`).

A file Vesta replaces is first copied to `<file>.<stamp>.bak` (the newest 5 are kept) and, the first time, to
`<file>.orig`, which is kept for good; so are the Codex profiles Vesta deletes (`.bak` only) and Claude Code's settings
file. A file that is a symlink stays one: Vesta rewrites its target, and the backups sit beside the link, not in the
target's folder (omp's `models.yml` may be a link into a Syncthing folder). Removing a Client rewrites none of these
files: `vesta clients rm` lists those that still name its key and `vesta clients check` warns about a Harness that has such
files and no Client.

**Default alias.** The Cookbook's `vesta/default.json` (`{"alias": "inkling"}`) names the model Claude Code asks for
(`ANTHROPIC_MODEL`), Codex's `vesta` profile runs and Hermes's `vesta` provider names as its default; without it, or when
the Fleet does not serve that alias, they take the first alias. omp, OpenCode and Pi keep their own default models, and
so does Hermes: the `model` section of its config stays yours. Vesta only lists models for them.

**Claude Code.** Its settings file (`claude-code.settings.json`, for `claude --settings`) also:

- pins `sonnet`, `opus` and `haiku` (`ANTHROPIC_DEFAULT_SONNET_MODEL`, `_OPUS_`, `_HAIKU_`) to the Pool `roles.json`
  gives that Role when the endpoint serves it (a Pool with a Fleet member), else to the default model, so `/model
  sonnet` and agents with `model: sonnet` do not ask for a `claude-*` id;
- sets `CLAUDE_CODE_ALWAYS_ENABLE_EFFORT=1` (effort is sent for models Claude Code does not know);
- lists every alias and Pool the endpoint serves in `/model` through `modelPicker` (one row per model, labelled with its
  id, `replaceBuiltInOptions: true`; Claude Code 2.1.242 or later reads it from `--settings`). Gateway model discovery
  would not list them: it keeps only the ids of `/v1/models` that contain `claude` or `anthropic`, so Vesta does not
  set `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY`;
- sets `CLAUDE_CODE_MAX_CONTEXT_TOKENS` to the smallest context of the default model and the three aliases; a model
  picked by hand from `/model` with a smaller context is not covered.

**omp.** omp applies its claimed Roles by itself, through an extension; see [Roles](/docs/guides/plans-and-roles/#roles).
