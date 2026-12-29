---
title: "The vesta agent skill"
description: "A SKILL.md that teaches a coding agent to drive the vesta CLI, and why Vesta has a skill instead of an MCP server."
sidebar:
  order: 1
---

Vesta has no MCP server. It is a CLI, and a coding agent already runs CLIs; what it lacks is the knowledge of which
commands only look, which ones stop other people's models, and how to read an error. The **vesta skill** is that
knowledge, as a `SKILL.md` an agent loads when a task is about local models.

It covers:

- the rules that keep an agent from taking the GPU away from a running session (`down`, `free` and `up` stop things; look
  with `ps` and `metrics` first);
- the conventions every command shares: `--json` anywhere, `--host NAME`, the exit statuses, errors that name the next
  command to run;
- a task table (what is running, will it fit, install, start, stop, keep the card for a game, check Harness config);
- how to read a refused start (`not-installed`, `no-room`, `held`, `kept`, `gpu-lost`, …) and what each one asks for;
- how to call a Host's endpoint with a Client's key, and the control socket for a field no command prints.

Installing Vesta itself is not in the skill: the skill sends an agent to [Install Vesta with an
agent](/docs/start/install-with-an-agent/), the step-by-step page for that, and covers the Host once it runs.

## Install

The file is served at [`/docs/skills/vesta/SKILL.md`](/docs/skills/vesta/SKILL.md) and lives in the repository as
`skills/vesta/SKILL.md`. Copy it into the skills directory of your agent:

```sh
# Claude Code
mkdir -p ~/.claude/skills/vesta
curl -fsSL https://getvesta.app/docs/skills/vesta/SKILL.md -o ~/.claude/skills/vesta/SKILL.md

# omp
mkdir -p ~/.omp/agent/skills/vesta
curl -fsSL https://getvesta.app/docs/skills/vesta/SKILL.md -o ~/.omp/agent/skills/vesta/SKILL.md
```

Any agent that reads the `SKILL.md` format (a `name` and a `description` in the frontmatter, then instructions) loads it
the same way. The agent needs `vesta` on its `PATH` and to run as the user whose `vesta serve` it should drive: the control
socket is owner-only. For a Fleet, run it on any Host and use `--host NAME` for the others.

The skill is a copy: update it whenever you update `vesta`, since it names commands and flags. The text is at the foot of
this page, so you can read it before installing.

## What it deliberately does not do

- It does not teach an agent to edit Harness config files, restart `vesta.service` or touch Berth. Those are Vesta's own
  outputs and the user's service manager's job.
- It does not give an agent a key. An agent calling the endpoint reads a Client's key from
  `~/.config/vesta/keys/NAME.key`; make a Client of its own with `vesta clients add NAME --harness other` so its requests
  stay apart in the telemetry.
