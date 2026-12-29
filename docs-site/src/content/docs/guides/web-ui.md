---
title: "Web UI"
description: "Pair a device, read the Host's VRAM and Deployments, free the GPU."
sidebar:
  order: 3
editUrl: false
---
`vesta serve` serves the web UI at `/ui/` on every listener, so any device that can reach the Host's port 7700 can open
it. Pair a device once, from a shell on the Host:

```
vesta ui pair deck
```

The command prints a URL and a QR code. Open the URL on the device within 10 minutes; the code works once. The device
then holds a `web` client cookie, valid for a year. Pairing the same name again replaces its cookie. Remove a device with
`vesta clients rm deck`; it loses access within about 2 seconds. The URL names an
address the device can reach: a tailnet or LAN address of `listen` comes before a loopback one. When `listen` holds only
loopback addresses the command says so: open the link on the Host itself, or from another machine through
`ssh -L 7700:127.0.0.1:7700 HOST`.

A browser that is not paired sees a page that says which Host it is (name and the address it was opened at) and the
command to copy, `vesta ui pair NAME`, with a name for this browser that no client holds yet; edit the name and the
command follows.

**Pair without the terminal.** When the page is opened on the Host itself, at `http://127.0.0.1:7700/ui/` or
`http://localhost:7700/ui/`, it also shows **Pair this browser**, which pairs it at once, and **Pair another device**, which
shows the same link and QR code `vesta ui pair` prints. The button is never offered to another address: not the Host's LAN
or tailnet address, not through a reverse proxy or a tunnel that adds its own headers. Anyone who can open the
Host's loopback port can use it, so on a machine with other users pair with the command instead.

**Pair once for the whole Fleet.** A browser stays paired by Host: its cookie belongs to the address it was opened at.
When the Host asks to pair and this browser is already paired with another Host of the Fleet, the page lists those Hosts
under **Already paired with another Host?**. Pick one and the browser is handed over: that Host asks this one for a
one-minute code, and the browser comes back paired under the same name, with a cookie of its own for a year. One click
per Host and browser; no command. A name that is already a Client of another kind on the Host is refused and the page
says so. Hosts of the Fleet need the same vesta. Removing a browser with `vesta clients rm NAME` removes it on every
Host of the Fleet that answers, and says which one did not so the command can be run there.

**Telemetry.** Each chart answers the question in its heading, for the last hour, 24 hours or 7 days:

- **Is the GPU busy, and who is using it?** One bar per stretch of time, as high as the GPU's load and colored by model,
  under a sentence that says how much of the time the GPU was at work and which Client asked for most of it. The four
  readings above the bars (load, power, temperature, memory) are also what picks what the bars show. Below them, "Who
  used it" ranks the Clients by their share of the work. Hatched grey is load no Vesta request explains: a game, another
  program. A hatched column is time without samples (the Host was off, or Vesta was not running), which is not the same as
  idle. Deployment events are markers under the bars; ones that would overlap are one marker with a count, and pressing
  it lists them.
- **How fast do the models answer?** and **How long until the first word?** A line for the median answer and a band for the
  middle half of them, per model.

One crosshair runs through all the charts and every number follows it. Drag along a chart to zoom in. Press a bar, a
Client, a folder, a model or a Host to see only that, and the table lists the requests behind it; the bar over the charts says what
is picked and has the way back. With the keyboard, the arrow keys walk a chart, Enter lists a bar's requests, Shift with an
arrow takes in more bars, Enter again zooms in and Escape goes back.

Who the load was for is worked out, not measured, since a card reports one load: Vesta splits the load of each moment
evenly over the requests an engine was serving then.

Under omp, "Who used it" lists the folders its sessions ran in, which says which project the load was for; Recent
requests names the folder too, and an opened row the session. omp's extension tells its own Host the folder when a session
starts, so run `vesta clients sync` after an update and restart the omp sessions that are open. *Folder not known* is a request
from before that, or one omp makes outside a session (the title it gives a conversation). The other Harnesses do not say
a folder and stay named by their Client. The paths are kept in this Host's telemetry database and sent only to your own
Hosts, with the requests forwarded there: never to an engine, a Provider or a Registry.

The requests table filters by Local or Provider, Host and Pool,
shows the newest 20 and 20 more on request, and opens a row to its detail: the request id, the Client and the Host that
forwarded it, the Pool's decision, tokens and speeds. The Pool in a row links to the Pools view.

