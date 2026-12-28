# The Registry is shared and read-only; every owner keeps their own Cookbook

Status: accepted (2026-12-14, the maintainer). Supersedes the Consequences of [0001](0001-registry-format-personal-tool.md) that call the Cookbook
"a small private repo" and the Registry "the public catalogue", now that Vesta is open source.
Its "never in a second catalogue" is narrowed by [0025](0025-a-vesta-registry-of-first-models-before-sybils.md): a
small Vesta Registry of tested first models, in Sybil's format, is read before Sybil's.

## Decisions

- **One shared catalogue, no fork.** Vesta contributes to Sybil's local-ai-registry (proofs through `vesta publish`)
  instead of forking it. Content its schema cannot hold (native Basalt profiles, Nix launches, LoRA adapters, own
  images, drafts) lives in the owner's Cookbook, never in a second catalogue.
- **Registry and Cookbook are roles, not repos.** A Registry is any read-only catalogue in the format (Sybil's by
  default; `host.json`'s `registry` may list several, each with a name and an `upstream` or `own` role). The Cookbook is
  the owner's own repo. The maintainer's own Cookbook stays private and is one example, not the product's.
- **Outside users start with their own Cookbook.** `vesta cookbook init` creates a minimal one (and the documentation's Set up a
  Host by hand stops pointing at the maintainer's). A template repo is rejected: it goes stale against the code.
- **Own proofs are published only on request.** `vesta publish` is explicit; nothing is sent by default. Sybil's
  catalogue gets proofs when a person chooses, since a proof made with Vesta is the lab's own (0005).
- **`vesta prove` keeps depending on Sybil's Python lab.** Accepted and documented as a prerequisite of proving, not of
  running. Go gates were rejected in 0005 for drift; that holds. Proving is optional for users who only run recipes.
- **Protections before going public.** CI detects Registry format drift (a Load of the current Registry with every
  unknown field reported, e.g. `resources`, `prepare`); and an image allowlist (digest-pinned images from approved
  repos) must pass before a Registry recipe from a third party starts on a user's GPU, with an explicit override.

## Considered options

- Fork and sync (research option b), or an own public Registry (c): more control, but a second catalogue to keep proven;
  revisit if Sybil's governance (one maintainer, CODEOWNERS on everything) blocks contributions or the project closes.
- Python-free proving: rejected, see 0005.

## Consequences

Registry format changes can break Vesta without a say; the drift CI and last-good fallback absorb that. The allowlist
can block legitimate recipes; the override is the escape.
