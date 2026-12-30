---
title: "Cookbook files and engine profiles"
description: "The files a Cookbook holds, their shapes, and how engine profiles and API keys work."
sidebar:
  order: 4
  label: "Cookbook files"
editUrl: false
---
## Cookbook files

The Cookbook (a git repo in the Registry's layout) holds `cards/`, `engines/` (engine profiles and frozen launches),
`launches/`, `recipes/`, `drafts/`, `models.json` and `nix/flake.nix`; Vesta's own files are in `vesta/`. Every file
is optional (a missing one is empty) and `vesta cookbook check` validates what it loads. Shapes below are what
`internal/cookbook` reads:

| File | Shape | What it sets |
| --- | --- | --- |
| `aliases.json` | `{"<alias>": "<recipe id>"}` | each Alias and the recipe it means, `<card>/<stem>`; the recipe must exist |
| `weights.lock.json` | `{"<org/repo@rev>": {"files": [{"path", "size", "sha256"}], "sources": [{"type": "torrent", "magnet", "infohash_v1", "infohash_v2", "via"} or {"type": "http", "url"}]}}` | the hashes of every file of a pinned revision and the places other than Hugging Face it can be had from; written by `vesta cookbook lock`, see [Install a recipe](/docs/guides/run-models/#install-a-recipe) |
| `dialects.json` | `{"<launch or engine profile id>": "<dialect>"}` | the Dialect each engine is spoken to in, keyed by the recipe's `engine` before the `@` |
| `default.json` | `{"alias": "<alias>"}` | the Default alias; must be an Alias |
| `groups.json` | `{"<group>": {"members": [<alias or recipe>, ...], "headroom_mib": 1024}}` | the Deployments that may stay loaded on one card together; `headroom_mib` is optional (see [Groups](/docs/guides/groups/)) |
| `pools.json` | `{"<pool>": [<member>, ...]}` or `{"<pool>": {"members": [...], "reserve": true, "strategies": ["step"], "min_verdicts": 5, "unknown": "keep"}}` | each Pool's members in order: an Alias as a string, a Provider's model as `{"plan", "model", "surplus"}`; `strategies` takes `step` or `step?`, and `order` or `fleet` (see [Pools](/docs/guides/pools/)) |
| `plans.json` | `{"<plan>": {"provider", "kind", "models", "harnesses", "quota": {"limit", "days"}, "ceiling": {"limit"}}}` | each Plan (see [Plans](/docs/guides/plans-and-roles/#plans)); no keys |
| `roles.json` | `{"<harness>": {"<role>": "<pool>"}}` | the Roles claimed per Harness (omp, claude-code, codex), each pointing at a Pool (see [Roles](/docs/guides/plans-and-roles/#roles)) |
| `pace.json` | `{"margin", "stale_after", "ceiling", "reserve", "reserve_release"}`, all optional | the Pace thresholds (see [Pace](/docs/reference/settings/#pace-pacejson)) |
| `exams/<name>/bars.json` | `{"roles": {"<role>": {"completion", "silent_stops"}}}`, both optional | the Roles an Exam is the evidence for and the bar of each (see [Bars](/docs/guides/exams/#bars-what-a-pool-member-must-show)) |
| `auditions/<role>/<provider>_<model>.json` | `{"role", "candidate", "reference", "n", "win", "tie", "loss", "groups", "median_s", "cost_usd", "unpriced", "stale"}` | written by `vesta audition save`; the saved summary of one Audition (see [Auditions](/docs/guides/auditions/)) |

`aliases.json` maps each name to a recipe id (`<card>/<stem>`: the recipe's file under `recipes/` or `drafts/`, or a
Registry recipe), so an Alias means the same on every Host; a Host serves only the Aliases whose recipe targets one of
its cards:

```json
{
  "inkling": "rtx-5090-32gb/inkling-2-mini.basalt.256k",
  "qwen": "rtx-3090-24gb/qwen3.8-27b.vllm.150k"
}
```

`dialects.json` names, for each engine profile or frozen launch (the `engine` of a recipe up to its `@<pin>`), how that
engine takes reasoning effort and token limits: `basalt`, `llamacpp-inkling`, `llamacpp-qwen4`, `tabbyapi` (an
`enable_thinking` switch in `chat_template_kwargs`, which `mlx_lm server` reads per request for a Qwen3 template),
`vllm-qwen3`, `none` (the engine has no chat template, a classifier) or `passthrough` (the request goes to the engine as
the client sent it); a name Vesta does not have fails `vesta cookbook check`. A launch with no entry needs none to run:
it gets the built-in default of its engine (`tabbyapi` and `basalt` launches; engines that serve models with different
chat templates, such as llama.cpp and vLLM, have none), else `passthrough`, so a Registry recipe answers with no
Cookbook edit. `vesta cookbook check` warns (check `dialect`, not an error) for each launch of the Cookbook's own recipes
and of the recipes an alias names that ends up `passthrough`, because reasoning effort is then not translated; an entry
in the Cookbook always wins over the built-in default:

```json
{
  "basalt-inkling-2-mini-nvfp4-q8-rtx-5090-32gb": "basalt",
  "llama.cpp-b12977-qwen4": "llamacpp-qwen4",
  "oculus-0.1.0-oculus-v2.0-multilingual-rtx-3090-24gb": "none"
}
```

A container launch may name a `cache` path; Vesta mounts `~/.local/state/vesta/cache/<launch id>` there read-write and
keeps it across starts. The vLLM launch of `qwen` needs it: a cold start compiles for about 11 minutes, a warm one
takes about a minute.

## Engine profiles

The Cookbook's engine profiles are in `engines/`: the Registry's format, with `defaults` that a recipe's `set`
overrides. Basalt (the author's self-built llama.cpp, see the [glossary](/docs/concepts/glossary/#native-engine-profile)) runs natively, so its profiles are native engine profiles (`kind: host` with `${setting}` in
`command`), Vesta's own extension; their Drafts cannot be published until the Registry's `lab.py` renders native
engine profiles. `vesta cookbook render NAME` prints the launch a recipe runs, and `vesta cookbook pin ID` the pin a
recipe's `engine` names. A profile's cache directory is `~/.local/state/vesta/cache/<profile id>`. A container engine
profile takes a LoRA adapter when it names `adapter_at`, where the adapter's weights are mounted, and `adapter_args`,
appended when a recipe has an `adapter` (`{"weights": "org/repo@<revision>", "path": "<file>"}`), with `${adapter}` the
adapter's path in the container. Both are Vesta's own extensions, as is the recipe's `adapter`; native engine profiles
and frozen launches take no adapter.

### Image and speech-to-text engines

A profile or frozen launch may declare a `capability`, Vesta's own field and not part of the launch's pin: `"image"`
(served on `POST /v1/images/generations`) or `"transcribe"` (served on `POST /v1/audio/transcriptions`). Without one, a
model is chat when its Dialect honours an effort level, and is otherwise not classified (embeddings, rerank,
classification). A model with a `capability` is served only on its own route, is not a chat model (no Harness section
lists it) and cannot share a Pool with models of another Capability (`vesta cookbook check` refuses the Pool). Only
`image` and `transcribe` exist; text to speech is not served.

Engines such as stable-diffusion.cpp's and whisper.cpp's servers have no `/v1/models`, so the profile names a `ready`
probe (`{"health": "/health", "model": "<name>"}`: Vesta waits for the health path to answer 200 and serves `model`),
and the engine's own route must be the one the endpoint forwards to (whisper.cpp's `--inference-path
/v1/audio/transcriptions`). A transcription Deployment is one speech model, an image Deployment one checkpoint with its
other files pinned in the same recipe. They are Deployments like the others: a Host runs one at a time (see the
[glossary](/docs/concepts/glossary/#deployment)), so a request for one stops the model that holds the card.

A profile or frozen launch that names an `api_key` makes Vesta start its engine with a key of its own. Without one the
engine listens on loopback with no key, so any local process, or a web page in the Host's browser, can talk to it
directly and skip the Clients' keys and the telemetry. Vesta makes a new random key (256 bits, hex) at every start, tells
the engine to require it the way the profile says, and sends it as `Authorization: Bearer` in the readiness probe and in
every request the endpoint forwards; the key lives in the process and in 0600 files, never in the control API or on a
command line. The field is Vesta's own and is not part of a launch's pin:

- `args` are appended to the engine's arguments (a container's `args`, a native profile's `command`); `${key_file}` in
  them is the path of the key file, a line holding the key: in the run directory for a native engine, and for a
  container `file_at`, where Vesta mounts the file read-only (an absolute path, required with `${key_file}`).
- `env` lists the environment variables that get the key: a native engine inherits them, a container gets them from a
  0600 env file (`docker run --env-file`).

What each engine takes, as the profiles in the Cookbook would name it:

| Engine | Profile `api_key` | Notes |
|---|---|---|
| Basalt (native) | `{"args": ["--api-key-file", "${key_file}"]}` | Requires the key on `/v1/*` (first line of the file). Since Basalt 0.5.5. |
| llama.cpp (container) | `{"args": ["--api-key-file", "${key_file}"], "file_at": "/run/vesta/api.key"}`, or `{"env": ["LLAMA_API_KEY"]}` | The inference routes need the key (`/health` stays open). The image runs as root, so it reads the 0600 file; `env` is the alternative. |
| vLLM (container) | `{"env": ["VLLM_API_KEY"]}` | `--api-key` takes the key itself, so use the variable. vLLM gates only `/v1`, `/v2`, `/inference` and `/cohere`: `/invocations`, `/score`, `/pooling`, `/classify`, `/tokenize` and `/metrics` stay open. |
| Strata (native) | `{"env": ["STRATA_API_KEY"]}` | Requires the key on `/v1/*`, on the status endpoints and on every POST. |
| SGLang | none | `--api-key` takes the key as an argument, which would put it on the command line, so Vesta does not support it yet. |
| Oculus | none | Unknown: its image has no documentation to read. |