**Get started.** A Host that has served no request starts its Telemetry with a **Get started** card of four steps, each with
its state: the Host healthy (`vesta doctor`'s summary, and each blocking finding with its fix), a model installed (the recipe
`vesta suggest` picks, an **Install and start** button that installs it with its progress and starts it, and the same as a
command to copy), a tool connected (the Harnesses `vesta connect` found, and the command) and the first request (a `curl`
with the key). The card goes away with the first request the Host answers, or when you press Dismiss, and does not come
back in that browser.

<figure class="vesta-shot"><a href="/docs/shots/get-started.png"><img class="shot" src="/docs/shots/get-started.png" width="1440" height="900" alt="The Get started card on a Host that has served nothing: the Host is healthy, the second step suggests a model with its download and proven speed and an Install and start button, then the steps to connect a tool and send the first request" loading="lazy" decoding="async"></a></figure>

**A Host with no GPU.** With no card in `host.json`, or only CPU cards, the page shows no memory meter, no GPU chart and no
Free the GPU, and says it has no GPU in their place. Its Models view, when no recipe of the Registry is proven on its cards,
names them and the closest cards that have recipes.

**Fleet.** The first entry of the Host switcher shows every Host at once: a card per Host in the rail, a GPU chart per Host,
the answer speed and first word of every Host's models, and one requests table. Under a Host's VRAM meter its card lists the
processes outside Vesta that hold card memory, largest first (a desktop shell that leaks shows here), when the Host can say.
A Host that does not answer says so in its place. Calls to a Provider that the Harnesses reported sit in a table of their
own, because they use no GPU here and Vesta has no decode speed for them.

**Free the GPU.** "Free the GPU" stops every Deployment and holds the cards until you press "Release the GPU". It is the
same as `vesta free` and `vesta free --release`, and the hold survives a restart of `vesta serve`.

**Outside vesta.** Under the models, "Outside vesta" lists the units of `yield`, each with a Pin button. A pinned unit is
never stopped for a model, and no model can start until you unpin it. It is the same as `vesta keep`; see
[Keep the card for a unit you are using](/docs/guides/run-models/#keep-the-card-for-a-unit-you-are-using).

The other views have their own pages: Models and Drafts in [Run models](/docs/guides/run-models/#choose-a-model-the-models-view),
the Host switcher in [Join a Fleet](/docs/guides/join-a-fleet/), the Pools view, which draws each Pool as a graph, tries requests on it and edits it, in [Pools](/docs/guides/pools/), the Roles view in
[Plans and Roles](/docs/guides/plans-and-roles/) and the Exams view in [Exams](/docs/guides/exams/#run-an-exam-from-the-web-ui).


<figure class="vesta-shot"><a href="/docs/shots/telemetry.png"><img class="shot" src="/docs/shots/telemetry.png" width="1440" height="900" alt="The web UI's Telemetry view: the rail with the VRAM meter, the Deployments with Start and Stop, the unit outside vesta with its Pin and Free the GPU, beside the chart of how busy the GPU was over the day and which model for, its readings and who used it" loading="lazy" decoding="async"></a></figure>

When something else holds the cards, the rail says so above the models in an amber banner, and Start waits: "GPU held
by vesta free" after Free the GPU, "Card kept for" a pinned unit, and "GPU held by" the name of a Berth claim, such as a
game taking the GPU, while it lasts. Running models drain and new starts wait until the claim ends.

<figure class="vesta-shot"><a href="/docs/shots/games.png"><img class="shot" src="/docs/shots/games.png" width="307" height="886" alt="The rail while a game holds the GPU: the banner reads &quot;GPU held by steam-game&quot; and says running models drain and new starts wait until it ends" loading="lazy" decoding="async"></a></figure>

When no card can be used, the banner says so and why: "GPU unusable", with the versions of the kernel module and of the
libraries when `nvidia-smi` cannot start NVML, or "GPU lost" with the bus id of a card that fell off the bus. A Start is
refused at once with the same words.

<figure class="vesta-shot"><a href="/docs/shots/unusable.png"><img class="shot" src="/docs/shots/unusable.png" width="307" height="921" alt="The rail when nvidia-smi cannot start NVML: the banner reads &quot;GPU unusable&quot; and says the driver and its libraries are two versions (kernel module 620.70, libraries 620.85), to reboot or reload the nvidia module, and that models cannot start until it works" loading="lazy" decoding="async"></a></figure>

The page follows the OS's light or dark setting. The Theme control at the foot of the rail (Auto, Dark, Light) overrides
it; the pick is kept in this browser's local storage, and Auto follows the OS again.

There is no TLS. Use the page on a private network, a LAN or Tailscale (whose WireGuard tunnels encrypt), and do not
expose port 7700 on a public interface. Aliases and Clients are managed from the CLI.
