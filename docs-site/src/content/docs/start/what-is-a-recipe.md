---
title: "What is a Recipe"
description: "A Recipe, the Cookbook and the Registry in one page: where a model's start-up knowledge lives and who owns it."
sidebar:
  order: 3
editUrl: false
---
A model does not start itself. Something has to know which weights to load, which engine runs them, with which settings,
on which card, and whether that combination ever worked. In Vesta that something is a **Recipe**.

## A Recipe

A Recipe is one model on one card, written down. It holds:

- the **weights**, pinned to a commit of their repository, so the same Recipe fetches the same files next year;
- an **engine profile**, the template for starting one inference engine (a pinned container image, or a native build);
- the **settings** that differ from that engine profile's defaults, such as the context length;
- the **card** it targets, a GPU model with its memory (an RTX 5090 32 GB), not one physical board;
- its **Proofs**, the records of validation runs: which gates it passed and the speed it measured.

A Recipe with a passing Proof is *proven*. One without is a **Draft**: written or imported by hand, deployable, never
published. When Vesta starts a Recipe, the running model is a **Deployment**.

Recipes have ids of the form `<card>/<stem>`, for example `rtx-5090-32gb/inkling-2-mini.basalt.256k`: a card, a model, an engine
([Basalt](/docs/concepts/glossary/#native-engine-profile), the author's self-built llama.cpp) and a context length. You rarely
type one: an **alias** is a short name in your Cookbook that points at one Recipe (`inkling`), and it means the same on every
Host of a Fleet.

## Where Recipes live

Two git repositories, side by side on each Host:

| | Registry | Cookbook |
|---|---|---|
| Whose | Public, shared: [local-ai-registry](https://github.com/sybil-solutions/local-ai-registry), maintained by Sybil Solutions | Yours: a git repo only you push to |
| Holds | Cards, engine profiles, launches and proven Recipes, with the speeds they measured | Your cards, engine profiles, Drafts, aliases, Pools and Plans, and what the Registry's schema cannot hold |
| Vesta | Reads it; writes to it only when you publish a proven Recipe | Reads it and writes to it; `vesta cookbook init` creates it |
| On a clash | Loses | Wins: the Cookbook's id replaces the Registry's |

`vesta init` fetches the Registry and creates the Cookbook, so a first run needs neither by hand. The reasons for the
split are in [ADR 0016](/docs/adr/0016-registry-is-shared-cookbook-is-yours/); the files of a Cookbook are listed in
[Cookbook files](/docs/reference/cookbook-files/).

A second, small Registry is read before it: the Vesta Registry (`vestahq/recipes`), kept by the Vesta project, with one
first model per machine class (Apple Silicon with 16, 24 or 32 GB, NVIDIA with 12, 16, 24 or 32 GB, CPU), each measured
on a real machine of that class and checked by a [Probe](/docs/concepts/glossary/#probe). It is in the same format, its
recipes are also offered to Sybil's Registry, and a Host reads it after the Cookbook and before Sybil's (`vesta init` fetches both; its
Source is `vesta`, Sybil's is `sybil`). [ADR 0025](/docs/adr/0025-a-vesta-registry-of-first-models-before-sybils/)
has the rules.

## From a Recipe to a running model

1. `vesta models` lists the Recipes this Host's card can run, with the speed measured on that card.
2. `vesta install MODEL` fetches the weights, and builds or pulls the engine ([Install a recipe](/docs/guides/run-models/#install-a-recipe)).
3. `vesta up MODEL` starts a Deployment through Berth or the local Executor, which decide which Deployment holds the card.
4. A request that names the model, or its alias, reaches that Deployment.

`vesta fit MODEL` tells you beforehand whether a Recipe fits this Host's card, RAM and disk.
