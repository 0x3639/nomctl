# `go-zenon-v1` (Early Beta) deployment and upgrade support

## Goals

Add first-class support in `nomctl` to deploy from scratch, upgrade, and safely operate
[`0x3639/go-zenon-v1`](https://github.com/0x3639/go-zenon-v1) (starting with `v0.1.0-rc1`,
Early Beta) while preserving all safety guarantees for existing `go-zenon` nodes and Pillars.

## Key Technical Differences

| Dimension | `go-zenon` (stable) | `go-zenon-v1` (early beta) |
|---|---|---|
| Storage engine | `goleveldb` (`CURRENT`, `*.ldb`) | CockroachDB `pebble/v2` (`OPTIONS-*`, `*.sst`, `network/libp2p-peerstore`) |
| Chain data dirs | `nom`, `network`, `consensus`, `cache` | `nom`, `network`, `consensus`, `cache` (all Pebble v2) |
| Release repository | `zenon-network/go-zenon-releases` | `0x3639/go-zenon-v1` (public, prereleases included) |
| Release verification | Mandatory GPG (`SHA256CHECKSUMS.txt.asc` + pinned `0x3639.gpg`) + SHA-256 | Mandatory `SHA256CHECKSUMS.txt` (+ GitHub asset `sha256:` digest match); automatically enforces pinned GPG verification whenever `SHA256CHECKSUMS.txt.asc` is present |
| Source build | Go `1.23.0`, default branch `master`, CGO enabled | Go `1.26.0`, default branch `main`, `CGO_ENABLED=0` with `-ldflags` |
| `znnd version` | `Version: ...` / `Git-Commit-Hash: ...` | `znnd version <ver> (commit <sha>)` (built with `-buildvcs=false`) |
| Service & config | `go-zenon.service`, `/root/.znn`, `wallet/`, `config.json`, JSON-RPC 2.0 | Same unit, data dir, wallet keyfiles, `config.json` (+ extra `Net.*`, `RPC.Max*`, cache keys, `trace` log level) |

## Approved Design Decisions

1. **Single service slot (`go-zenon.service` + `NOMCTL_ZNN_DIR`)**: Keep existing
   monitoring, alerts, backups, doctor, migration, and Pillar tooling working unchanged.
