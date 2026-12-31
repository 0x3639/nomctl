package nodeupgrade

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/deploy"
)

// FromSource builds while the node runs, then uses the same backup/install
// transaction as signed releases. The caller must hold the node-operation lock.
func FromSource(ctx context.Context, cfg config.Config, repoURL, branch string) error {
	return FromSourceWithOptions(ctx, cfg, repoURL, branch, Options{})
}

// FromSourceWithOptions builds while the node runs, enforcing storage-engine
// compatibility and resync approval before stopping the service.
func FromSourceWithOptions(ctx context.Context, cfg config.Config, repoURL, branch string, opts Options) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkInstalled(cfg); err != nil {
		return err
	}
	if repoURL == "" {
		repoURL = cfg.RepoURL
	}
	if branch == "" {
		branch = cfg.BranchName
	}
	if err := os.MkdirAll(cfg.WorkDir, 0o755); err != nil {
		return err
	}
	slog.Info("Preparing source build dependencies while the node keeps running...")
	if err := deploy.InstallDependencies(); err != nil {
		return err
	}
	targetKind, err := deploy.SourceKind(ctx, repoURL, branch)
	if err != nil {
		return err
	}
	if plan := PlanUpgrade(cfg, targetKind); plan.NeedsResync && !opts.AllowResync {
		return resyncRequiredError(plan.InstalledValidator, targetKind)
	}
	buildCfg := cfg
	buildCfg.GoVersion = deploy.GoVersionForKind(cfg, targetKind)
	slog.Info("Preparing the Go toolchain...")
	if err := deploy.InstallGo(buildCfg); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(buildCfg.WorkDir, "node-upgrade-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	binary, commit, err := deploy.BuildSource(ctx, buildCfg, repoURL, branch, filepath.Join(dir, "source"))
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	slog.Info(fmt.Sprintf("Source build ready: %s at %s (commit %s)", repoURL, branch, commit))
	return installPreparedWithOptions(cfg, binary, "source commit "+commit, targetKind, opts)
}

// PlanSourceUpgrade reports what building branch of repoURL would do to the
// installed node. When the source cannot be inspected yet no resync is announced;
// the upgrade checks it again before building and before downtime.
func PlanSourceUpgrade(ctx context.Context, cfg config.Config, repoURL, branch string) UpgradePlan {
	kind, err := deploy.SourceKind(ctx, repoURL, branch)
	if err != nil {
		slog.Debug("source inspection failed", "err", err)
	}
	plan := PlanUpgrade(cfg, kind)
	plan.NeedsResync = plan.NeedsResync && err == nil
	return plan
}
