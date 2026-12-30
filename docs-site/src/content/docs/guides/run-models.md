---
title: "Run models"
description: "Install a recipe, start and stop it, keep the card for a game, choose a model, edit Drafts."
sidebar:
  order: 1
editUrl: false
---
The commands, in order: `vesta models` lists what this Host's card can run, `vesta install MODEL` makes a recipe ready,
`vesta up MODEL` starts it and `vesta down` stops it. A model's name can be an alias or a recipe id; see
[What is a Recipe](/docs/start/what-is-a-recipe/).

## Install a recipe

`vesta install MODEL` makes a recipe ready to start on this Host, and follows the install's log; Ctrl-C stops
following, `vesta install --cancel MODEL` stops the install. Until it has run, the recipe does not start (`vesta up
--force` included) and the Models view tags it "Not installed" and puts an **Install** button on its row, which does the same and follows it in toasts. A start
the Host refuses because the recipe is not installed offers "Install and start"; a start refused because the card's memory
cannot be read says so in the words of `vesta doctor` instead of judging a card of 0.0 GiB.

It fetches the recipe's weights into the store, checks every file against the hash of the pinned commit, and then pulls
or builds the engine. Where the files come from, how a Nix, archive or Python engine is installed, and what the install
checks on the disk are in [Engines and weights](/docs/guides/engines-and-weights/).

<figure class="vesta-shot"><a href="/docs/shots/not-installed.png"><img class="shot" src="/docs/shots/not-installed.png" width="1060" height="297" alt="A recipe this Host never installed in the Models view: its row is tagged Not installed, has an Install button and no Start, and its launch says to run vesta install there" loading="lazy" decoding="async"></a></figure>

## Start and stop

`vesta up MODEL` starts a recipe or alias and waits until it is ready; `vesta down` stops it. `vesta fit MODEL` says
whether MODEL fits this Host, from measured data.

### A start that is refused

Every start checks the recipe's RAM and disk needs first. A start is `vesta up`, the web UI's Start, or a client's
request that loads the model. The check runs before anything that is running is stopped, unless the recipe has reached
Ready on that Host before.

A client gets a 409 with `x-should-retry: false`, so the OpenAI and Anthropic SDKs do not retry it. `vesta up --force
MODEL` starts it anyway, for a `needs` you know is too cautious (swap, a smaller context). Once it has reached Ready,
later starts of that recipe on that Host are not checked.

A Host whose cards cannot take any engine says so and refuses a start at once, instead of letting it wait for a card that
nothing grants:

- A card that fell off the bus (Xid 79) is `gpu-lost`.
- When `nvidia-smi` itself cannot start NVML, the cards are `gpu-unusable`. This happens after a driver package update
  (the kernel module and the userspace libraries are two versions, "Driver/library version mismatch") or when the
  driver is not loaded. The reason names both versions: "kernel module 620.70, libraries 620.85: reboot, or reload the
  nvidia module".

Both answer a start with 503 and no `Retry-After`. `vesta ps`, `vesta metrics`, `vesta fit` (the answer is `no`), the web
UI's rail and `vesta host ls` show them, and the Fleet stops routing to that Host: a Pool moves on to its next member,
and an Alias pinned to that Host answers with the cause. They end when `nvidia-smi` answers again.

A start that has waited for the card longer than `timings.card_wait` (3 minutes), with no other Deployment, claim or hold
ahead of it, says so under its row in `vesta ps`. Whatever holds the card is then outside Vesta, or the card does not
answer.

### Give the card up to a game

When a start's card is contested (other processes hold memory the recipe needs), Vesta first stops the systemd user
units that `yield` in `host.json` lists and that are active, then judges the card again on a fresh sample. A demo that
keeps a model in GPU memory gives the card up instead of refusing the start with a 409. The same stop happens before an
OOM refusal of a Deployment whose engine ran out of memory, since the unit may be what held the card.

