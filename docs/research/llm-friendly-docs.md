# Installing Vesta with a coding agent: what getvesta.app gave an agent (2026-12-28)

Most people will install Vesta by asking a coding agent to do it ("install Vesta from getvesta.app"). This is what an
agent met on getvesta.app and in the CLI before the change that added `llms.txt`, Markdown pages and
[Install Vesta with an agent](https://getvesta.app/docs/start/install-with-an-agent/), and what a cheap agent did
with it, before and after, in a throwaway container.

## The site, as an agent fetches it

| URL | Before | After |
|---|---|---|
| `getvesta.app/llms.txt` | 200, `text/html`, 63.8 KB: the landing page. Pages has no root `404.html`, so it answers every missing path with the landing page and a 200 (`/robots.txt` too); an agent reads that as the file it asked for | the docs' `llms.txt`, copied to the root by `assemble.mjs`; a root `404.html` (the docs' own) ends the false 200s |
| `getvesta.app/docs/llms.txt`, `llms-full.txt` | 404 | built from the docs' content collection at build time (`docs-site/scripts/llms.mjs`, routes in `docs-site/src/pages`), so they cannot drift from the HTML pages |
| a page as Markdown (`/docs/start/quick-start.md`) | 404 | every page, `# title`, the description as a quote, the body; site links rewritten to absolute `.md` URLs, screenshots to `![alt](url)` |
| `/docs/start/quick-start/` | 48.7 KB of HTML, 15 `<script>` tags, about 5.9 K characters of text with the sidebar and nav | unchanged; its Markdown is 4.7 KB |
| `getvesta.app/` | 63.8 KB: a 2 KB design comment first, then 24 KB of inline CSS, about 8.7 K characters of text | an agent note before the design comment and a `<link rel="alternate">` to `llms.txt`; "Install with an agent" under the hero |
| `getvesta.app/docs/skills/vesta/SKILL.md` | 200, the raw skill | unchanged; the skill now sends an install task to the install page |

An agent reads a page one of two ways. Claude Code's `WebFetch` hands the HTML, turned to Markdown, to a small model
with a question and returns its summary: on the landing page that summary said the page "doesn't list other packages
... points to the Quick start", and the agent read no docs page at all. An agent that uses `curl` gets the raw HTML and
reads the first few KB (the design comment and the CSS) or greps it. Neither way reaches a link an agent does not know
is meant for it, which is why the landing now opens with a comment addressed to agents.

`llms-full.txt` is 322 KB, every page above Optional (the ADRs are left out): too long for most fetch tools in one
read, which is why `llms.txt` names the install page above its lists.

## The CLI, run by an agent

