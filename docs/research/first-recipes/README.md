# First recipes of the Vesta Registry: candidates and run sheet

Prepared for Kata `rre6` (ADR 0025). Nothing here was run on a real card. Candidates were chosen by running
`vesta suggest` (the build of this branch, defaults: 15 % reserve, 20 tok/s, 8 GiB, chat and tools) over a throwaway
`host.json` whose card is each class's reference card and whose Registry is Sybil's at `c15240e` (2026-12-31), no
daemon, no engine started. Sizes came from Hugging Face; the speeds are Sybil's proofs on other cards.

## Finding: Sybil's own recipes qualify for only 3 of 8 reference cards

| Reference card | Recipes Sybil has for it | `vesta suggest` today |
|---|---|---|
| `x86-64-avx2-cpu` | 2 | picks `lfm2.5-2.6b.llama.cpp.8k` (idx 8, 38 tok/s) |
| `apple-m6-16gb` | 1 | picks `inkling-2-mini.llama.cpp.64k.ora24` (32 tok/s) |
| `apple-m6-24gb` (no card file) | 0 | picks the same recipe, through the same-chip rule (`AdoptHostCards`) |
| `rtx-3060-12gb` | 14 | picks `gemma-4-12b.tabbyapi.64k`, `qwen3.5-9b.tabbyapi.128k` |
| `rtx-4060-ti-16gb` | 8 | nothing: closest `qwen3.5-9b.tabbyapi.128k` downloads 8.4 GiB (budget 8.0) |
| `rtx-3090-24gb` | 38 | nothing: closest 10.3 GiB |
| `rtx-5090-32gb` | 20 | nothing: closest 10.3 GiB |
| `apple-m5-32gb` | 2 | nothing: both use `mlx-vlm`, which `vesta install` does not install |

For the four that qualify on nothing, the candidate comes from a sibling card ("or a sibling" in the issue): the
recipe `suggest` ranks first when the sibling's recipes are copied onto the reference card unchanged. That is the
hypothesis the reference machine must confirm; the proof is the one on the reference card.

## Candidates

All are in `drafts/` of each class directory as a Cookbook Draft (proof removed, `card` set to the reference card).
Each names an engine or launch Sybil already holds, so a Host that reads Sybil's Registry resolves it; copy the file
into the Cookbook's `drafts/<card>/` on the reference machine.

| Class | Reference card | Candidate | Index | Download | Proven by Sybil on | Its tok/s there |
|---|---|---|---|---|---|---|
| Apple 24 GB | `apple-m6-24gb` | `inkling-2-mini.llama.cpp.64k.ora24` | n/a | 7.2 GiB | `apple-m6-16gb` (same chip) | 31.7 |
| Apple 16 GB | `apple-m6-16gb` | same recipe | n/a | 7.2 GiB | the reference card itself | 31.7 |
| Apple 32 GB | `apple-m5-32gb` | same recipe | n/a | 7.2 GiB | `apple-m6-16gb` | 31.7 |
| NVIDIA 12, 16, 24, 32 GB | `rtx-3060-12gb`, `rtx-4060-ti-16gb`, `rtx-3090-24gb`, `rtx-5090-32gb` | `gemma-4-12b.llama.cpp.248k` | 14.2 | 5.1 GiB | `rtx-a2000-laptop-8gb` (35 W) | 26.5 |
| CPU | `x86-64-avx2-cpu` | `lfm2.5-2.6b.llama.cpp.8k` | 8.4 | 1.7 GiB | the reference card itself | 38.2 |

Why these, and the alternatives if a run fails a gate:

- **Apple.** The only recipe measured on an M6; 32 tok/s leaves room over the 20 floor. Its index is unknown to Vesta,
  so `suggest` ranks it by speed. Alternative with an index: `gemma-4-12b.llama.cpp.64k.qat-q4-0-mtp2` (idx 14.2,
  6.7 GiB), proven only on `apple-m1-pro-16gb` at 20.7 tok/s: too close to the floor to trust on a card with less
  bandwidth (the M6 card file says 153 GB/s, the M1 Pro has 200).
- **NVIDIA.** The highest index that fits every NVIDIA class inside 8 GiB, installable (its image is
  `ghcr.io/ggml-org/llama.cpp`, inside the default `images.allow`), and proven at 26.5 tok/s on a card slower than any
  reference card. Alternative: `qwen3.5-9b.tabbyapi.64k` (idx 11.2, 85 to 105 tok/s on 8 GB cards, 6.0 GiB). The
  8 GiB budget is what keeps the 24 and 32 GB classes on a 12B model; a larger first model there needs the budget
  raised, which is a policy change, not a recipe.
