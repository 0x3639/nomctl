---
title: Roll back momentums
description: "Remove a number of momentums from your node with nomctl rollback, without resyncing from genesis."
---

`nomctl rollback` removes the newest momentums from your node's chain data and lets it sync forward again. Use it when a node is stuck or followed the wrong chain and you do not want to resync from genesis.

It needs a [go-zenon release](/guide/upgrading#release-upgrades), `v1.0.0-rc1` or later. On a v0.0.x node, nomctl refuses before stopping it.

```bash
sudo nomctl rollback 100                       # remove the newest 100 momentums
sudo nomctl rollback --height 1500000          # or go back to an exact height
sudo nomctl rollback 100 --dry-run             # check and print the plan only
sudo nomctl rollback 100 --yes                 # no confirmation, for scripts
```

Or run `sudo nomctl` and choose **Backups & recovery › Roll back momentums**.

:::note[Removed momentums are not saved]

The node downloads them again from its peers. If you may want to return to the current state without that, [create a restore point](/guide/backups#protected-restore-points) first.

:::

## What happens

1. The node is stopped.
2. `znnd` checks the rollback without changing anything, and nomctl compares the plan with your request.
3. The momentums are removed. `wallet/` and `config.json` are not touched.
4. If the node was running, it starts again and syncs forward. If it was stopped, it stays stopped at the new height.

A dry run also stops the node briefly, because `znnd` needs exclusive access to the chain data.

If the check in step 2 fails, nothing has changed and the node is started again.

To keep the node at the target height, for example to inspect it, run `sudo nomctl stop` before the rollback. A running node syncs forward as soon as it restarts.

## Interrupting and resuming

Press Ctrl+C once to stop at a safe point. The node is left stopped, and nomctl prints the command that finishes the rollback, for example:

```bash
sudo nomctl rollback --height 447789
```

Use that command rather than repeating the original one: `rollback 100` would remove another 100 momentums. To give up on the rollback instead, run `sudo nomctl start` and the node syncs forward from where it stopped.

If `znnd` reports that it cannot tell what state the chain data is in, the node is also left stopped. Restore a restore point or run `sudo nomctl resync` before starting it.

## Options

| Flag | Effect |
|---|---|
| `--height H` | Go back to momentum height `H` instead of removing a number of momentums |
| `--dry-run` | Check and print the plan without changing chain data |
| `--rebuild-cache` | Rebuild the node's cache now instead of on the next start |
| `--compact` | Reclaim disk space afterward; this step cannot be interrupted |
| `--yes` | Skip the confirmation; required when there is no terminal |

A rollback cannot remove the genesis momentum. To start over completely, use `sudo nomctl resync`.

A producing Pillar misses momentums while the node is stopped and until it has synced again.
