---
title: "Quick start"
description: "What Vesta runs on, and the commands from nothing to a model answering your coding tool."
sidebar:
  order: 2
editUrl: false
---
What Vesta runs on. This table is the one statement of support; the landing page and the other pages point here.

| Host | Status | Needs |
|---|---|---|
| Linux, NVIDIA | Supported (daily-driven) | Docker with the [NVIDIA container toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html); Nix only for recipes built from Nix |
| macOS, Apple Silicon | Experimental: built and tested in CI, not yet seen answering on a real Mac | Nothing else for llama.cpp (an archive); [`uv`](https://docs.astral.sh/uv/) or `python3.12` and macOS 14 or later for MLX. There is no Berth or Docker |
| Linux, AMD RDNA3 or RDNA4 | Not supported yet | Berth supports the card; Vesta has not been tried on it |
| Linux x86-64 with no supported GPU (Intel, older AMD, none) | Evaluation only | Docker. `vesta init --cpu` runs small models on the CPU, slowly; `vesta try` answers with LFM3 1.7B |
| Windows | Not supported | |

Image and speech-to-text models run as Deployments too, from an engine profile of your own; no recipes ship for them yet.

## Install and run

On Linux with an NVIDIA GPU, Docker and the NVIDIA container toolkit:

```sh
curl -fsSL https://getvesta.app/install.sh | sh   # vesta into ~/.local/bin; sha256 checked; no sudo
vesta init                                        # Registry, Cookbook, Berth, host.json, service; runs vesta doctor
vesta try                                         # installs a model that fits this card, names it, starts it, asks it once
vesta connect claude-code                         # or omp, opencode, pi, codex, hermes, --all
```

To have a coding agent (Claude Code, Codex, omp, …) do this for you, give it the prompt on
[Install Vesta with an agent](/docs/start/install-with-an-agent/). An agent installing Vesta follows that page rather
than this one: the same commands, plus what to ask the person, the checks and what to do when a step fails.

`vesta init` installs Berth, the separate program that arbitrates the cards between Deployments. It creates your Cookbook, your
own git repo of recipes and aliases, and fetches the Registries, shared git repos of recipes: the Vesta Registry of tested first models, then Sybil's with measured speeds. Then it
writes `host.json` and starts the user service, without `sudo`. It asks about the card, the Cookbook and, with Tailscale,
the tailnet address; `--yes` asks nothing. A second run repairs what is missing and changes nothing else.
`vesta init --dry-run` prints every file it would write and command it would run first. To do the steps yourself, follow
[Set up a Host by hand](/docs/start/set-up-a-host-by-hand/); on a Mac, `vesta init` makes the Host with the local
Executor and a LaunchAgent, names the card after the Mac's chip and memory (`apple-m6-24gb`), and leaves Docker alone if
it is installed.

With no supported GPU, install Docker first (and add yourself to the `docker` group), then run `vesta init --cpu` in
place of `vesta init`: a CPU evaluation Host runs small models slowly, and its first answer to `vesta try` can take
minutes. On a machine without a systemd user session (a container, WSL without systemd) add `--no-service` and start
`vesta serve` yourself.

`vesta try` picks a model that fits this card, its KV cache included, and has a proof of chat and tool requests at 20
tok/s or more, installs and starts it under a short alias, and asks it one question. A Mac also takes the recipes proven
on its chip with less memory; with none, `vesta try` picks the Apple starter `vesta init` wrote (LFM3 1.7B at a 32K
context). To choose the model yourself, run `vesta models` (what this
Host's GPU can run), then `vesta install MODEL && vesta up MODEL` and `vesta alias add MODEL`; the first alias is the
default. `vesta connect` writes the config of a Harness, a coding tool such as Claude Code, so it calls the endpoint.

When it works, the endpoint answers on `http://127.0.0.1:7700/v1`, the web UI is at `http://127.0.0.1:7700/ui/`, and your
tool calls the model you started. If a step fails, `vesta doctor` names a fix for each finding; the
[Troubleshooting](/docs/guides/troubleshooting/) page lists what it can say.

Next: [Overview](/docs/start/overview/) for the words, [Run models](/docs/guides/run-models/), the
[web UI](/docs/guides/web-ui/), and a second machine ([Join a Fleet](/docs/guides/join-a-fleet/)). Questions about
Docker, Windows or AMD are in the [FAQ](/docs/start/faq/).
