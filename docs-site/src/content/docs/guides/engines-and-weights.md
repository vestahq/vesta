---
title: "Engines and weights"
description: "Where an install fetches weights and engines from: the Hugging Face store, other sources, Nix, archives and Python environments."
sidebar:
  order: 2
editUrl: false
---
`vesta install MODEL` (see [Run models](/docs/guides/run-models/)) fetches two things: the weights, then the engine. This
page is how each is fetched and checked, for when you write your own recipes, mirror weights, or install on a Host
without Docker.

## Weights

Weights are fetched first ([ADR 0010](/docs/adr/0010-llos-fetches-pinned-weights-into-its-store/)).
Each weights entry of the
launch that is not adopted is fetched from Hugging Face into the store, `<store>/<org>/<repo>@<revision>/`, each
file at its path in the repo; `files` are fnmatch patterns (`["Q2_0/*"]`), none for the whole revision. A container
engine profile names the files its recipes read with `weights_files`, Vesta's own (`["${gguf}"]`, a setting that
expands to nothing is dropped); without it a recipe takes the whole revision. Every file
is checked against the hashes Hugging Face lists for the pinned commit as it arrives, an interrupted download
resumes, and a manifest, `.vesta-weights.json`, is written last. The install fails before downloading when the store
lacks the disk: `needs.disk_gb` when the launch says it, else the size Hugging Face lists for the files still to fetch. A gated repo needs a token: `HF_TOKEN`, or the file `huggingface-cli login` writes
(`~/.cache/huggingface/token`). A file already in its place at the right size is hashed instead of downloaded, so
weights already on disk move in with `mv` into their store path and `vesta install`. Adopted directories (`adopted` in
`host.json`) are used as they are: never checked, fetched into or removed; adopt weights that are not files of a
Hugging Face commit, such as a conversion you made yourself.

## Other sources of weights

Hugging Face (`hf`) is the default source ([ADR 0015](/docs/adr/0015-weights-come-from-more-than-the-hub/)). `sources`
in `host.json` orders where the files still missing come from: `hf`, `http`, `peers`, `torrent`; each file comes from the first source
that sends bytes with the listed hash, and a source that fails (down, refused, other bytes) passes it to the next.
`vesta install --source NAME MODEL` uses that one source alone. A source other than Hugging Face needs the revision in the
Cookbook's **weights lock**, `vesta/weights.lock.json`, because a commit pins a file's hash only as Hugging Face lists it:
`vesta cookbook lock MODEL` (or `--all`, the Cookbook's own recipes) writes, while Hugging Face answers, every file of the
pinned revision with its sha256 and the sources the lock may name, and looks the revision up in the public torrent
catalogs ([Pirate Face](https://pirateface.co), [OpenFace](https://openface.co)): a torrent whose file hashes do not
agree with the lock's is left out. Commit the lock with the Cookbook. With a revision in the lock, the install lists
its files from the lock and does not ask Hugging Face for the tree, so it also runs while Hugging Face is down.

- `hf`: Hugging Face (`HF_ENDPOINT`, `HF_TOKEN`), as above.
- `http`: `{"type": "http", "url": "https://mirror/{repo}/{revision}/{path}"}` entries of the lock, written by hand, tried
  in order; no credentials are sent.
- `peers`: the other Hosts of the Fleet. A Host that sets `serve_weights` answers its peers' keys (never a Client's) at
  `/v1/vesta/weights/<org>/<repo>@<revision>/<path>` with the files its store verified; nothing else, adopted
  directories included, is shared.
- `torrent`: the `{"type": "torrent", "magnet": ...}` entries of the lock, downloaded with `aria2c`
  (`torrent.aria2c`, else on PATH) as a subprocess of the daemon, only the files the recipe takes, into `.torrent-staging/` in
  the weights directory; a file moves out of it once its sha256 is the lock's. Download only: `--seed-time=0`, upload
  capped at `torrent.max_upload` (`"256K"`), the swarm and DHT and the magnet's trackers, never a web seed. Peers and
  trackers see this Host's IP address, and aria2c listens on a port in its default range while it runs. It gives up after
  five minutes with no metadata or no bytes. A torrent may lack files of the revision (Pirate Face's leave out dot files
  such as `.gitattributes`): it supplies those it has, and the next source in `sources` the rest.

Without a weights lock entry, `peers`, `http` and `torrent` are left out with that reason. `vesta doctor` reports the
sources set and whether aria2c is there; `vesta cookbook check` warns about the Cookbook's pins the lock lacks.

## Engines

A container launch's image is pulled (`docker pull` of the pinned reference, the one `docker run` is
given) with docker's progress in `install.log` in the launch's run directory, so the first start does not spend its
Ready timeout on a download; the recipe counts as installed while docker has the image or the install said it pulled
it, and `--force` pulls again. `vesta doctor` asks docker's daemon (`docker info`), not only the PATH.

### Nix packages

For a launch built from a Nix package in the Cookbook's flake, `nix/flake.nix` ([ADR
0009](/docs/adr/0009-llos-installs-native-engines-from-nix/)), the launch names the package and pins its store path:

