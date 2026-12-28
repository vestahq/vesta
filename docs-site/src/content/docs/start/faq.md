---
title: "FAQ"
description: "Short answers: Docker, Windows, AMD and Intel GPUs, what Vesta stores, and what it does not do."
sidebar:
  order: 7
editUrl: false
---
The [requirements table](/docs/start/quick-start/) is the one statement of what Vesta runs on. The questions below are
the ones it does not answer in a line.

## Does it work without Docker?

On Linux, no: Berth starts container engines through Docker with the NVIDIA container toolkit, and the CPU evaluation
Host needs Docker too. On a Mac there is no Docker and no Berth: Vesta starts llama.cpp (an archive) or MLX itself, through
its local Executor.

## Does it run on Windows?

No. Windows is not supported, and Vesta has not been tried under WSL.

## Does it run on an AMD or an Intel GPU?

Not yet. Berth supports AMD RDNA3 and RDNA4 cards, but Vesta has not been tried on them, so the table calls them not
supported. A Linux machine with no supported GPU (Intel, older AMD, none) can be an evaluation Host: `vesta init --cpu` runs
small models on the CPU, slowly, to try Vesta.

## Does it store my prompts?

No. Request and response bodies are never stored. Telemetry keeps measurements only: tokens, time to first token,
speeds, the Client, the outcome and, for a Pool, which member answered.

## Can I use it from another machine?

Yes, in two ways. A [Fleet](/docs/guides/join-a-fleet/) joins Hosts, so each endpoint serves every Host's models. Any
other machine can also call a Host's endpoint with a Client's key. The endpoint has no TLS: listen on a private network
(a LAN, or Tailscale), never on the open internet.

## Does it serve images or speech?

Yes, with an engine profile and recipes of your own: no Recipes or Proofs ship for them yet. The endpoint serves
`POST /v1/images/generations` and `POST /v1/audio/transcriptions` (speech to text; text to speech is not served). They are
Deployments like any other, so a Host runs one at a time: a request for an image model stops the chat model that holds the
card, and the next chat request loads it back. See [Cookbook files](/docs/reference/cookbook-files/#image-and-speech-to-text-engines).

## What does it do when a game starts?

It gives the GPU up. Units listed under `yield` in `host.json` take the card from a Deployment when they start,
and [Keep](/docs/guides/run-models/#start-and-stop) reserves the card for one that is in use. Free the GPU from the web UI
or with `vesta free`.

## How do I remove it?

[Uninstall](/docs/guides/uninstall/) lists what `vesta service uninstall` removes and what stays.
