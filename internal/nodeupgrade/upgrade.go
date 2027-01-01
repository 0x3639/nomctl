package nodeupgrade

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/fsx"
	"github.com/0x3639/nomctl/internal/health"
	"github.com/0x3639/nomctl/internal/logx"
	"github.com/0x3639/nomctl/internal/nodeconfig"
	"github.com/0x3639/nomctl/internal/resync"
	"github.com/0x3639/nomctl/internal/service"
	"github.com/0x3639/nomctl/internal/validator"
)

// ResyncHealthWindow gives a freshly wiped node starting from genesis extra
// time to discover seeders, connect peers, and begin syncing. An inconclusive
// check continues for up to health.MaxWindow.
const ResyncHealthWindow = 90 * time.Second

// Sentinel errors returned before any destructive mutation occurs.
var (
	ErrResyncRequired   = errors.New("a complete resync is required")
	ErrAlreadyInstalled = errors.New("node is already installed")
)

// Options tunes an in-place node upgrade or cross-validator switch.
type Options struct {
	// AllowResync explicitly approves wiping existing chain data (network,
	// nom, consensus, cache, log) after capturing the mandatory restore point.
	// Wallet and config.json are always preserved.
	AllowResync bool
}

// UpgradePlan summarizes what an upgrade will do before stopping the node.
type UpgradePlan struct {
	InstalledValidator validator.Kind
	DataEngine         validator.Engine
	HasChainData       bool
	TargetValidator    validator.Kind
	NeedsResync        bool
	HasProducer        bool
	ProducerAddress    string
}

var (
	observeHealth         = health.Observe
	checkHealth           = health.Check
	detectInstalledBinary = func(path string) (validator.Kind, validator.Engine) {
		_, _, kind, engine := backup.BinaryIdentity(path)
		return kind, engine
	}
	detectCandidateBinary = validator.DetectBinary
)

// PlanUpgrade inspects the current node installation and data directory to
// report whether upgrading to target requires wiping chain data and resyncing,
// and whether a Pillar producer is configured.
func PlanUpgrade(cfg config.Config, target validator.Kind) UpgradePlan {
	instKind, instEngine := detectInstalledBinary(cfg.BinaryPath())
	dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir)
	currentEngine := dataEngine
	if currentEngine == validator.EngineUnknown {
		currentEngine = instEngine
	}
	plan := UpgradePlan{
		InstalledValidator: instKind,
		DataEngine:         dataEngine,
		HasChainData:       hasChainData,
		TargetValidator:    target,
		NeedsResync:        validator.InstallNeedsResync(instKind, target, currentEngine, hasChainData),
	}
	if doc, err := nodeconfig.Load(filepath.Join(cfg.ZnnDir, "config.json")); err == nil {
		if v, ok, err := doc.Get("Producer.Address"); err == nil && ok {
			if addr, ok := v.(string); ok && addr != "" {
				plan.HasProducer = true
				plan.ProducerAddress = addr
			}
		}
	}
	return plan
}

// Run downloads and verifies before stopping the service. The caller must hold
// the same lock used by backup/restore/deploy until this operation returns.
func Run(ctx context.Context, cfg config.Config, client *Client, release Release) error {
	return RunWithOptions(ctx, cfg, client, release, Options{})
}

// RunWithOptions downloads and verifies release before stopping the service,
// enforcing storage-engine compatibility and resync approval before downtime.
func RunWithOptions(ctx context.Context, cfg config.Config, client *Client, release Release, opts Options) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if _, err := archiveName(hostGOOS, hostGOARCH); err != nil {
		return err
	}
	if err := checkInstalled(cfg); err != nil {
		return err
	}
	// Fail fast before downloading if the release target clearly requires
	// resync approval that the caller did not grant.
	target := client.KindFor(release)
	if plan := PlanUpgrade(cfg, target); plan.NeedsResync && !opts.AllowResync {
		return resyncRequiredError(plan.InstalledValidator, target)
	}
	dir, err := os.MkdirTemp("", "nomctl-node-upgrade-")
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
	return installPreparedWithOptions(cfg, binary, release.Tag, target, opts)
}

func resyncRequiredError(installed, target validator.Kind) error {
	return fmt.Errorf("%w: chain data from the installed node (%s) cannot be used by %s; re-run with --resync to capture a protected restore point, wipe chain data (keeping wallet and config.json), and resync from genesis",
		ErrResyncRequired, installed, target)
}

