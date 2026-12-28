---
title: "Install Vesta with an agent"
description: "A prompt that has your coding agent install Vesta on this machine, and the steps, questions, checks and fixes the agent follows."
sidebar:
  order: 3
editUrl: false
---
A coding agent (Claude Code, Codex, omp, Cursor, …) can install Vesta for you: it runs the same commands as the
[Quick start](/docs/start/quick-start/), asks you the few things only you know, and stops at anything that needs `sudo`.

## For you: the prompt

Open your agent in a terminal on the machine with the GPU, as your own user, and paste:

```text
Install Vesta on this machine. Follow https://getvesta.app/docs/start/install-with-an-agent.md step by step:
ask me what it says to ask, run no sudo (show me those commands instead), and tell me at the end what you set up.
```

Expect a download of 1 to 20 GiB for the first model, and two or three questions. A command that needs `sudo` (installing
Docker or the NVIDIA container toolkit) is shown to you to run yourself.

## For the agent

You are installing Vesta, a control plane for local AI models, on the machine you run on, for the person you are
talking to. Do the steps in order; each ends on a check. Every command below exists with the flags shown; `vesta help
COMMAND` prints any command's flags, and a step that is not on this page is a question for the person, not a guess.

Ground rules for the whole install:

- **Run as the user.** Nothing here needs `sudo`, and you never run it. When a fix needs root, show the person the
  exact command, ask them to run it, and wait.
- **Ask before you edit a file Vesta does not own**: a shell profile (`~/.bashrc`, `~/.zshrc`), anything under `/etc`,
  a Harness config by hand. Vesta writes its own files (`~/.config/vesta`, `~/.local/share/vesta`,
  `~/.local/state/vesta`, `~/vesta-cookbook`, the `vesta` section of each Harness config); those are fine.
- **Keys stay unprinted.** `~/.config/vesta/keys/`, `~/.config/vesta/*.settings.json` and the Harness configs hold
  keys: check them with `vesta clients check`, and read a key into a variable when a `curl` needs it, never to the
  screen.
- **Leave a running Vesta alone.** If step 1 finds one, stop and ask what the person wants: never reinstall over it,
  restart its service, or stop its models (`vesta down`, `vesta free`).

### 1. Look at the machine

These only read:

```sh
uname -sm                                     # Linux x86_64 or aarch64, or Darwin arm64
nvidia-smi -L                                 # Linux: the NVIDIA cards, if any
docker info --format '{{json .Runtimes}}'     # Linux: Docker answers as this user, and lists "nvidia" with the toolkit
systemctl --user is-system-running            # Linux: a user session the service can run in (running or degraded)
command -v vesta && vesta version             # a Vesta already installed?
command -v vesta && vesta ps                  # ... and running? (exit 0 means its vesta serve answers)
for h in omp claude opencode pi codex hermes; do command -v $h; done   # the Harnesses on PATH
```

Pick the path from what you found:

| Machine | Path |
|---|---|
| Linux, `nvidia-smi` lists a card | GPU Host: `vesta init --yes` |
| Darwin arm64 (Apple Silicon) | Mac Host: `vesta init --yes` (no Docker needed; experimental) |
| Linux, no NVIDIA card (CPU only, Intel, AMD) | CPU evaluation Host: `vesta init --yes --cpu` (slow; needs Docker) |
| Windows, WSL, Intel Mac, anything else | Not supported: tell the person and stop |

**Done when** you know the path, which Harnesses are installed, and that no Vesta is running here (or the person said
what to do about the one that is).

### 2. Ask the person

Ask these together, once, with the defaults you would take:

1. **Is this the machine that should run the models?** Vesta runs on the machine with the GPU. If the person means
   another machine, stop: you must run there.
2. **Which coding tools should use it?** Offer the Harnesses you found (`omp`, `claude` is `claude-code`, `opencode`,
   `pi`, `codex`, `hermes`). Default: all of them. Connecting one adds a `vesta` provider, profile or settings file
   beside its own setup; the tool keeps working as before, the one you run in included.
3. **Which model?** Default: `vesta try` picks a tested model that fits the card and answers at 20 tok/s or more. If they
   want to choose, show them `vesta models` after step 4 (bigger models are smarter, slower, and a bigger download).
