---
title: Deploy
description: "How nomctl deploy builds znnd from source, installs Go, writes the go-zenon systemd unit, and how to choose a repository and branch."
---

`nomctl deploy` builds the node from source and sets up its systemd service, or installs a prebuilt `go-zenon-v1` (Early Beta) release with `--v1-beta`.

```bash
sudo nomctl deploy [--repo URL] [--branch NAME]
sudo nomctl deploy --v1-beta [--version TAG] [--yes] [--resync]
```

## Deploying `go-zenon-v1` (Early Beta) from scratch

To install a prebuilt [`0x3639/go-zenon-v1`](https://github.com/0x3639/go-zenon-v1) binary on a fresh server without installing a Go toolchain:

```bash
sudo nomctl deploy --v1-beta                      # interactive release picker
sudo nomctl deploy --v1-beta --version v0.1.0-rc1 # exact release tag
sudo nomctl deploy --v1-beta --yes                # newest published release
```

Or open `sudo nomctl` and choose **Install & upgrade › Deploy go-zenon-v1 (early beta)**.

- **Verification**: every archive is verified against `SHA256CHECKSUMS.txt` (and GitHub's `sha256:` asset digest). Whenever a release also publishes `SHA256CHECKSUMS.txt.asc`, pinned GnuPG verification against `0x3639.gpg` is automatically enforced.
- **Storage & sync**: `go-zenon-v1` uses CockroachDB **Pebble v2** rather than `goleveldb`, so a fresh node performs a complete sync from genesis (existing `go-zenon` bootstrap snapshots are `goleveldb` and will be refused).
- **Existing installations**: if a node service or binary is already installed, `deploy --v1-beta` refuses to overwrite it without a backup—use `sudo nomctl upgrade-node --v1-beta` instead so a protected restore point is captured before switching. If only leftover `goleveldb` chain data remains with no service installed, `--resync` approves wiping chain folders while preserving `wallet/` and `config.json`.
- **Building `go-zenon-v1` from source**: `nomctl deploy --repo https://github.com/0x3639/go-zenon-v1.git` is also supported and automatically selects Go `1.26.0`, branch `main`, and `CGO_ENABLED=0`.

## What happens (source deploy)

1. **Pre-flight checks**: at least 4 cores and 4 GiB RAM, `systemd-timesyncd` pointed at `time.cloudflare.com` (the config is patched and the service restarted if needed), and Internet connectivity. Service control and diagnostic commands skip these; `--skip-preflight` or `NOMCTL_SKIP_PREFLIGHT=true` disables them.
2. **Dependencies**: `git`, `make` and `gcc` are installed with apt if missing.
3. **Go toolchain**: `NOMCTL_GO_VERSION` (default 1.23.0) is downloaded into `/opt/nomctl/go`. An existing toolchain of the same version is reused; a different version is moved aside.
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

From **Install & upgrade › Deploy a node from source**, the menu offers `zenon-network`, `hypercore-one`, `go-zenon-v1 (early beta)`, or a custom URL, then lists the remote branches with `master`/`main` first. From the command line pass `--repo` and `--branch`, or set `NOMCTL_REPO_URL` and `NOMCTL_BRANCH_NAME`.

Stopping sends SIGTERM to the service's own processes and SIGKILL after 30 seconds; nothing outside the unit's cgroup is touched, so several nodes can share a host. (The bash toolkit's unit ran `pkill -9 znnd`, which would have killed all of them.)

## Upgrading an existing node

Use **Install & upgrade › Upgrade a node from source**, or
`sudo nomctl upgrade-node`. It builds while the node runs, then stops
for a backup copy and atomic binary replacement, starts the service, and finishes
the backup archive. It preserves the current systemd unit. See [Upgrading](/guide/upgrading#source-upgrades).

## Redeploying

Running `deploy` again rebuilds from the branch head and restarts the service. The previous checkout is kept as `/opt/nomctl/go-zenon-<timestamp>`. If the unit file on disk differs from the current definition, for example a unit written by an older nomctl, it is rewritten. Deploy takes the node-data lock, so it cannot overlap a backup, restore or resync.

## Node configuration

nomctl does not write `config.json`. znnd enables its HTTP RPC on `0.0.0.0:35997` by default, which is what `status`, `top` and alerts read from `127.0.0.1`.

That RPC has no authentication. Only 35995/TCP (peer-to-peer) needs to be reachable from the Internet; firewall 35997 and 35998 (WebSocket) unless you intend to serve RPC publicly, for example:

```bash
ufw allow 35995/tcp
ufw deny 35997/tcp
ufw deny 35998/tcp
```

Alternatively set `RPC.HTTPHost` to `127.0.0.1` in `config.json` and restart the node.
