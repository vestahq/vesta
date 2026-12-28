# A small Vesta Registry of tested first models is read before Sybil's

Status: accepted (2026-12-28, the maintainer), with the nine answers under "Decisions taken on review". Narrows
[0016](0016-registry-is-shared-cookbook-is-yours.md), which kept content out of "a second catalogue".

A tester's Mac (an M6 with 24 GB) got no first model. Sybil's Registry has no card for that chip with that memory, so
`vesta init` took the nearest smaller Apple card, `apple-m4-24gb`, as an estimate; that card's only recipe is a 27B
model at a 200K context whose size Vesta cannot tell, and `vesta try` refuses a recipe it does not know to fit. Sybil's
Registry does hold a tested recipe for `apple-m6-16gb`, which that Mac would run. Sybil's Registry is broad and ranked
by its own bar (six gates at 15 tok/s, mostly on rented cards); nothing promises that each kind of machine has one
recipe that Vesta's first-model policy accepts (Vesta installs it itself, its size is known, it fits with 15 % of the
memory left, a proof shows chat and tools at 20 tok/s or more, it downloads in 8 GiB or less). Decided:

- **The Vesta Registry, `vestahq/recipes`.** A public repo, MIT like Sybil's, kept by the Vesta project. It holds one
  first model per machine class: Apple Silicon with 16, 24 and 32 GB; NVIDIA with 12, 16, 24 and 32 GB; CPU (x86-64
  with AVX2). That is 10 to 20 recipes, plus the card files, engine profiles and launches they need, and nothing else:
  no Drafts, no native Basalt or Nix profiles, no adapters, aliases, Pools or Plans. Sybil's Registry stays the broad
  catalogue, and Vesta keeps contributing to it (0016).
- **Read in this order: the Cookbook, the Vesta Registry, Sybil's Registry.** `vesta init` writes `host.json`'s
  `registry` as a list, `vesta` before `sybil`, both with the `upstream` role: the user wrote neither, so the image
  allowlist applies to both. An id clash resolves as for any list of Registries: the first catalogue that holds a card,
  engine profile, launch or recipe keeps the whole entry, and a model's `models.json` fields merge with the earlier
  ones winning. So the Vesta Registry can hide an entry of Sybil's, and its CI bounds that: a card, engine profile or
  launch with an id Sybil also has must equal Sybil's, and a recipe with an id Sybil also has must have the same
  weights, engine, settings and card (its proofs may differ). A recipe Sybil withdraws (a `withdrawn` proof) fails the
  Vesta Registry's CI as well, so it stops being offered once that is fixed.
- **Sybil's format, unchanged.** The repo has Sybil's layout (`registry/cards`, `engines`, `launches`,
  `recipes/<vendor>/<card>/<stem>.json`, `models.json`) and every file passes Sybil's `lab.py check`, so a recipe moves
  either way by copying its files. What that format cannot hold, the Probe and Exam results, is in
  `evidence/<card>/<stem>.json` beside `registry/`, which Vesta does not read and Sybil never receives.
