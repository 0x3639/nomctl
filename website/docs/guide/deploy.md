---
title: Deploy
description: "How nomctl deploy installs a go-zenon release or builds znnd from source, writes the go-zenon systemd unit, and how to choose a repository and branch."
---

`nomctl deploy` installs the node and sets up its systemd service. `--release` lets you choose a prebuilt go-zenon release, and `--repo` or `--branch` builds from source.

```bash
sudo nomctl deploy [--repo URL] [--branch NAME]
sudo nomctl deploy --release [--version TAG] [--yes] [--resync]
```

## Which node is installed

| `nomctl deploy` without options | Result |
| --- | --- |
| Server without a node, before the final go-zenon v1.0.0 | Builds v0.0.x from `master` |
| Server without a node, once a final release is published | Installs the newest final release |
| Server with a node | [Rebuilds from source](#redeploying); the node is never switched |

nomctl checks for a final release each time, so the change needs no nomctl update. Release candidates never become the default. If the check fails, the deploy stops instead of silently installing v0.0.x.

Any of these keeps a source build: `--repo`, `--branch`, or a `NOMCTL_REPO_URL` or `NOMCTL_BRANCH_NAME` that differs from the default. To build v0.0.x after the final release, use `sudo nomctl deploy --branch master`.

On a terminal, nomctl asks before it installs the final release; `--yes` skips the question. If the server still holds chain data from an earlier node, a script must pass `--release --version TAG --resync --yes` to approve wiping it.

## Deploying a release

Releases come from [zenon-network/go-zenon](https://github.com/zenon-network/go-zenon/releases), starting with `v1.0.0-rc1`. On a server without a node:

```bash
sudo nomctl deploy --release                       # choose a release
sudo nomctl deploy --release --version v1.0.0-rc1  # exact release tag
sudo nomctl deploy --release --yes                 # newest published release
```

Or run `sudo nomctl` and choose **Install & upgrade › Deploy a node from release**. No Go toolchain is installed.

:::caution[Release candidate]

`v1.0.0-rc1` is a release candidate for testing. Do not run production Pillar keys on it without independent review and verified cold backups.

:::

- **The node syncs from genesis.** Chain data is stored in a new format, so chain data, backups and bootstrap snapshots from v0.0.x nodes cannot be used.
- **Leftover chain data is wiped only when you approve it.** If the server still holds chain data from an earlier node, confirm the prompt or pass `--resync`. `--yes` alone is refused. `wallet/` and `config.json` are kept.
- **An installed node is never overwritten.** `deploy --release` stops and points to [`upgrade-node --release`](/guide/upgrading#release-upgrades), which creates a restore point first.
- **Downloads are verified** against `SHA256CHECKSUMS.txt` and GitHub's own SHA-256 digest before anything is installed. If a release also has `SHA256CHECKSUMS.txt.asc`, the signature must match the [pinned key](/guide/upgrading#signed-node-releases). `v1.0.0-rc1` has no signature.

To build the same node from source, use `sudo nomctl deploy --branch main`. nomctl recognizes it from the branch's `go.mod` and then uses Go 1.26.12, unless you set `NOMCTL_GO_VERSION`.

## What happens (source deploy)

1. **Pre-flight checks**: at least 4 cores and 4 GiB RAM, `systemd-timesyncd` pointed at `time.cloudflare.com` (the config is patched and the service restarted if needed), and Internet connectivity. Service control and diagnostic commands skip these; `--skip-preflight` or `NOMCTL_SKIP_PREFLIGHT=true` disables them.
2. **Dependencies**: `git`, `make` and `gcc` are installed with apt if missing.
3. **Go toolchain**: `NOMCTL_GO_VERSION` (default 1.23.0, or 1.26.12 for go-zenon branch `main`) is downloaded into `/opt/nomctl/go`. An existing toolchain of the same version is reused; a different version is moved aside.
4. **Clone and build**: the repository (`NOMCTL_REPO_URL`, default `https://github.com/zenon-network/go-zenon.git`) is cloned at `NOMCTL_BRANCH_NAME` (default `master`) into `/opt/nomctl/go-zenon`, an existing checkout is renamed with a timestamp, and `go build ./cmd/znnd` runs with the managed toolchain.
5. **Install**: after the build succeeds, the service is stopped and the binary is copied to `/usr/local/bin/znnd`. Clone or build failures leave the installed service running.
6. **Service**: `/etc/systemd/system/go-zenon.service` is created or updated to match the current definition, then enabled and started. The configured `NOMCTL_ZNN_DIR` is passed to the node as `--data`.

The unit that is written:

```ini
[Unit]
Description=znnd service
After=network.target
[Service]
LimitNOFILE=32768
User=root
Group=root
Type=simple
SuccessExitStatus=SIGKILL 9
ExecStart=:"/usr/local/bin/znnd" --data "/root/.znn"
KillMode=control-group
Restart=on-failure
TimeoutStopSec=30s
TimeoutStartSec=10s
[Install]
WantedBy=multi-user.target
```

## Choosing a repository and branch

From **Install & upgrade › Deploy a node from source**, the menu offers `zenon-network`, `hypercore-one`, or a custom URL, then lists the remote branches with `master`/`main` first. In `zenon-network/go-zenon`, `master` is v0.0.x and `main` is the node published as releases. From the command line pass `--repo` and `--branch`, or set `NOMCTL_REPO_URL` and `NOMCTL_BRANCH_NAME`.

Stopping sends SIGTERM to the service's own processes and SIGKILL after 30 seconds; nothing outside the unit's cgroup is touched, so several nodes can share a host. (The bash toolkit's unit ran `pkill -9 znnd`, which would have killed all of them.)

## Upgrading an existing node

Use **Install & upgrade › Upgrade a node from source**, or
`sudo nomctl upgrade-node`. It builds while the node runs, then stops
for a backup copy and atomic binary replacement, starts the service, and finishes
the backup archive. It preserves the current systemd unit. See [Upgrading](/guide/upgrading#source-upgrades).

## Redeploying

Running `deploy` again rebuilds from the branch head and restarts the service. It refuses to replace a v0.0.x node with a `main` build, or the reverse, while chain data is present: use [`upgrade-node --repo URL --branch NAME --resync`](/guide/upgrading#source-upgrades) with the same repository and branch, so a restore point is created first. The error prints the full command. The previous checkout is kept as `/opt/nomctl/go-zenon-<timestamp>`. If the unit file on disk differs from the current definition, for example a unit written by an older nomctl, it is rewritten. Deploy takes the node-data lock, so it cannot overlap a backup, restore or resync.

## Node configuration

nomctl does not write `config.json`. znnd enables its HTTP RPC on `0.0.0.0:35997` by default, which is what `status`, `top` and alerts read from `127.0.0.1`.

That RPC has no authentication. Only 35995/TCP (peer-to-peer) needs to be reachable from the Internet; firewall 35997 and 35998 (WebSocket) unless you intend to serve RPC publicly, for example:

```bash
ufw allow 35995/tcp
ufw deny 35997/tcp
ufw deny 35998/tcp
```

Alternatively set `RPC.HTTPHost` to `127.0.0.1` in `config.json` and restart the node.
