---
title: "Overview"
description: "What Vesta is, what vesta serve does on a Host, and how Hosts, the Cookbook, the Registry and Berth fit together."
sidebar:
  order: 1
editUrl: false
---
Vesta runs local models on your own GPUs. Each machine runs `vesta serve`; that machine is a **Host**. `vesta serve`
starts and stops inference engines, serves one OpenAI- and Anthropic-compatible endpoint on port 7700, and records what
ran and how fast. Hosts that register with each other form a **Fleet**, so any Host's endpoint serves every Host's models.

`vesta connect` writes the config of your coding agents (omp, Claude Code, OpenCode, Pi, Codex, Hermes Agent), the
**Harnesses**, so they call that endpoint. Games come first: when a game starts, Vesta gives the GPU up.

`vesta serve` runs on each Host as a systemd user unit (a LaunchAgent on a Mac) and does three things:

- It serves the endpoint on port 7700. [Clients](/docs/concepts/glossary/#client) call it with their own keys. It starts the
  model a request names and forwards the request to the engine, or to the Host that runs it (see
  [Join a Fleet](/docs/guides/join-a-fleet/)). A Dialect translates reasoning effort per engine.
- It owns a control socket (`~/.local/state/vesta/control.sock`) that most `vesta` commands call.
- It serves the [web UI](/docs/guides/web-ui/) at `/ui/`.

A Host knows its models from two git repos. The **Cookbook** is yours: your cards, engine profiles, recipes,
Drafts, aliases, Pools and Plans. The **Registry** is the public
[local-ai-registry](https://github.com/sybil-solutions/local-ai-registry), maintained by Sybil Solutions: recipes
with measured speeds. `vesta init` also fetches a small Vesta Registry, one tested first model per machine class, which a Host reads
before it. A **Recipe** says how to run one model on one card; see [What is a Recipe](/docs/start/what-is-a-recipe/).
Vesta starts a Recipe as a **Deployment**. On Linux it goes through **Berth**, a separate program that arbitrates
the cards between Deployments, so two never fight over one card. On a Mac or a CPU evaluation Host, Vesta's own local
executor starts the engine.

Vesta is a personal project, built for and run on its author's machines. Its vocabulary is in the
[glossary](/docs/concepts/glossary/), and the reasons for its main choices are in the [decisions](/docs/adr/).