- **A machine class reaches a Host through its card.** Vesta keeps naming one card per machine and reading only that
  card's recipes. A class's first model is proven on its reference card, the slowest common card of the class, so a
  faster one of the class only beats it; then the recipe is copied onto each other card of the class, each copy with a
  `proxy` proof that names the reference card (Sybil's own convention for a card nobody measured). The class includes
  the card ids Vesta's detection gives that Sybil lacks, with their card files: `apple-m6-24gb` for the tester's Mac.
- **What qualifies a recipe.** Measured on a real machine with the reference card, the maintainer's or a tester's,
  never estimated:
  1. a passing lab proof from `vesta prove` (Sybil's lab, all six gates: load, chat, reasoning, tools, context, speed);
  2. a passing Probe (`vesta exam probe`: 90 % tool-call accuracy or more, no silent stops) against its Deployment;
  3. `vesta suggest` with its defaults picks it on a Host with that card (so its size is known, it fits with the
     reserve, it reaches 20 tok/s with chat and tools, and it downloads within the budget);
  4. its container images match Vesta's default `images.allow`, so it starts with no override.

  An Exam report (completion, tool-call accuracy, silent stops, cost per solved task) is added when the maintainer ran
  one; it chooses between two candidates for a class, and is never required, since Exams are each owner's own. The
  evidence file records 2 to 4, who ran them, on which machine and with which Vesta version.
- **Who adds one.** Anyone, by pull request with its evidence file; the Vesta maintainer reviews and merges
  (`CODEOWNERS`). A class has one first model: replacing it is a pull request whose evidence, on the same reference
  card, beats the current one's.
- **Versioned by its commits, pinned inside.** One branch, `main`, where every commit passes CI; no release tags. A
  recipe already pins its weights to a commit and its engine to an image digest or an archive hash. Once merged, a
  recipe's launch never changes: another launch is another recipe id, and one that stops working gets a `withdrawn`
  proof rather than being deleted, so a Cookbook alias that names it still resolves. CI loads `main` with the latest
  Vesta release and with Vesta's `main`, so a commit never needs a Vesta its users do not have. A Host moves only when
  its owner runs `vesta registry update`, and keeps its last good catalogue when a commit fails to load, as with
  Sybil's.
- **Fetched like Sybil's.** `vesta init` clones the repo shallow into Vesta's data directory beside Sybil's clone, or
  unpacks its tarball where there is no `git`, and lists its `registry/` first. `vesta registry update` pulls both. A
  second run of `vesta init` adds it to a `host.json` whose `registry` is still the one directory `vesta init` wrote; a
  list written by hand is never changed, and `vesta doctor` says when the Vesta Registry is missing from it.
- **Upstream to Sybil, by a person.** A recipe of the Vesta Registry is offered to Sybil's through the publish path that
  exists: `vesta publish --to sybil` from the Cookbook recipe it was proven as (a fork, `lab.py check`, a pull request),
  with its card file when Sybil lacks it. Nothing is sent by default (0016). The evidence file records the pull request.
  After Sybil merges it, the Vesta Registry keeps its copy, equal by the clash rule, so a class's first model does not
  depend on how Sybil ranks or trims its picks. Sybil's maintainer is asked first whether he wants these pull requests
  and the `proxy` copies.

## Considered options

- **Sybil's Registry alone (0016 as written).** No promise per machine class, and its bar is not Vesta's first-model
  policy; the tester's Mac shows the gap.
- **A fork of Sybil's Registry.** A second broad catalogue to keep proven; 0016 rejected it, and that holds.
- **Probe and Exam results inside the recipe.** Breaks format equality: Sybil's `lab.py check` and Vesta's drift check
  refuse fields they do not know, and the recipe could no longer move upstream unchanged.
- **Class cards** (one `apple-24gb` card for every Apple chip with 24 GB). Sybil's format has no such card, detection
  names a chip, and the recipe could not go upstream.
- **Let `vesta suggest` fall back to a smaller card's recipes of the same vendor** (the M6 with 24 GB would get the M6
  with 16 GB's). It needs no new repo and fixes that one case, but a proof on another card says less about this one,
  and the Host still gets Sybil's ranking. It stays possible as a change to the code, independent of this catalogue.
- **Release tags, or a commit pinned per Vesta release.** More reproducible, but a fixed first model would wait for a
  Vesta upgrade, and the recipes are already pinned inside.
- **The `own` role for the Vesta Registry.** It would trust the catalogue like the user's own Cookbook and skip the
  image allowlist, for a repo the user did not write.

## Consequences

- 0016's "never in a second catalogue" now reads: never a second broad catalogue. Content Sybil's format cannot hold
  still goes in each owner's Cookbook.
- The Vesta maintainer keeps about 20 recipes proven and answers the CI of a second repo; a format change in Sybil's
  Registry breaks two checks instead of one.
- A first run clones two Registries.
- `vestahq/recipes` needs its own CI: Sybil's `lab.py check` at Sybil's HEAD, a load with Vesta, an evidence file per
  recipe with the Probe passed, the image allowlist, and the clash and withdrawal rules against Sybil's HEAD (on each
  pull request and daily).

## Decisions taken on review

1. The repo is `vestahq/recipes`, MIT, created empty by the maintainer; text says "the Vesta Registry", never "the
   recipes repo".
2. A machine class reaches a card through `proxy` copies of the reference recipe onto each sibling card, not a fallback
   in `vesta suggest`.
3. Each class's reference card is its slowest common card; Apple Silicon 24 GB comes first, on the tester's M6.
4. A tester's measurements qualify without a re-run when the evidence has the `vesta prove` log hash, the Probe output
   and the `vesta suggest` pick.
5. The evidence always publishes the Probe; an Exam report's summary and hash only when the maintainer ran one; never
   the Exercises.
6. Only recipes measured on their own card, and new card files, go upstream; `proxy` copies only if Sybil's maintainer
   asks for them.
7. The maintainer edits and posts the drafted issue to Sybil's Registry himself.
8. A recipe stays in the Vesta Registry after Sybil merges it; CI keeps the two copies equal.
9. A second `vesta init` turns the default one-directory `registry` into the list and never changes a list written by
   hand; Sybil's recipes then show the Source `sybil`, not `registry`.
