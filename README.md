<p align="center"><img src="brand/vesta-avatar.svg" width="96" height="96" alt="Vesta logo: a chip with a flame"></p>

# Vesta

Vesta runs local models on your own GPUs. Each machine runs `vesta serve` (a **Host**): it starts and stops inference
engines, serves one OpenAI- and Anthropic-compatible endpoint on port 7700, and records what ran and how fast. Hosts that
register with each other form a **Fleet**, so any Host's endpoint serves every Host's models. `vesta connect` writes the
config of your coding agents (omp, Claude Code, OpenCode, Pi, Codex, Hermes Agent) so they call that endpoint. Games come
first: when a game starts, Vesta gives the GPU up.

Vesta is a personal project, built for and run on its author's machines. Linux with NVIDIA is daily-driven; the table
below says what else runs. The command is `vesta`; the website and documentation are at https://getvesta.app/ and
https://getvesta.app/docs.

## Quick start

What Vesta runs on. This table is the one statement of support; the landing page and the other pages point here.

| Host | Status | Needs |
|---|---|---|
| Linux, NVIDIA | Supported (daily-driven) | Docker with the [NVIDIA container toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html); Nix only for recipes built from Nix |
| macOS, Apple Silicon | Experimental: built and tested in CI, not yet seen answering on a real Mac | Nothing else for llama.cpp (an archive); [`uv`](https://docs.astral.sh/uv/) or `python3.12` and macOS 14 or later for MLX. There is no Berth or Docker |
| Linux, AMD RDNA3 or RDNA4 | Not supported yet | Berth supports the card; Vesta has not been tried on it |
| Linux x86-64 with no supported GPU (Intel, older AMD, none) | Evaluation only | Docker. `vesta init --cpu` runs small models on the CPU, slowly; `vesta try` answers with LFM3 1.7B |
| Windows | Not supported | |

Image and speech-to-text models run as Deployments too, from an engine profile of your own; no recipes ship for them yet.

On Linux with an NVIDIA GPU, Docker and the NVIDIA container toolkit:

```sh
curl -fsSL https://getvesta.app/install.sh | sh   # vesta into ~/.local/bin; sha256 checked; no sudo
vesta init                                        # Registry, Cookbook, Berth, host.json, service; runs vesta doctor
vesta try                                         # installs a model that fits this card, names it, starts it, asks it once
vesta connect claude-code                         # or omp, opencode, pi, codex, hermes, --all
```

`vesta init` asks about the card, the Cookbook and, with Tailscale, the tailnet address; `--yes` asks nothing, and
`vesta init --dry-run` shows what it would write before it does. The **Registries** it fetches are shared git repos of
recipes: the small Vesta Registry of tested first models, read first, and Sybil's, with measured speeds; the **Cookbook** it creates is your own; **Berth** is the separate program that arbitrates
the cards between Deployments; a **Harness** is a coding tool such as Claude Code.

When it works, the endpoint answers on `http://127.0.0.1:7700/v1` and the web UI is at `http://127.0.0.1:7700/ui/`. To
choose the model yourself instead of `vesta try`, and for the steps one by one, see the
[Quick start](https://getvesta.app/docs/start/quick-start/) and
[Set up a Host by hand](https://getvesta.app/docs/start/set-up-a-host-by-hand/).

## Documentation

- **Start:** [Overview](https://getvesta.app/docs/start/overview/) (the words: Host, Fleet, Cookbook, Registry, Berth,
  Harness), [What is a Recipe](https://getvesta.app/docs/start/what-is-a-recipe/),
  [Connect a Harness](https://getvesta.app/docs/start/connect-a-harness/), [FAQ](https://getvesta.app/docs/start/faq/).
- **Guides:** [Run models](https://getvesta.app/docs/guides/run-models/), [Web UI](https://getvesta.app/docs/guides/web-ui/),
  [Join a Fleet](https://getvesta.app/docs/guides/join-a-fleet/), [Pools](https://getvesta.app/docs/guides/pools/),
  [Plans and Roles](https://getvesta.app/docs/guides/plans-and-roles/), [Operate](https://getvesta.app/docs/guides/operate/),
  [Troubleshooting](https://getvesta.app/docs/guides/troubleshooting/), [Uninstall](https://getvesta.app/docs/guides/uninstall/).
- **Reference:** [CLI](https://getvesta.app/docs/reference/cli/), [Settings](https://getvesta.app/docs/reference/settings/),
  [Control API](https://getvesta.app/docs/reference/control-api/).
- **In this repository:** the vocabulary in [CONTEXT.md](CONTEXT.md), the decisions in [docs/adr](docs/adr), and a
  [skill](skills/vesta/SKILL.md) that teaches a coding agent to drive `vesta`.

## Repository

| Path | What it is |
|---|---|
| `cmd/vesta` | The CLI: one file per command group |
| `internal/` | The packages; each has a doc comment (`go doc ./internal/NAME`) |
| `site/` | The landing page, https://getvesta.app/ |
| `docs-site/` | The documentation site, https://getvesta.app/docs |
| `docs/adr/` | Architecture decision records |
| `skills/vesta/` | The agent skill |
| `scripts/` | The checks (`check.sh`, `uicheck.sh`, `docscheck.sh`), the release and deploy scripts |

To work on Vesta, read [CONTRIBUTING.md](CONTRIBUTING.md); to look after the site, [docs/maintaining.md](docs/maintaining.md).
A security problem goes by [SECURITY.md](SECURITY.md), not in an issue.

## License

[MIT](LICENSE).