func checkInstalled(cfg config.Config) error {
	st, err := os.Lstat(cfg.BinaryPath())
	if err != nil {
		return fmt.Errorf("read installed node binary: %w", err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("installed node binary must be a regular file: %s", cfg.BinaryPath())
	}
	exists, err := service.Exists(cfg.ServiceName)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%s: %w", cfg.ServiceName, service.ErrNotFound)
	}
	return nil
}

func installPrepared(cfg config.Config, binary, tag string) error {
	return installPreparedWithOptions(cfg, binary, tag, validator.KindUnknown, Options{})
}

func installPreparedWithOptions(cfg config.Config, binary, tag string, targetKind validator.Kind, opts Options) error {
	installedKind, installedEngine := detectInstalledBinary(cfg.BinaryPath())
	dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir)
	currentEngine := dataEngine
	if currentEngine == validator.EngineUnknown {
		currentEngine = installedEngine
	}
	// The binary itself is authoritative; targetKind only covers executables
	// without readable build metadata.
	if kind, _ := detectCandidateBinary(binary); kind != validator.KindUnknown {
		targetKind = kind
	}
	needsResync := validator.InstallNeedsResync(installedKind, targetKind, currentEngine, hasChainData)
	if !validator.UpgradeAllowed(needsResync, opts.AllowResync, true) {
		return resyncRequiredError(installedKind, targetKind)
	}

	finishSignals := protectTransaction()
	defer finishSignals()
	before := observeHealth(context.Background(), cfg)
	expected, err := backup.SHA256File(binary)
	if err != nil {
		return err
	}
	slog.Info("Preparing the pre-upgrade restore point (protected from backup pruning)...")
	snapshot, err := backup.PrepareRestorePoint(cfg, "Before upgrade to "+tag)
	if err != nil {
		return err
	}
	if !validator.UpgradeAllowed(needsResync, opts.AllowResync, snapshot != nil) {
		_ = snapshot.Discard()
		return resyncRequiredError(installedKind, targetKind)
	}
	// Stage both binaries on the target filesystem before stopping the service.
	staged, err := stageCopy(binary, cfg.BinaryPath())
	if err != nil {
		_ = snapshot.Discard()
		return err
	}
	defer func() { _ = os.Remove(staged) }()
	previous, err := stageCopy(cfg.BinaryPath(), cfg.BinaryPath())
	if err != nil {
		_ = snapshot.Discard()
		return err
	}
	defer func() { _ = os.Remove(previous) }()
	state, err := service.Status(cfg.ServiceName)
	if err != nil {
		_ = snapshot.Discard()
		return err
	}
	recoverOriginal := func(cause error) error {
		if state.Running() {
			slog.Info("Restarting the original node after upgrade failure...")
			cause = errors.Join(cause, service.Start(cfg.ServiceName))
		}
		return cause
	}
	slog.Info("Stopping " + cfg.ServiceName + " for the backup and upgrade...")
	// Stop also cancels pending starts and verifies the terminal state before
	// any chain data is copied or the installed binary is replaced.
	if err := service.Stop(cfg.ServiceName); err != nil {
		_ = snapshot.Discard()
		return recoverOriginal(err)
	}
	// The node ran until now and may have written its first chain data since the
	// check above.
	if !needsResync {
		_, hasChainData = validator.DetectDataDir(cfg.ZnnDir)
		needsResync = validator.InstallNeedsResync(installedKind, targetKind, currentEngine, hasChainData)
		if !validator.UpgradeAllowed(needsResync, opts.AllowResync, true) {
			_ = snapshot.Discard()
			return recoverOriginal(resyncRequiredError(installedKind, targetKind))
		}
	}

	slog.Info("Copying existing chain data into " + snapshot.Path() + "...")
	if err := snapshot.Capture(); err != nil {
		_ = snapshot.Discard()
		return recoverOriginal(err)
	}
	finish := func(operationErr error) error {
		slog.Info("Finishing the pre-upgrade restore point and SHA-256 sidecar...")
		archive, backupErr := snapshot.Finish()
		if archive != "" {
			slog.Info("Pre-upgrade restore point: " + archive)
		}
		return errors.Join(operationErr, backupErr)
	}
	recoveryID := filepath.Base(filepath.Dir(snapshot.Path()))

	if needsResync {
		slog.Info(fmt.Sprintf("Wiping %s chain data before installing %s (wallet and config.json are preserved)...", currentEngine, targetKind))
		if _, err := resync.Wipe(cfg.ZnnDir); err != nil {
			cause := finish(fmt.Errorf("wipe chain data: %w", err))
			return &health.Failure{RecoveryID: recoveryID, Cause: cause, Report: health.Report{Outcome: "failed", Before: before}}
		}
	}

	slog.Info("Installing the prepared node binary at " + cfg.BinaryPath() + " (keeping .previous)...")
	if err := os.Rename(previous, cfg.BinaryPath()+".previous"); err != nil {
		if needsResync {
			cause := finish(fmt.Errorf("save previous binary after chain wipe: %w", err))
			return &health.Failure{RecoveryID: recoveryID, Cause: cause, Report: health.Report{Outcome: "failed", Before: before}}
		}
		return finish(recoverOriginal(fmt.Errorf("save previous binary: %w", err)))
	}
	if err := os.Rename(staged, cfg.BinaryPath()); err != nil {
		if needsResync {
			cause := finish(fmt.Errorf("install node binary after chain wipe: %w", err))
			return &health.Failure{RecoveryID: recoveryID, Cause: cause, Report: health.Report{Outcome: "failed", Before: before}}
		}
		return finish(recoverOriginal(fmt.Errorf("install node binary: %w", err)))
	}
	slog.Info("Starting " + cfg.ServiceName + " with release " + tag + "...")
	startErr := service.Start(cfg.ServiceName)
	if startErr == nil {
		slog.Info("Checking that " + cfg.ServiceName + " is active...")
		st, err := service.Status(cfg.ServiceName)
		startErr = err
		if err == nil && st != service.Active {
			startErr = fmt.Errorf("service is %s after start", st)
		}
	}
	if startErr != nil {
		startErr = fmt.Errorf("new node could not be started: %w; previous binary: %s.previous; restore the pre-upgrade data before any downgrade", startErr, cfg.BinaryPath())
	}
	if err := finish(startErr); err != nil {
		if startErr == nil {
			return fmt.Errorf("node %s is running, but backup finalization failed: %w", tag, err)
		}
		return &health.Failure{RecoveryID: recoveryID, Cause: err, Report: health.Report{Outcome: "failed", Before: before}}
	}
	st, err := service.Status(cfg.ServiceName)
	if err != nil {
		return &health.Failure{RecoveryID: recoveryID, Cause: err, Report: health.Report{Outcome: "unknown", Before: before, Reasons: []string{"cannot confirm the upgraded service state"}}}
	}
	if st != service.Active {
		return &health.Failure{RecoveryID: recoveryID, Report: health.Report{Outcome: "failed", Before: before, Reasons: []string{fmt.Sprintf("upgraded service is %s", st)}}}
	}
	window := health.DefaultWindow
	if needsResync {
		window = ResyncHealthWindow
		slog.Info(fmt.Sprintf("Observing fresh genesis sync for at least %s; full resync continues in the background...", window))
	}
	report, err := checkHealth(context.Background(), cfg, before, expected, window)
	health.Write(os.Stderr, report)
	if err != nil {
		return &health.Failure{Report: report, RecoveryID: recoveryID, Cause: err}
	}
	if needsResync {
		logx.Success(fmt.Sprintf("Node switched to %s (%s); syncing from genesis (health: %s). Restore point %s preserves the previous node and chain data.", targetKind, tag, report.Outcome, recoveryID))
	} else {
		logx.Success(fmt.Sprintf("Node upgraded to %s; health is %s and restore point is complete", tag, report.Outcome))
	}
	return nil
}

// protectTransaction defers process termination until the transaction has
// finished or recovered. Child processes still receive terminal signals and
// return failures through the ordinary recovery paths.
func protectTransaction() func() {
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	stopped := make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		defer close(stopped)
		for {
			select {
			case sig := <-signals:
				slog.Warn("Received " + sig.String() + "; waiting for the upgrade or recovery to finish safely...")
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(signals)
		close(done)
		<-stopped
	}
}

func stageCopy(src, target string) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(target), ".nomctl-node-")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if err := fsx.CopyFile(src, path, 0o755); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