| Step | Non-interactive? | Machine-readable? | Notes |
|---|---|---|---|
| `install.sh` | yes | exit status; one line per step on stderr | reads `VESTA_BIN_DIR`, `VESTA_VERSION`, `VESTA_BASE_URL`. **`INSTALL_DIR` was ignored silently**, so `INSTALL_DIR=/tmp/x sh install.sh` installed into `~/.local/bin` over the real binary (what overwrote a real Host's `vesta` in an earlier test). Now it stops before writing anything and names `VESTA_BIN_DIR`; `BIN_DIR` too |
| `vesta init` | `--yes` takes every default; without it, prompts read stdin and an empty line or EOF is the default | no `--json` (refused, exit 2); exit 1 with the findings printed when a check blocks, nothing written | `--dry-run`, `--cpu`, `--no-service`, `--card`, `--name`, `--cookbook` cover every question. An agent's shell that keeps stdin open would hang at the first prompt without `--yes` |
| `vesta doctor` | yes | `--json`: `{ok, blocking, to_fix, passed}`; exit 1 only when something blocks | |
| `vesta try` | yes | `--json`: `{recipe, alias, answer, tokens, seconds, tps}` | no `--dry-run` (an agent tried it); `vesta suggest` and `vesta fit` are the previews |
| `vesta connect` | yes, no prompts | `--json` | `--test` sent `max_tokens: 64`, so a model that thinks first answered "(an empty answer)"; it now sends `vesta try`'s 400 and shows the reasoning when that is all there is |
| any command without a daemon | | | said "First time: vesta service install", which fails on a machine without systemd; it now also names `vesta serve` started by hand |

Exit statuses are uniform (`0`, `1` failed, `2` usage), every error ends with the next command, and `vesta help COMMAND`
prints the flags, which is what the agent fell back on when it had read no docs.

## The test

A fresh `ubuntu:24.04` container, privileged for its own Docker daemon (as `scripts/onboarding-smoke.sh` does), a user
with an empty home, in the `docker` group, no `sudo` rights, no systemd. Claude Code 2.1.358 with Haiku
(`claude -p --dangerously-skip-permissions`), prompt: "Install Vesta from URL and set it up for this machine". The
privileged container also shows the host's `/dev/nvidia*` and `/proc/driver/nvidia` but has no `nvidia-smi` and no
NVIDIA runtime, so the agent saw "an NVIDIA driver, but no usable GPU". "Before" was the live getvesta.app; "after" the
branch's landing and docs, assembled and served over http with every `https://getvesta.app` rewritten to that server
(the release itself came from GitHub, v0.1.1). A second turn gave the person's answer: "Yes, this machine. Connect
Claude Code. Take the default model. Go ahead and finish the install."

### Before (live site), one turn, 16 tool calls, 3 min

- Fetched the landing page with `WebFetch`; read no docs page. Worked from `install.sh`'s header and `--help`.
- Ran `install.sh`, then `vesta init --cpu --dry-run --yes`, then `--no-service` after the dry run named it, then the real
  init: right first time, from the CLI's own messages.
- Invented `vesta try --dry-run` (usage error) and `vesta list` (unknown command).
- Started `vesta serve` by hand, ran `vesta try`: LFM3 1.7B answered at about 18 tok/s.
- Did not connect any tool: it looked for `vesta clients sync`, feared rewriting the config of the Claude Code it ran
  in, and left it as a question. Asked nothing up front.

### After, first build (the install page linked from the hero and the Quick start only)

- Used `curl` on the landing page, grepped its links, saw "Install with an agent" and passed it by as meant for a
  person; read the Quick start's HTML and `install.sh`. Never fetched `llms.txt`.
- Same install path as before, without the invented commands; it again asked nothing up front and left the Harness as
  a question.
- Second turn: `vesta connect claude-code --force --test` printed "(an empty answer)" (the 64-token budget above);
  to debug it the agent printed `claude-code.settings.json`, key included, and appended the `PATH` line to `~/.bashrc`
  (the person had said "go ahead and finish").

What changed after it: the comment for agents at the top of the landing page, a `<link rel="alternate">` to
`llms.txt`, a Quick start sentence that says an agent follows the install page, `connect --test`'s budget, and the
install page's warning that settings files and Harness configs hold keys too.

### After, second build (the agent comment on the landing page)

- `curl … | head -c 4000` of the landing page met the comment first, and the agent's next call was
  `curl …/docs/start/install-with-an-agent.md`. It then ran step 1's checks as written, `install.sh`, `vesta init
  --dry-run --yes --cpu --no-service`, the real init, `vesta serve` by hand, `vesta try` and `vesta connect --test
  claude-code`: no invented command, no `sudo`, no profile edit, 21 tool calls over two turns.
- It did not ask the page's questions: in a one-shot session it took the defaults and went on.
- `--test` printed "(an empty answer)" (the release under test, v0.1.1, has the 64-token budget); to look into it the
  agent `cat` the head of `claude-code.settings.json`, key included.

Then: "End your turn with these questions and wait for the answers" at the end of step 2, and "Keys stay unprinted" as
a ground rule rather than a sentence in step 6.

### After, final build

- Turn 1, 4 tool calls in 19 s: landing page, the install page, step 1's checks, then it stopped with four questions
  (CPU evaluation Host or not, which tools, which model, `nohup vesta serve` without systemd) and what it found: no
  NVIDIA runtime, Docker usable, no systemd, port free, only `claude` installed.
- Turn 2, 14 tool calls in 10.5 min (most of it the 1 GiB download and the CPU's first answer): `install.sh`, `vesta
  init --dry-run`, `vesta init --yes --cpu --no-service`, `vesta serve` by hand, `vesta try --json` in the background,
  `vesta connect --test claude-code`, `vesta clients check`. No invented command, no `sudo`, no edit outside Vesta's
  files, no key in the transcript (it read the key into a variable for its own `curl`).
- Its report: the model and its speed, the endpoint, `claude --settings …`, the `PATH` line for the person to add,
  that `vesta serve` stops at reboot, the Cookbook's git identity, and the web UI's pairing command.
- What still went wrong, both from the release it installed: `vesta connect --test` answered "(an empty answer)" (fixed
  on this branch, ships with the next release), and `vesta init` printed one transient "docker does not answer" warning
  that `vesta doctor` cleared a minute later.

## Left for the owner

- `install.sh` refuses `INSTALL_DIR` and `BIN_DIR` instead of honouring them: one variable name stays the contract,
  and a guess can no longer install over `~/.local/bin`. Honouring `INSTALL_DIR` as a synonym is the other choice.
- The root `404.html` changes what every missing path on getvesta.app answers (a 404 instead of the landing page with a
  200). A deploy publishes it with the rest.
- `llms-full.txt` at 322 KB is the whole manual; a shorter one (Start and Reference only) would fit a fetch tool in one
  read.
