---
title: "Join a Fleet"
description: "Register Hosts with each other so every endpoint serves every Host's models."
sidebar:
  order: 4
editUrl: false
---
Hosts form a Fleet once `vesta host add` has registered them with each other; the examples here use alpaca, vicuna and guanaco. Any Host's endpoint then
serves every Host's models and forwards a request to the Host that runs it.

From an existing Host, `vesta host add SSH-TARGET` registers the new one with both sides over SSH (key login, no
prompt; `--remote-vesta PATH` if its `vesta` is not `~/.local/bin/vesta`). Both Hosts need `vesta serve` running and an address the other can reach in `listen`: a LAN address, or a Tailscale
("tailnet") address such as `100.x.y.z`. With loopback only, `host add` refuses. Nothing is kept unless the whole exchange
finishes: if ssh fails (it gives up on a Host that is off after 10 s, and the add after 60 s), both Hosts put back
the entry, tokens and keys they had, and the error says what state each side is in. Adding a Host again repairs
its keys; adding one under another name at an address a peer already has is refused (`vesta host rm` the old name first).

`vesta host ls` probes the other Hosts at once (a peer that does not answer within 1 s is down) and shows each one's vesta
version (marked when it differs from this Host's), whether it answers, and why not: timeout, refused, a refused key, or
an older vesta. A peer that answers but whose cards cannot take an engine (`gpu-lost`, `gpu-unusable`) shows that in the
table and, under it, why. It also refreshes the cards a peer reports (an older vesta reports none) and marks a peer that answers
under another name (it was renamed). The Fleet-wide reports (`vesta plans`, `vesta pools`, Roles) skip a Host that failed
for 30 s instead of waiting on it again. Every Host must run the same `vesta`.

`--host NAME` runs a command on a Fleet Host without ssh (see [Commands](/docs/reference/cli/)). In the web UI, with peers the top
bar has a Host switcher: pick vicuna on alpaca's page and the rail, Telemetry and Models show vicuna, and Start,
Stop, Free and Drafts act on it ("Stop qwen on vicuna"). The page's Host forwards these calls to the peer's endpoint
with the peer key from `vesta host add`; the browser only ever talks to the Host it opened. The URL keeps the choice
(`/ui/#host=vicuna`). A peer that does not answer, or runs an older vesta, says so instead.

<figure class="vesta-shot"><a href="/docs/shots/host-switch.png"><img class="shot" src="/docs/shots/host-switch.png" width="312" height="361" alt="The Host switcher open: Fleet with 2 of 4 Hosts answering, then this Host, a peer online, a peer on an older vesta and a peer that does not answer" loading="lazy" decoding="async"></a></figure>

The switcher's first entry, Fleet (`/ui/#host=fleet`), shows every Host's telemetry together: a card per Host with its
VRAM and what runs, a GPU chart per Host with who used it, the speed charts with every Host's answers, one crosshair through
all of them (color is the model's alias, the same on every Host and in every view; shape is the Host), and the newest requests across the
Fleet with their Host. Starting, stopping and freeing stay per Host: Show opens one. `fleet` cannot be a Host's name.

<figure class="vesta-shot"><a href="/docs/shots/fleet.png"><img class="shot" src="/docs/shots/fleet.png" width="1440" height="900" alt="The Fleet view: a card per Host in the rail, with VRAM and state, and a chart per Host of how busy its GPU was, with who used it" loading="lazy" decoding="async"></a></figure>