```json
"install": "nix:/nix/store/5n89s7534bd7c8zarvrjyxxdah72cmiw-strata-0.1.40.3",
"nix": {"package": "strata-0_1_40_3-sm86", "prepare": ["${nix}/bin/strata-instance", "--family", "qwen", "..."]},
"command": [".venv/bin/python", "serve/server.py", "--port", "8080"]
```

`vesta install` builds the package on this Host, refuses it when the store path differs from the pin, links the
launch's weights into its run directory (`~/.local/state/vesta/run/<launch id>`), and runs `prepare` there once
(`${nix}` is the store path, in `command` too). What the engine derives from its weights stays in that directory.
`--force` builds and prepares again; a changed `prepare` needs a new install, and changes the launch's pin. After a
change to the package, `vesta cookbook pin ID` writes the new store path into the launch (then re-pin the recipes
that name it), and `vesta cookbook check` reports launches whose package no longer evaluates to their pin.

### Release archives

A Host without Nix (a Mac, [ADR 0018](/docs/adr/0018-hosts-without-berth-run-a-local-executor/)) installs an engine
from a release archive instead. The launch, or the engine profile, pins the archive's URL and sha256 and says it is an
archive:

```json
"install": "archive:https://github.com/ggml-org/llama.cpp/releases/download/b13171/llama-b13171-bin-macos-arm64.tar.gz#sha256=2aabc6be…",
"archive": {"prepare": []},
"command": ["${engine}/llama-b13171/llama-server", "--model", "models/m.gguf", "--port", "18110"]
```

