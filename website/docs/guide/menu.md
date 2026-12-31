---
title: The interactive menu
description: "Grouped menus for managing nodes, backups, upgrades, Pillars and alerts."
---

```bash
sudo nomctl
```

The main menu has five groups and **Exit**. Each submenu shows its location
(such as **nomctl › Backups & recovery**) and a description of the highlighted
option. **Back** or **Esc** returns to the main menu. After an operation finishes,
fails, or is cancelled, you stay in the same submenu with that option selected.
Esc at the main menu exits; Ctrl+C cancels a prompt. Ctrl+C while following logs
stops the log view and returns to the submenu.

Opening the menu does not run hardware, NTP or Internet pre-flight checks. Those checks run when you choose node deployment, source upgrade, Pillar deployment or analytics setup. Service controls, configuration, diagnostics and recovery remain accessible during an outage. `--skip-preflight` also skips the setup checks.

## Manage node

| Entry | Runs |
|---|---|
| Live dashboard | [`nomctl top`](/troubleshooting/first-look) |
| Check my node | [`nomctl doctor`](/troubleshooting/doctor): diagnostics, suggested actions, znnd version, commit and executable hashes |
| View logs | `nomctl logs -f` |
| Start node | `nomctl start` |
| Restart node | `nomctl restart` |
| Stop node | `nomctl stop` |
| Node configuration | [Configuration](/guide/config): show, set a setting, or edit in `$EDITOR`; offers a restart |

## Backups & recovery

Use **Backup status & schedule** for automatic daily backups and **Create restore point** to save a protected recovery point manually. Both backup and restore-point restoration are available below.

| Entry | Runs |
|---|---|
| Restore from backup | Restore chain data only; keep the installed znnd and its version unchanged |
| Back up wallet & configuration | Encrypted wallet and `config.json` backup |
| Restore wallet & configuration | Choose a wallet backup, enter its passphrase and restore |
| Create restore point | Back up chain data and znnd; record its version, commit hash when available, and SHA-256 checksum; choose days or indefinite |
| Restore from restore point | Show the saved znnd details and ask whether to restore it too or keep the installed znnd |
| Manage restore points | Show sizes and saved znnd details; delete one point or preview manual pruning of eligible points; confirmation required |
| Manage backups | Delete a selected ordinary backup or preview old backups to prune |
| Backup status & schedule | Shows saved settings, next run and scheduled outcomes; set up/edit retention, hour and destination, pause/resume, or refresh; no immediate backup |
| Verify recovery files | Check backups and saved znnd; view saved results, rehearse extraction, or set up/edit/pause/resume daily verification |
| Restore from "trusted" bootstrap snapshot | [Bootstrap](/guide/bootstrap): URL prompt, keep/discard choice and confirmation |
| Roll back momentums | [Rollback](/guide/rollback): remove a number of momentums, after confirmation; not available on v0.0.x nodes |
| Resync from scratch | Wipe chain data and resync, after confirmation |

For bootstrap, "trusted" means a snapshot publisher you choose to trust. The
hash sidecar verifies download integrity; it does not authenticate the publisher.

## Install & upgrade

| Entry | Runs |
|---|---|
| Migrate to a new device | [Migration](/guide/migration): preview, transfer/resume, status, explicit handoff, or return to the original |
| Deploy a node from source | [Deploy](/guide/deploy), with repository and branch pickers |
| Deploy a node from release | [Release deploy](/guide/deploy#deploying-a-release) (`nomctl deploy --release`): download a verified release, set up the service and sync from genesis |
| Deploy a Pillar | [Pillar deployment](/guide/pillar): go-zenon master by default, or a prebuilt release, plus producer-key setup |
| Upgrade a node from source | [Source upgrade](/guide/upgrading#source-upgrades) (`nomctl upgrade-node`): pick a repository/branch, build before downtime, back up and install |
| Upgrade a node from signed release | [Signed upgrade](/guide/upgrading#signed-node-releases) (`nomctl upgrade-node --signed`): choose a v0.0.x release, verify its signature/checksum, back up and install |
| Upgrade a node from release | [Release upgrade](/guide/upgrading#release-upgrades) (`nomctl upgrade-node --release`): create the required restore point, wipe chain data from a v0.0.x node after confirmation, and install |
| Upgrade nomctl | Confirm and install the latest release, then automatically reopen its main menu |

Upgrades and chain restores finish with a [post-change health report](/guide/health) and offer confirmed recovery when needed.

The signed-release picker selects the most recently published release by default.

## Pillar & orchestrator

| Entry | Runs |
|---|---|
| Pillar status | Show producer address, key file and index |
| Set up producer key | Create or configure a [producer key](/guide/pillar) |
| Manage orchestrator | Opens the **Orchestrator** management submenu: install or upgrade from a GitHub release (default `0x3639/orchestrator`), check status, follow logs, back up sync data, copy sync data to another server, edit `config.json`, apply Alchemy/dRPC sync templates per EVM network, or [hard reset](/guide/orchestrator) |

Wallet backups are under **Backups & recovery**; Pillar deployment is under
**Install & upgrade**. Orchestrator install sets up the service if missing;
upgrade, status, logs, sync backup/copy and reset require an installed service.

## Alerts & tools

| Entry | Runs |
|---|---|
| Telegram alerts | [Alerts](/alerts/overview) setup, or status when already paired |
| Set up Grafana dashboard | [Analytics stack](/guide/analytics) installation |
| Create support bundle | [Support bundle](/troubleshooting/support-bundle) |

The menu needs a terminal. Over a plain pipe nomctl points at the CLI commands.
Every operation is also available directly for automation; see [Commands](/reference/commands).
