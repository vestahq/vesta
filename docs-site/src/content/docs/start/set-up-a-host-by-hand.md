---
title: "Set up a Host by hand"
description: "Install vesta and Berth, write host.json, check the Host and start the service, one step at a time."
sidebar:
  order: 5
editUrl: false
---
The [Quick start](/docs/start/quick-start/) is the short path: `vesta init` does steps 2 to 7 in one run. This page is what `vesta init` does, step by step, and what it leaves out:
the Fleet and a Host that is not your own laptop. On the new Host, in order:

1. Put `vesta` in `~/.local/bin` (the unit and `vesta host add` look there):
   `curl -fsSL https://getvesta.app/install.sh | sh` installs the latest [release](/docs/guides/operate/#releases) (Linux amd64 and arm64,
   macOS on Apple silicon), checks its sha256, never uses `sudo` and says when `~/.local/bin` is not on your `PATH`.
   Read the script first at https://getvesta.app/install.sh. To build it yourself instead:
   `GOBIN=~/.local/bin go install github.com/vestahq/vesta/cmd/vesta@latest`, or from a clone of
   [this repo](https://github.com/vestahq/vesta) `go build -o ~/.local/bin/vesta ./cmd/vesta`. Use the same `vesta` on
   every Host.
2. `vesta berth install` downloads the pinned Berth release to `~/.local/bin/berth` (checking its sha256), writes
   `~/.config/berth/berth.toml` when missing, creates `~/.config/systemd/user/` and runs `berth service install` to
   start `berthd`. `--bin PATH` puts the binary elsewhere; then set `berth.bin` in `host.json`.
3. Create your Cookbook, your own git repo (see [ADR 0016](/docs/adr/0016-registry-is-shared-cookbook-is-yours/)):
   `vesta cookbook init ~/vesta-cookbook` writes the layout (`cards/`, `engines/`, `launches/`, `recipes/`,
   `vesta/aliases.json`) and a README that says what goes where, and makes the first commit. It refuses a directory that
   is not empty and needs no network. It sets `cookbook` in `host.json` when that file exists without one; otherwise it
   prints the line for step 5.
4. Clone the Vesta Registry, `https://github.com/vestahq/recipes`, and Sybil's, `https://github.com/sybil-solutions/local-ai-registry`,
   where `vesta init` puts them:
   `git clone --depth 1 https://github.com/vestahq/recipes ~/.local/share/vesta/recipes-repo` and
   `git clone --depth 1 https://github.com/sybil-solutions/local-ai-registry ~/.local/share/vesta/registry-repo`.
   `registry` in `host.json` must name each one's `registry/` subdirectory (the one holding `cards/`, `engines/`, `launches/`,
   `recipes/` and `models.json`), not the clone's root, the Vesta Registry first (see step 5). Left out, it
   defaults to `~/.local/share/vesta/registry`, so a clone elsewhere can be linked there.
   A missing directory counts as empty: no Registry recipes load. To read more than one Registry (your own fork next
   to the default one), make `registry` a list instead (see [Several Registries](/docs/reference/settings/#several-registries)).


   `python3` and the clone's `lab/` are optional: only `vesta prove` runs the Registry's Python lab. A Host that only serves
   recipes needs neither, and `vesta doctor` reports a missing one as a warning, not an error. Without them
   `vesta prove` stops before loading anything and names both (see [ADR 0016](/docs/adr/0016-registry-is-shared-cookbook-is-yours/)).
5. Write `~/.config/vesta/host.json`; a missing file makes `vesta` print this example (every key: [host.json](/docs/reference/settings/#hostjson)):

   ```json
   {
     "name": "myhost",
     "cards": ["rtx-4060-laptop-8gb"],
     "cookbook": "/home/me/src/vesta-cookbook",
     "registry": [
       {"name": "vesta", "path": "/home/me/.local/share/vesta/recipes-repo/registry"},
       {"name": "sybil", "path": "/home/me/.local/share/vesta/registry-repo/registry"}
     ],
     "listen": ["127.0.0.1:7700"]
   }
   ```

   To join a Fleet later, `listen` must also hold an address the other Hosts can reach: a LAN address, or a Tailscale ("tailnet") address such as `"100.x.y.z:7700"`.
6. `vesta cookbook check` loads the Cookbook and Registry and says what is wrong with them; `vesta doctor` checks
   the Host itself (see [Commands](/docs/reference/cli/)).
7. `vesta service install` writes the unit (a LaunchAgent on a Mac) from the copy built into the binary and starts it
   (`systemctl --user enable --now vesta`, or `launchctl bootstrap`). It runs `vesta serve` after `berthd.service`.
   It also tries `loginctl enable-linger`, which keeps it running without a login session, and prints the `sudo` command
   when that is refused. `vesta service status` and `vesta service uninstall` do the rest.

Then [connect a Harness](/docs/start/connect-a-harness/) and, for a second Host, [join the Fleet](/docs/guides/join-a-fleet/).

## Run `vesta serve` on a Mac

On macOS (Apple Silicon, [ADR 0018](/docs/adr/0018-hosts-without-berth-run-a-local-executor/)) there is no Berth and
no systemd, so steps 2 and 7 differ: steps 1 and 3 to 6 are the same, and `install.sh` installs the Apple-silicon
release. `vesta serve` runs as a LaunchAgent of your own user,
`app.getvesta.vesta`, loaded in your GUI session: it runs while you are logged in, and no `sudo` is involved:

```sh
vesta service install
```

launchd has no `~` or `%h`, so `vesta service install` fills the home directory into the plist it embeds (`deploy/app.getvesta.vesta.plist.in`) and runs `launchctl bootstrap`. The agent starts at load and again after a crash or a kill (`KeepAlive`
with `SuccessfulExit` false, so a clean exit stays stopped), waits up to 270 seconds when it is stopped, as
`vesta.service` does (`ExitTimeOut`: serve drains for up to 2 minutes, then stops the engines for up to 2 more), and runs
as `ProcessType` Interactive so launchd does not throttle it as a background job. Its output goes to
`~/.local/state/vesta/serve.log`, which launchd does not rotate and Vesta does not cap yet. To stop it and take it away: `vesta service uninstall`.

After an update, `launchctl kickstart -k gui/$(id -u)/app.getvesta.vesta` restarts it. [Yield](/docs/guides/run-models/#start-and-stop) takes
launchd labels on a Mac.

To try a Mac that is not yours, `scripts/mactrial.sh` makes everything in one folder (`~/vesta-trial`), runs the
verification steps one at a time (the Metal readings against `ioreg` and llama.cpp's own log, Fit, the engine's
lifetime, launchd, optionally the Fleet) and takes it all away again: the LaunchAgents, the ssh key and the Tailscale
key made for the trial, the peer keys. It prints an uninstall checklist first and refuses to start without it
(`scripts/mactrial.sh checklist`); nothing it does needs `sudo`.
