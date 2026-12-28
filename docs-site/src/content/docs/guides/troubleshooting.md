---
title: "Troubleshooting"
description: "What each vesta doctor finding means and the command that fixes it."
sidebar:
  order: 11
editUrl: false
---
`vesta doctor` prints findings in three groups: `fail` (blocking), `warn` (good to fix) and `ok`, each as
`LEVEL CHECK: message` and, when there is one, the command that fixes it. This page is keyed by `CHECK`, the word after the
level. Vesta never runs `sudo`: a fix that needs it is printed for you to run. `vesta doctor --deep` also starts a
container to prove Docker can use the card. `vesta host check` is the same command. The summary line reads `N blocking, N to fix, N ok`; the command exits 1 only
when something blocks, and then ends with `vesta: doctor: N blocking`.

## gpu

`fail gpu`: no GPU can be read, or the card is not one Berth runs. Vesta supports NVIDIA cards on Linux: install the
driver until `nvidia-smi` works. AMD RDNA3 and RDNA4 are not supported yet. Intel, older AMD and CPU-only machines can try
Vesta as a CPU evaluation Host: `vesta init --cpu` (see `evaluation`). On a machine that is not the Host (a
laptop you only run `vesta` commands on), name the card in `host.json` and use `--host`.

## evaluation

`ok evaluation`: every card in `host.json` is the machine's CPU, so this is a CPU evaluation Host
([ADR 0019](/docs/adr/0019-a-cpu-only-linux-host-is-an-evaluation-host/)): the local executor starts the Registry's CPU
recipes in Docker with no GPU, `vesta try` answers with LFM3 1.7B (the Registry's CPU proof of it measured 49.6 tok/s), and
the web UI labels the Host "CPU evaluation". It is for trying Vesta; for daily use, run it on a machine with a supported
card. `warn executor` on a Mac: a container recipe cannot start there (Docker on a Mac has no Metal).

## card

`fail card`: `cards` in `host.json` names another card than the machine has, so every fit and model list answers for the
wrong one. Edit `cards` to the id `doctor` prints. `warn card`: the card is not in the Catalog; add a card file to your
Cookbook's `cards/`. `warn apple card`: `cards` is not this Mac's chip and memory; put the id `doctor` prints there
(a Mac needs no card file), or run `vesta init` again.

## nvidia driver

The driver's kernel module and its libraries have different versions (after an update, before a reboot), or `nvidia-smi`
fails. Reboot, or reload the module; `nvidia-smi` must work before anything else here does.

## docker and docker gpu

`docker` fails when the daemon does not answer or your user may not use it (`sudo usermod -aG docker $USER`, then log in
again), or when Docker has no NVIDIA runtime: install the NVIDIA container toolkit and run `sudo nvidia-ctk runtime
configure --runtime=docker && sudo systemctl restart docker`. `docker gpu` fails when a container started with `--gpus
all` cannot see the card; that finding comes from `vesta doctor --deep`.

## berth binary and berth socket

`berth binary`: Berth is not installed or not on the path `host.json` names: `vesta berth install`. `berth socket`: nothing
answers at Berth's socket: `systemctl --user start berthd`, and `vesta berth install` if the unit is not there.
`berth gpu` is Berth's own inventory failing: it names the same causes as `gpu`. A Host with `"executor": "local"` has no
Berth and skips these.

## user session and linger

`user session` fails when `systemctl --user` does not answer (a bare `su`, a container, a session without a bus): log in
properly, or over SSH run `export XDG_RUNTIME_DIR=/run/user/$(id -u)`. `warn linger`: `vesta` and `berthd` stop at logout;
`loginctl enable-linger $USER` keeps them running.

## port

`fail port`: another program holds a port in `listen` (7700 by default; the web UI is on it too). Stop it or change
`listen` in `host.json`. The same program being `vesta serve` is fine and reported as `ok`.

## PATH

`vesta` is installed in a directory your shell does not search, `~/.local/bin` usually. Add it in your shell profile:
`export PATH="$HOME/.local/bin:$PATH"`. The service uses its own path and is not affected.

## cards, registry and host.json

`fail cards`: a card id in `host.json` is not in the Catalog. `fail registry`: the directory has no `cards/`: `registry`
must be the clone's `registry/` subdirectory (`~/.local/share/vesta/registry` by default). `fail host.json` says which
line of the file does not parse or which key is unknown (see [host.json](/docs/reference/settings/#hostjson)). `vesta cookbook check` does the
same for the Cookbook.

## store and adopted

`fail store`: the weights directory cannot be created or written. `warn store` is low disk space: a model takes 20 to
140 GiB. Set `store` in `host.json` to a bigger disk. `fail adopted`: a path in `adopted` is not a directory.

## images

`warn images`: Registry recipes of your card use a container image outside `images.allow`. Start one recipe with
`vesta up --allow-image`, or add the repository to `images.allow` if you trust it.

## lab, nix and weights source

`warn lab`: no `python3` or no `lab/lab.py` beside the Registry; only `vesta prove` needs them. `nix`: a recipe built
from a Nix package needs Nix. `weights source torrent` and `weights source peers`: the source is on in `host.json` but
`aria2c` is missing or the lock has no entry; the next source is used.

## apple card and yield

On a Mac, `apple card`: `cards` in `host.json` lacks the card id this Mac maps to (`doctor` prints it); `vesta cookbook init` on a
Mac writes the Apple cards into a new Cookbook. `yield`: a launchd job you listed in `yield` has `KeepAlive` and would take the card back.

If a finding is missing here or its fix did not work, `vesta doctor --json` prints the same findings for an issue at
[github.com/vestahq/vesta](https://github.com/vestahq/vesta/issues).