2. **Verification policy**: Always verify `SHA256CHECKSUMS.txt` (and cross-check against
   GitHub's `sha256:` asset digest when provided). For `zenon-network/go-zenon-releases`,
   GPG signature verification against pinned `310A0EAEA8449754CF17E8BBF6B82D1155879DAB`
   remains mandatory. For `0x3639/go-zenon-v1`, if `SHA256CHECKSUMS.txt.asc` is published
   in a release, pinned GPG verification is automatically enforced and fails closed.
3. **Validator & storage detection (`internal/validator`)**:
   - Inspect binaries via Go `debug/buildinfo` (`github.com/0x3639/go-zenon-v1` /
     `github.com/cockroachdb/pebble/v2` vs `go-zenon` / `goleveldb`) with fallback to
     `znnd version` output.
   - Inspect data directories and tar/zip archives for Pebble (`OPTIONS-*`, `*.sst`,
     `FORMAT-VERSION`, `libp2p-peerstore`) vs LevelDB (`CURRENT`, `*.ldb`) markers.
   - Pure contract predicates (modeled and proved in `LAWS.bend` / `PROOF.bend` and
     compared directly against Go in `test/bend/contract_test.go`):
     - `DataCompatible(binaryEngine, dataEngine)` — true only when both are known and equal.
     - `DataOnlyAllowed(binaryEngine, dataEngine)` — rejects any known mismatch, and rejects
       unconfirmed/non-Pebble data when the installed binary is Pebble (`go-zenon-v1`).
     - `UpgradeNeedsResync(currentEngine, targetEngine, hasChainData)` — requires resync
       whenever chain data exists and the target engine is incompatible (including switching
       `go-zenon` → `go-zenon-v1`, `go-zenon-v1` → `go-zenon`, or non-Pebble data → Pebble),
       while allowing same-engine upgrades (`go-zenon-v1` rc1 → rc2 → v0.1.0) without resync.
     - `UpgradeAllowed(needsResync, resyncApproved, restorePointReady)` — always requires a
       restore point, and requires explicit resync approval whenever `needsResync` is true.
4. **Fresh install**:
   - `nomctl deploy --v1-beta [--version TAG] [--yes] [--resync]` and menu action
     **Install & upgrade → Deploy go-zenon-v1 (early beta)**: download and verify a prebuilt
     `go-zenon-v1` release, install atomically, create/enable `go-zenon.service`, and start
     syncing from genesis.
   - If an existing node installation (service unit + binary) is already present, refuse to
     overwrite it unprotected and direct the operator to `nomctl upgrade-node --v1-beta`
     (which captures a protected restore point first). If only leftover incompatible chain
     data exists without a service, require explicit `--resync` confirmation before wiping
     `nom`, `network`, `consensus`, `cache`, and `log` (preserving `wallet/` and `config.json`).
   - Source builds (`nomctl deploy --repo https://github.com/0x3639/go-zenon-v1.git`) also
     auto-select Go `1.26.0`, place `main`/`master` first in branch listing, build with
     `CGO_ENABLED=0`, and embed version/commit ldflags.
5. **In-place upgrade & cross-engine switch**:
   - `nomctl upgrade-node --v1-beta [--version TAG] [--resync] [--restore-point-keep ...] [--yes]`
     and menu action **Install & upgrade → Upgrade or switch to go-zenon-v1 (early beta)**.
   - When switching from `go-zenon` (goleveldb) to `go-zenon-v1` (Pebble v2):
     - Display a prominent Early Beta + full resync warning. If a Pillar `Producer` is
       configured, explicitly warn about missed momentums during the resync and recommend
       testing on a fresh server first with verified cold wallet backups.
     - Require explicit confirmation interactively, or explicit `--resync` with `--yes` in
       automation. Never wipe chain data silently.
     - Verify the downloaded binary before stopping the service.
     - Capture the mandatory protected restore point (old `go-zenon` binary + synced
       `goleveldb` data, recording `binary_validator` and `storage_engine` in `point.json`)
       so one-step rollback via `nomctl restore point` restores both binary and synced data
       with zero resync.
     - Wipe `network`, `nom`, `consensus`, `cache`, and `log` while stopped (preserving
       `wallet/` and `config.json`), install `go-zenon-v1`, start the service, finish the
       restore point archive, and run post-change health verification with a 90s cold-sync
       observation window.
   - When upgrading an already-installed `go-zenon-v1` node to a newer `go-zenon-v1` release:
     - Same Pebble engine → normal restore point + binary swap with no resync or `--resync`.
6. **Pillar deployment**:
   - `nomctl pillar deploy` stays pinned to stable `go-zenon` `master` by default.
   - `nomctl pillar deploy --v1-beta [--version TAG] [--yes]` (and an explicit opt-in prompt
     with Early Beta warning in **Install & upgrade → Deploy a Pillar**) deploys a fresh
     `go-zenon-v1` release and wires up the producer key.
7. **Compatibility & diagnostics**:
   - Add `cache` to `resync.Dirs` (and update `test/bend/model.bend`, `test/bend/run.py`,
     and `resync` tests) so resyncing leaves no stale `goleveldb` `cache/` directory behind.
   - Parse `go-zenon-v1`'s `znnd version <ver> (commit <sha>)` format in `backup.BinaryInfo`.
   - Enforce storage-engine compatibility before stopping the service in `restore` (data-only)
     and `bootstrap`. Full restore points (binary + data) continue to work across engines.
   - Accept `go-zenon-v1` settings in `nodeconfig.Schema` and `LogLevel: trace`.
   - Raise systemd `TimeoutStopSec` to `30s` for clean RPC drain + Pebble shutdown.
   - Add Pebble/fatal log signatures and validator/engine identity to `doctor`.
   - Check `0x3639/go-zenon-v1` releases (rather than `go-zenon` `master`) in `status`/`top`
     when running a `go-zenon-v1` binary.