Vesta never starts a unit again. `vesta ps` says which units it stopped, for which Deployment and when, and the refusal of
a start that is still short names them. List only units that hold the card and that you can run again by hand.
`vesta.service` cannot be listed, and nothing outside the list is stopped.

On a Mac, `yield` lists launchd labels of your own LaunchAgents (`"com.example.idol-demo"`); `app.getvesta.vesta`, which
runs `vesta serve`, cannot be listed. A job is active when `launchctl print gui/UID/LABEL` shows it running. Vesta stops
it with `launchctl stop LABEL`, waits for its process to exit and leaves the job loaded; you start it again with
`launchctl kickstart gui/$(id -u)/LABEL`. A job with `KeepAlive` in its plist would be restarted by launchd the moment it
stops and take the card back, so give a yielded job no `KeepAlive`. `vesta doctor` warns about each one that has it.

### When something else keeps the card

If the card is still contested after that, a request for a model asked for by name goes to a Host of the Fleet that runs
the same model (another recipe of it on that Host's card) instead of failing with a 409. The Host that serves it records the
request with the reason `fallback` and, as the reason it was sent there, the refusal of the first Host. When no Host can take
it, the request still fails with the 409 and its message. While the card stays contested, Vesta does not try a fresh start
for every request: it remembers the refusal for 30 seconds, and tries again earlier when the memory other processes hold
drops by 0.5 GiB or more.

When the memory other processes hold keeps growing (2 GiB more than 24 hours ago), or keeps a model that ran here from
starting, `vesta doctor` warns under "good to fix" and the web UI's rail says so, naming the largest holders as
`nvidia-smi` reports them (a desktop shell that leaks memory is the usual one; Vesta's own engines are not in that list). `vesta metrics` and
`vesta fit` list them at any time, not only when memory grows.
The fix is to restart the largest holder. Vesta reads the figures from the running daemon, so `vesta doctor` does not warn
while none runs.

### Keep the card for a unit you are using

A unit you are using must not be stopped: **keep** the card for it. `vesta keep idol-demo.service` does it. In the web UI,
the Pin button on the unit's card under "Outside vesta" does the same; that section lists every unit `yield` names, with
whether it runs.

While a Keep lasts, Vesta never stops that unit, and it refuses every start of a Deployment, forced or not, with a 409 that
names the unit and says how to release it (`x-should-retry: false`). A Pool moves on to its next member, on this Host or a
peer's. A Deployment that is already serving keeps serving: a Keep refuses starts and stops nothing, so stop it first if it
holds the card.

A Keep lasts until you release it (`vesta keep --release UNIT`, or the Pin button again) or until `--for 4h` ends.
`--note` says why, to whoever is refused. It survives a restart of `vesta serve` (`~/.local/state/vesta/keeps.json`).
Only units listed under `yield` can be kept. `vesta keep` lists them with their state, and `vesta ps` shows the Keeps in
force.

<figure class="vesta-shot"><a href="/docs/shots/keep.png"><img class="shot" src="/docs/shots/keep.png" width="307" height="507" alt="The rail with idol-demo pinned: the banner reads &quot;Card kept for idol-demo&quot;, every Start is disabled, and the unit says vesta will not start models or stop it" loading="lazy" decoding="async"></a></figure>

### Two Clients, one card

Two Clients that ask for different Deployments on one card take turns. A switch waits until the requests using the
current Deployment, including one still waiting for it to load, have finished (at most 10 minutes). Requests for another
Deployment that arrive meanwhile queue behind the switch; requests for the current Deployment go ahead of it.
A Client that gives up while the switch waits ends it, and nothing changes. Once Vesta has begun to stop the current
Deployment the switch goes on without the Client, so the card is not left empty and the next request finds the new one.

## Choose a model: the Models view

The Models view lists the models your Fleet can run and ranks them: Smartest (the Artificial Analysis index from
`models.json`), Fastest (the best decode speed a Host of yours can run) or Most used (cards the Registry has proven the
model on). A model's page shows its recipes on every Host, each with its decode and prefill speed: measured by Vesta
from the requests that Host served in the last 30 days (a filled dot), else the newest lab proof from the Registry
(a ring; "Reported" when only the recipe's author ran it).

A recipe whose speed Vesta measured has a Replay button under its decode figure. It opens a dialog that writes a fixed
answer, prose around a code block, at that speed after the measured time to first token, so the figure can be felt
instead of read. The dialog says where the speed comes from (the Host, how many answers, the last 30 days) and that the
answer is not live model output; with `prefers-reduced-motion` it shows the whole text at once. A lab proof or a
reported speed has no Replay, since it was not measured on your Fleet.

<figure class="vesta-shot"><a href="/docs/shots/models.png"><img class="shot" src="/docs/shots/models.png" width="1440" height="900" alt="The Models view: models ranked Smartest with their best speeds, and Inkling-2-Mini's page with its index, best speed and adoption above its recipes on each Host of the Fleet, measured and lab speeds marked" loading="lazy" decoding="async"></a></figure>

A recipe gets no Start, and models no Host can run sort last, when it:

- needs more cards than the Host has;
- needs more host RAM than the Host has (`needs.host_ram_gb`, for models that keep part of their weights in RAM) or
  more free disk for weights it does not have yet (`needs.disk_gb`);
- is not in the Host's own Cookbook and Registry.

Each Host judges its own, and a recipe that answered there in the last 30 days counts as fitting. `vesta fit` applies the
same checks as every start.

Each recipe names its quantization when its weights' names say (Q2_0, 3.05 bpw, NVFP4, …). The Artificial Analysis
index rates the full model, so under it the model page says what your Fleet runs at best, and the list marks models it
runs under 4 bits ("2-bit"). "Show on &lt;host>" puts that Host on screen; its speeds come from the peer.

## Drafts

On this Host's recipes on an engine profile, Edit opens the Draft editor (context, slots, KV type, extra arguments,
…); the launch they render shows as you type. "Save Draft" writes a Draft into the Cookbook, commits that one file and
pushes it; "Save and Start" also starts it. A Draft without an alias answers on the endpoint to its recipe id
(`rtx-5090-32gb/inkling-2-mini.basalt.256k.kv-int8`). Delete removes a Draft no alias points at, the same way. The
other Host sees a Draft after `git pull` in its Cookbook, or by itself within a minute when its `host.json` sets `pull_cookbook`.

<figure class="vesta-shot"><a href="/docs/shots/drafts.png"><img class="shot" src="/docs/shots/drafts.png" width="1084" height="523" alt="The Draft editor on the inkling template: the context changed from its default, the launch preview highlighting the new argument, the Cookbook file the Draft will be, and Save Draft and Save and Start" loading="lazy" decoding="async"></a></figure>

A value must have the type of its default. On a native engine profile (kind `host`) a value that becomes command
words may not carry `--host`, `--port`, `--image-*`, `--cors-origin`, `--allowed-host*`, `--api-key*`, `--listen` or
`--bind`, nor a flag the profile's command already fixes. The name before `=` counts, and so does an abbreviation of
such a flag (a long flag of 4 characters or more with the dashes, such as `--hos` or `--image-d`), because argparse
accepts unambiguous prefixes. The editor shows the refusal and `vesta cookbook check` reports it for a Draft already
in the Cookbook.

On an engine profile that takes one, the editor also sets a LoRA adapter: its weights pinned to a commit
(`harness-hub/Inkling-2-Mini-pi-adapted-GGUF@610e917…`) and the file or directory in them to load. Vesta mounts the
adapter next to the recipe's weights and appends the profile's adapter arguments (`--lora` on llama.cpp);
`vesta install` fetches both. An adapter changes the model, so the Draft needs a variant to differ from its base
(`inkling-2-mini.llama.cpp.128k.pi`); the Models view tags it LoRA.