`vesta install` downloads it, refuses it when its sha256 is not the pinned one, unpacks it (a `.tar.gz`; a path or link
that leaves the directory is refused) into `$XDG_DATA_HOME/vesta/engines/<launch id>/<first 12 hex of the sha256>/`,
links the weights into the run directory, runs `archive.prepare` there once (`${engine}` is the unpacked directory, in
`command` too) and writes the mark last. A `command` whose first word is a relative path (`llama-b11182/llama-server`, as
the Registry's Metal launches write it) is found in the unpacked directory; the engine starts in the run directory, so
the weights' paths stay relative to it. A changed archive is a changed pin, so a recipe's proofs of the old build stop
counting, and `--force` does not download an archive again whose directory is already there. The Cookbook example in
`internal/cookbook/testdata/apple` has the Apple cards (`cards/apple/`, `unifiedMemory`, backend `metal`), the llama.cpp
Metal engine profile, the MLX one, the Apple starter's launch and a recipe for each to copy. `vesta cookbook init` on a
Mac writes the Apple cards, the two engine profiles and the starter's launch into the new Cookbook; `vesta init` adds the
starter's recipe for the Mac's card. A Registry
Metal launch whose `install` is a plain `https://...tar.gz#sha256=<hex>` is read as the archive kind. A host launch
whose `install` is a pip or shell hint is not installable by Vesta: `vesta install` refuses it and prints the hint.

### Python environments

An engine that is a Python program (mlx-lm, `mlx_lm server` on MLX weights) installs from a hash-locked environment, the
third kind. The profile or launch carries the whole environment as `python`, and Homebrew and an unpinned `pip install`
are not used, since neither can be part of a pin:

```json
"python": {
  "version": "3.12",
  "lock": ["annotated-doc==0.0.7 ; sys_platform == 'darwin' --hash=sha256:0a30…  --hash=sha256:6bc3…", "…"],
  "prepare": ["mkdir", "-p", "${engine}/hf-hub"]
},
"command": ["${engine}/bin/python", "-m", "mlx_lm", "server", "--model", "model", "--port", "18111"],
"env": {"HF_HUB_OFFLINE": "1", "HF_HUB_CACHE": "${engine}/hf-hub"}
```

`lock` is a requirements file, one requirement per line, each pinned with `==` and carrying the `--hash=sha256:` of every
file it may be installed from (an environment marker may follow the version; an extra, a URL or any option but `--hash`
may not); `uv lock` then `uv export --format requirements-txt --hashes --no-annotate`, joined one requirement to a line, makes one.
`vesta install` writes it to a file and has `uv` (else `python3.<minor>` with its `pip`) build a virtual environment of
`version` under `$XDG_DATA_HOME/vesta/engines/<launch id>/<first 12 hex of the lock's sha256>/` and install exactly the
lock into it with `--require-hashes --no-deps`, building nothing (`--no-build`, `--only-binary :all:`): a file whose hash
differs, or one with no wheel for the Mac, fails the install and leaves no environment. `uv` also fetches the
interpreter when the Mac has none; with `pip` the interpreter must be on `PATH`. The preparation runs as for an
archive, the weights are linked, the mark is written last, and the lock is in the launch's pin: a changed lock is a new
pin, so proofs of the old environment stop counting, and `--force` does not build an environment again that is
already there. The environment is built in a staging directory and renamed into place, so a `command` starts it with
`${engine}/bin/python -m <module>`, not with a script pip wrote into `bin/`. `${engine}` is the environment's directory
in `command` and in `env`.

### Readiness probe

An engine whose `GET /v1/models` does not say when it serves its model names a `ready` probe in its profile or launch:
`{"health": "/health", "model": "default_model", "warm": true}` waits for that path to answer 200 and, with `warm`, for
one one-token `POST /v1/completions` to be answered (an engine that is still loading queues it), and then serves the
model name given (the one Vesta puts in every request it forwards). `mlx_lm server` needs it: it listens before its
model loads and keeps running when the load fails, `/v1/models` lists the Hugging Face cache (an error where there is
none, hence `HF_HUB_CACHE`) and a request that names another model than `default_model` makes it fetch that model from
Hugging Face (hence `HF_HUB_OFFLINE`).

## Disk checks

The install checks the disk where each part lands, and adds the parts that share a filesystem: the weights to fetch in
the store, the preparation in the run directory (`needs.disk_gb` of a launch with `prepare` is what the preparation
writes there, weights not included), and a Nix build in `/nix/store` (8 GiB, or `needs.nix_gb`, when the pinned path
is not in the Nix store yet).

## One-time Nix setup

Once per Host, as root: install Nix with its daemon (`systemctl enable --now nix-daemon`), add `trusted-users = root
&lt;user>` to `/etc/nix/nix.conf` to copy store paths in from another Host (`nix copy --to ssh-ng://&lt;host>`), and for
CUDA engines link the driver's libraries where Nix-built programs look for them, with a `tmpfiles.d` file such as
`/etc/tmpfiles.d/nix-cuda-driver.conf`:

```
d  /run/opengl-driver/lib 0755 root root -
L+ /run/opengl-driver/lib/libcuda.so.1 - - - - /usr/lib/libcuda.so.1
L+ /run/opengl-driver/lib/libcuda.so - - - - /usr/lib/libcuda.so
L+ /run/opengl-driver/lib/libnvidia-ptxjitcompiler.so.1 - - - - /usr/lib/libnvidia-ptxjitcompiler.so.1
L+ /run/opengl-driver/lib/libnvidia-nvvm.so.4 - - - - /usr/lib/libnvidia-nvvm.so.4
L+ /run/opengl-driver/lib/libnvidia-ml.so.1 - - - - /usr/lib/libnvidia-ml.so.1
```

then `systemd-tmpfiles --create`. vesta passes `--extra-experimental-features "nix-command flakes"` itself.

