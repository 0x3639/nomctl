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
	// AllowResync permits wiping leftover chain data in ZnnDir when no existing
	// node service is installed. go-zenon never starts on leftover data.
	// Wallet and config.json are always preserved.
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
	target := client.KindFor(release)
	if err := checkFreshForDeploy(cfg, target); err != nil {
		return err
	}
	needsResync := DeployNeedsResync(cfg, target)
	if needsResync && !opts.AllowResync {
		return leftoverDataError(cfg, target, release)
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

	// Re-check the downloaded binary before touching local state.
	if kind, _ := detectCandidateBinary(binary); kind != validator.KindUnknown {
		target = kind
		needsResync = DeployNeedsResync(cfg, target)
		if needsResync && !opts.AllowResync {
			return leftoverDataError(cfg, target, release)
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
		slog.Info("Wiping leftover chain data in " + cfg.ZnnDir + " (wallet and config.json are preserved)...")
		if _, err := resync.Wipe(cfg.ZnnDir); err != nil {
			return fmt.Errorf("wipe leftover chain data: %w", err)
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
	if target == validator.KindGoZenon {
		logx.Success(fmt.Sprintf("%s deployed with go-zenon %s; syncing from genesis. Run 'sudo nomctl top' to monitor progress.", cfg.ServiceName, release.Tag))
	} else {
		logx.Success(fmt.Sprintf("%s deployed with go-zenon %s.", cfg.ServiceName, release.Tag))
	}
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, ui.StyleAccent.Bold(true).Render("# Welcome Home 👽"))
	fmt.Fprintln(os.Stderr)
	return nil
}

// DefaultRelease returns the final go-zenon release that a deploy without
// --release installs on a fresh server. ok is false when it builds from source
// instead: the operator chose a source, a node is already installed, or only
// release candidates are published. A failed lookup is an error, because falling
// back to source would silently install v0.0.x.
func DefaultRelease(ctx context.Context, cfg config.Config, client *Client, sourceChosen bool) (release Release, ok bool, err error) {
	if sourceChosen {
		return Release{}, false, nil
	}
	installed, err := nodeInstalled(cfg)
	if err != nil || installed {
		return Release{}, false, err
	}
	releases, err := client.List(ctx)
	if errors.Is(err, ErrNoReleases) {
		return Release{}, false, nil
	}
	if err != nil {
		return Release{}, false, fmt.Errorf("check for a final go-zenon release: %w", err)
	}
	for _, r := range releases {
		if validator.DeploysRelease(sourceChosen, installed, validator.FinalRelease(r.Tag, r.Prerelease)) {
			return r, true, nil
		}
	}
	return Release{}, false, nil
}

func nodeInstalled(cfg config.Config) (bool, error) {
	if _, err := os.Lstat(cfg.BinaryPath()); err == nil {
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect %s: %w", cfg.BinaryPath(), err)
	}
	return serviceExistsFn(cfg.ServiceName)
}

// DeployNeedsResync reports whether a fresh deployment of target must first wipe
// chain data left in the node data directory. No node is installed at this
// point, so nothing vouches for leftover data and go-zenon never reuses it.
func DeployNeedsResync(cfg config.Config, target validator.Kind) bool {
	dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir)
	return validator.InstallNeedsResync(validator.KindUnknown, target, dataEngine, hasChainData)
}

func leftoverDataError(cfg config.Config, target validator.Kind, release Release) error {
	return fmt.Errorf("%w: leftover chain data in %s cannot be used by %s; re-run with --release --version %s --resync to wipe it (keeping wallet and config.json), or back it up first",
		ErrResyncRequired, cfg.ZnnDir, target, release.Tag)
}

func checkFreshForDeploy(cfg config.Config, target validator.Kind) error {
	upgradeHint := "sudo nomctl upgrade-node"
	if target == validator.KindGoZenon {
		upgradeHint = "sudo nomctl upgrade-node --release"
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
