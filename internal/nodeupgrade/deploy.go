package nodeupgrade

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/deploy"
	"github.com/0x3639/nomctl/internal/logx"
	"github.com/0x3639/nomctl/internal/resync"
	"github.com/0x3639/nomctl/internal/service"
	"github.com/0x3639/nomctl/internal/ui"
	"github.com/0x3639/nomctl/internal/validator"
)

// DeployOptions controls a fresh prebuilt release deployment.
type DeployOptions struct {
	// AllowResync permits wiping leftover incompatible chain data in ZnnDir
	// when no existing node service is installed. Wallet and config.json are
	// always preserved.
	AllowResync bool
}

var (
	createNodeService = deploy.CreateService
	startNodeService  = service.Start
	serviceExistsFn   = service.Exists
	hostGOOS          = runtime.GOOS
	hostGOARCH        = runtime.GOARCH
)

// DeployRelease performs a fresh installation of a verified release binary,
// sets up the systemd service, and starts the node. If an existing node
// installation is detected, it refuses to overwrite it without a restore point
// and directs the operator to `nomctl upgrade-node`.
func DeployRelease(ctx context.Context, cfg config.Config, client *Client, release Release, opts DeployOptions) error {
	if client == nil {
		return errors.New("release client is required")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if _, err := archiveName(hostGOOS, hostGOARCH); err != nil {
		return err
	}
	if err := checkFreshForDeploy(cfg, client.spec.Validator); err != nil {
		return err
	}
	dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir)
	targetEngine := client.spec.Validator.Engine()
	needsResync := validator.UpgradeNeedsResync(dataEngine, targetEngine, hasChainData)
	if needsResync && !opts.AllowResync {
		return fmt.Errorf("%w: leftover chain data in %s (%s) is incompatible with %s (%s); re-run with --resync to wipe chain data (keeping wallet and config.json), or back it up first",
			ErrResyncRequired, cfg.ZnnDir, dataEngine, client.spec.Validator, targetEngine)
	}

	dir, err := os.MkdirTemp("", "nomctl-node-deploy-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	binary, err := client.Fetch(ctx, release, dir, hostGOOS, hostGOARCH)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Re-check detected binary engine after download before touching local state.
	if _, binEngine := detectCandidateBinary(binary); binEngine != validator.EngineUnknown {
		targetEngine = binEngine
		needsResync = validator.UpgradeNeedsResync(dataEngine, targetEngine, hasChainData)
		if needsResync && !opts.AllowResync {
			return fmt.Errorf("%w: leftover chain data in %s (%s) is incompatible with %s; re-run with --resync to wipe chain data (keeping wallet and config.json)",
				ErrResyncRequired, cfg.ZnnDir, dataEngine, targetEngine)
		}
	}

	if err := os.MkdirAll(filepath.Dir(cfg.BinaryPath()), 0o755); err != nil {
		return fmt.Errorf("prepare install directory: %w", err)
	}
	staged, err := stageCopy(binary, cfg.BinaryPath())
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(staged) }()

	if needsResync {
		slog.Info(fmt.Sprintf("Wiping leftover incompatible %s chain data in %s (wallet and config.json are preserved)...", dataEngine, cfg.ZnnDir))
		if _, err := resync.Wipe(cfg.ZnnDir); err != nil {
			return fmt.Errorf("wipe incompatible chain data: %w", err)
		}
	}

	slog.Info("Installing " + cfg.BinaryName + " " + release.Tag + " at " + cfg.BinaryPath() + "...")
	if err := os.Rename(staged, cfg.BinaryPath()); err != nil {
		return fmt.Errorf("install %s binary: %w", cfg.BinaryName, err)
	}
	if err := ui.Step("Configuring service...", func() error { return createNodeService(cfg) }); err != nil {
		return fmt.Errorf("failed to configure service: %w", err)
	}
	if err := ui.Step("Starting "+cfg.ServiceName+" service...", func() error { return startNodeService(cfg.ServiceName) }); err != nil {
		return fmt.Errorf("failed to start %s service: %w", cfg.ServiceName, err)
	}
	if client.spec.Validator.IsBeta() {
		logx.Success(fmt.Sprintf("%s deployed with %s %s (early beta); syncing from genesis. Run 'sudo nomctl top' to monitor progress.", cfg.ServiceName, client.spec.Validator, release.Tag))
	} else {
		logx.Success(fmt.Sprintf("%s deployed with %s %s.", cfg.ServiceName, client.spec.Validator, release.Tag))
	}
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, ui.StyleAccent.Bold(true).Render("# Welcome Home 👽"))
	fmt.Fprintln(os.Stderr)
	return nil
}

func checkFreshForDeploy(cfg config.Config, target validator.Kind) error {
	upgradeHint := "sudo nomctl upgrade-node"
	if target == validator.KindGoZenonV1 {
		upgradeHint = "sudo nomctl upgrade-node --v1-beta"
	}
	if st, err := os.Lstat(cfg.BinaryPath()); err == nil {
		if !st.Mode().IsRegular() {
			return fmt.Errorf("existing node binary path is not a regular file: %s", cfg.BinaryPath())
		}
		return fmt.Errorf("%w: %s already exists; use %q to capture a protected restore point before upgrading or switching", ErrAlreadyInstalled, cfg.BinaryPath(), upgradeHint)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect %s: %w", cfg.BinaryPath(), err)
	}
	exists, err := serviceExistsFn(cfg.ServiceName)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: service %s already exists; use %q to capture a protected restore point before upgrading or switching", ErrAlreadyInstalled, cfg.ServiceName, upgradeHint)
	}
	return nil
}
