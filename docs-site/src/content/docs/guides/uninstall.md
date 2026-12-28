---
title: "Uninstall"
description: "What vesta service uninstall removes, and the files and directories that stay."
sidebar:
  order: 10
editUrl: false
---
Vesta installs no package and uses no `sudo`, so removing it is removing the files it wrote. Do it in this order.

1. **Free the card and stop the service.** `vesta down` stops the running Deployment. `vesta service uninstall` stops
   `vesta.service` (a LaunchAgent on a Mac), disables it and removes its unit file; `vesta service uninstall --dry-run`
   prints what it would stop and remove and changes nothing. It does not remove Berth.
2. **Remove Berth** (Linux). `berth service uninstall` removes `berthd`; then delete `~/.local/bin/berth` and
   `~/.config/berth/` if you want them gone.
3. **Remove the binary.** `rm ~/.local/bin/vesta`.
4. **Remove the harness configs, if you want them gone.** `vesta connect` wrote a `vesta` section into each Harness's
   config, and `.bak` and `.orig` copies beside the files it replaced. Vesta does not remove them: delete the `vesta`
   provider from each Harness's config, or restore the `.orig` copy.

## What stays

| Where | What | Remove it when |
|---|---|---|
| `~/.config/vesta/` | `host.json`, the Clients' keys, the Harness settings files `vesta connect` wrote | you will not use Vesta again |
| `~/.local/share/vesta/` | The Registry clones (`recipes-repo`, `registry-repo`), the engines, the audition files | you will not use Vesta again |
| `~/.local/state/vesta/` | Telemetry (`telemetry.db`), the control socket, the run directories, the Keeps, and on a Mac the service's log (`serve.log`) | you do not need the history of what ran and how fast |
| The store (`~/.local/share/vesta/store`, or `store` in `host.json`) | The weights Vesta fetched, 20 to 140 GiB a model | you want the disk back: this is the big one |
| Your Cookbook (`~/vesta-cookbook` by default) | Your git repo: recipes, Drafts, aliases, Pools, Plans (on a Mac, the Apple starter `vesta init` wrote) | never, unless you are done with it: it is yours, and uninstalling never touches it |

Deleting `~/.config/vesta`, `~/.local/share/vesta` (the store is inside it unless `host.json` moved it) and
`~/.local/state/vesta` removes everything Vesta keeps outside your Cookbook. Do it only after steps 1 to 3.