4. **Only when step 1 found something to fix as root** (no Docker access, no NVIDIA container toolkit): ask them to run
   the fix, from the table in [When a step fails](#when-a-step-fails).

End your turn with these questions and wait for the answers. **Done when** the person has answered, or said to take the
defaults (or told you up front not to ask).

### 3. Install the binary

```sh
curl -fsSL https://getvesta.app/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"          # for this shell; the script says how to make it permanent
vesta version
```

It installs `vesta` into `~/.local/bin` after checking its sha256, without `sudo`. `VESTA_BIN_DIR=DIR` installs into
`DIR` instead; it is the only variable that moves the binary (the script refuses `INSTALL_DIR`). If the script says
`~/.local/bin` is not on `PATH`, ask the person before adding its `export` line to their shell profile.

**Done when** `vesta version` prints a version.

### 4. Set up the Host

```sh
vesta init --yes                              # add --cpu on a CPU evaluation Host
```

`--yes` asks nothing and takes every default: the card it detects, the Cookbook in `~/vesta-cookbook`, the machine's
hostname as the Host's name. Without `--yes` it asks on stdin, which an agent's shell may never answer. Other flags, only
when the person asked: `--card ID`, `--name NAME`, `--cookbook DIR`. `vesta init --dry-run --yes` prints what it would
write and run, if the person wants to see that first.

It fetches the Registries, creates the Cookbook (a git repo), installs Berth (Linux GPU Host), writes
`~/.config/vesta/host.json`, starts the user service and runs `vesta doctor`. When a check blocks, it writes nothing,
prints the finding and the fix, and exits 1: fix it (see [When a step fails](#when-a-step-fails)) and run the same
command again. It is safe to run again; a second run repairs what is missing.

No systemd user session (`systemctl --user` failed in step 1: a container, WSL, `su`): add `--no-service`, then start
the server yourself and tell the person it stops when this shell does:

```sh
vesta init --yes --no-service                 # with --cpu where it applies
mkdir -p ~/.local/state/vesta && nohup vesta serve >~/.local/state/vesta/serve.log 2>&1 </dev/null &
```

**Done when** `vesta doctor` exits 0. `vesta doctor --json` prints `{"ok": …, "blocking": [], "to_fix": [], "passed":
[]}`, each finding with its `check`, `message` and `fix`. Findings under `to_fix` are warnings: report them, they do not
stop the install.

### 5. Start a first model

```sh
vesta try                                     # or: vesta try RECIPE, with a recipe id the person chose from vesta models
```

It picks a model that fits (or takes the one named), downloads it, gives it an alias, starts it and sends it one
question. A download takes minutes; give the command a long timeout (30 minutes) and let it run. `vesta try --json`
prints `{"recipe", "alias", "answer", "tokens", "seconds", "tps"}`. On a CPU evaluation Host the first answer can take
minutes.

**Done when** it exits 0 and prints the model's answer.

### 6. Connect the coding tools

```sh
vesta connect --test claude-code codex        # the Harnesses the person chose; no names: every one on PATH
```

For each Harness it registers a Client with its own key, writes the `vesta` section of the Harness's config, checks it,
sends one request with that key (`--test`) and prints the command that starts the tool with Vesta (`claude --settings
~/.config/vesta/claude-code.settings.json`, `codex --profile vesta`). For anything else, `vesta connect other` makes a
key and prints the base URL, the key file and a `curl` that calls the model.

**Done when** each Harness's `test:` line shows an answer.

### 7. Report

Tell the person, in a few lines: the model and its alias, the endpoint (`http://127.0.0.1:7700/v1`), the command that
starts each tool with Vesta, and anything left for them (a warning from `vesta doctor`, the `PATH` line, `vesta serve`
started by hand). The web UI is at `http://127.0.0.1:7700/ui/`; `vesta ui pair browser` prints a one-time link to open
it.

## When a step fails

Every `vesta` error ends with the next step to run; do that rather than guess. `vesta doctor` names its findings by check;
the [Troubleshooting](/docs/guides/troubleshooting/) page explains each one. The common ones on a first install:

| What you see | Who acts | What to do |
|---|---|---|
| `install.sh: no vesta release for …` | stop | The OS or CPU is not supported; tell the person |
| `install.sh: cannot create …` / `cannot write to …` | agent | `VESTA_BIN_DIR` to a directory the user owns, such as `$HOME/bin` |
| `fail gpu` on a machine with no NVIDIA card | agent | `vesta init --yes --cpu`, after telling the person it is for trying Vesta, slowly |
| `fail gpu` with an NVIDIA card | person | `nvidia-smi` must work first: install or repair the driver, maybe reboot |
| `fail docker`: the daemon does not answer, or permission denied | person | Install Docker, then `sudo usermod -aG docker $USER` and log in again |
| `fail docker`: no NVIDIA runtime | person | `sudo apt install nvidia-container-toolkit && sudo nvidia-ctk runtime configure --runtime=docker && sudo systemctl restart docker` (Ubuntu; other distros: the [NVIDIA guide](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html)) |
| `fail user session` | agent | `--no-service` and `vesta serve` by hand (step 4); over SSH, `export XDG_RUNTIME_DIR=/run/user/$(id -u)` first may fix it |
| `warn linger` | person | Optional: `sudo loginctl enable-linger $USER` keeps Vesta running after logout |
| `fail port` | person | Something else holds port 7700: ask what it is; if it is another Vesta, stop |
| `warn PATH` | person | Ask before adding the `export PATH` line to their shell profile |
| `no vesta serve answers on …control.sock` | agent | The server is not running: `vesta service status`, or start `vesta serve` as in step 4 when there is no service |
| `vesta try` fails during the download | agent | Run it again: it resumes |
| `vesta try` finds no model that fits | person | Show `vesta models`; ask which to install, then `vesta try RECIPE` |
| `vesta up` refused (`no-room`, `card-contested`, `oom`) | person | Something else uses the card's memory; show `nvidia-smi` and ask before stopping anything |
| `vesta connect`: a Harness is not installed | agent | It is skipped; install nothing unasked |

What never to do, even when it would make a step pass: run `sudo`; edit `/etc`, a shell profile or a Harness config
without asking; `vesta free`, `vesta down` or `vesta service uninstall`; delete `~/.config/vesta` or the Cookbook; install
over a running Vesta.

To drive Vesta after the install (start and stop models, check what runs), load the [vesta agent
skill](/docs/agents/skill/).