- **CPU.** Already the pick; run it for the Probe and the evidence.
- Apple 32 GB: if the Apple 24 GB run lands, the owner may prefer to reuse its proof on this class with `proxy`; the
  rule says a reference card per class, so it is listed with its own run.

## What each run needs

Per class, on the machine that has the reference card, with the current Vesta release and the Drafts of its class
directory in the Cookbook's `drafts/<card>/`:

1. `vesta prove <card>/<stem>`: all six gates. Keep the log hash it prints.
2. `vesta alias add <name> <card>/<stem>`, `vesta up <name>`, then `vesta exam probe --candidate <name>`: 90 % tool-call accuracy, no silent stops. Keep the output.
3. `vesta suggest` on that Host with the Draft moved out of `drafts/` is not possible (a Draft is never suggested), so
   publish the recipe to a local copy of the Registry first: copy the proved recipe into `registry/recipes/<vendor>/<card>/` of a clone of
   `vestahq/recipes` and list that clone first in the throwaway `host.json`; `vesta suggest` must pick it.
4. Fill `evidence.skeleton.json` (every `null`), name the run's machine and Vesta version in `by`.

| Class | Machine | Needs | Status |
|---|---|---|---|
| Apple 24 GB | the tester's M6, 24 GB | macOS, 15 GB free disk, Vesta, `weft` for `vesta try`, Hugging Face reachable | first |
| Apple 16 GB | an M6 with 16 GB (the Sybil proof's machine) | same | needs owner to say whose |
| Apple 32 GB | an Apple Silicon Mac with 32 GB, base chip | same | needs owner to say whose |
| NVIDIA 12 GB | a machine with an RTX 3060 12 GB | Linux, Docker with the NVIDIA runtime, 10 GB free | needs owner to say whose |
| NVIDIA 16 GB | RTX 4060 Ti 16 GB | same | idem |
| NVIDIA 24 GB | RTX 3090 | same | idem |
| NVIDIA 32 GB | RTX 5090 | same | idem |
| CPU | any x86-64 with AVX2, 4 GiB RAM spare, Docker | an evaluation Host (`vesta init --cpu`) | idem |

I did not see which of these machines Genar owns; the issue asks him to say. Every run is a model load on a real card,
which AGENTS.md reserves to Genar or a tester.

## After the runs

Per class: one pull request to `vestahq/recipes` with the recipe (proof from the run), the proxy copies below (the
reference's proof plus a `proxy` line naming the reference card, Sybil's convention; `log` hash unchanged), one
`evidence/<card>/<stem>.json` per copy whose `reference` is the reference card's recipe, and any missing card file
(`apple-m6-24gb`: `apple-24/apple-m6-24gb/cards/apple-m6-24gb.json`, in its own pull request already).
`python3 ci/check.py` of that repo checks them.

Sibling cards Sybil has with the same vendor and memory (`classes.json` is the same list for a script):

| Class | Proxy copies onto |
|---|---|
| Apple 24 GB | `apple-m4-24gb`, `apple-m4-pro-24gb`, `apple-m5-24gb`, `apple-m5-pro-24gb` |
| Apple 16 GB | `apple-m1-pro-16gb` |
| Apple 32 GB | `apple-m1-max-32gb`, `apple-m2-max-32gb` |
| NVIDIA 12 GB | `rtx-3080-12gb`, `rtx-3080-ti-12gb`, `rtx-4070-12gb`, `rtx-4070-super-12gb`, `rtx-4070-ti-12gb`, `rtx-4080-laptop-12gb`, `rtx-5070-12gb`, `rtx-5070-ti-laptop-12gb` |
| NVIDIA 16 GB | `rtx-2000-ada-16gb`, `rtx-4070-ti-super-16gb`, `rtx-4080-16gb`, `rtx-4080-super-16gb`, `rtx-5060-ti-16gb`, `rtx-5070-ti-16gb`, `rtx-5080-16gb`, `rtx-5080-laptop-16gb` |
| NVIDIA 24 GB | `l4-24gb`, `rtx-3090-ti-24gb`, `rtx-4090-24gb`, `rtx-5090-laptop-24gb`, `rtx-pro-4000-blackwell-24gb` |
| NVIDIA 32 GB | `rtx-pro-4500-blackwell-32gb`, `tesla-v100s-32gb` |
| CPU | none |

Not in these lists, and not decided here: the Apple ids Vesta's detection can name that Sybil has no card for (any
`apple-<chip>-<N>gb`, such as an M6 Pro or an M3 with 24 GB), each needing a card file and a copy; and the NVIDIA ids
detection names that Sybil's card list lacks. Neither list can be known without detection output from those
machines.
