package tui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/huh"

	"github.com/0x3639/nomctl/internal/analytics"
	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/bootstrap"
	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/deploy"
	"github.com/0x3639/nomctl/internal/doctor"
	"github.com/0x3639/nomctl/internal/fsx"
	"github.com/0x3639/nomctl/internal/lock"
	"github.com/0x3639/nomctl/internal/nodeconfig"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/0x3639/nomctl/internal/orchestrator"
	"github.com/0x3639/nomctl/internal/preflight"
	"github.com/0x3639/nomctl/internal/producer"
	"github.com/0x3639/nomctl/internal/restore"
	"github.com/0x3639/nomctl/internal/resync"
	"github.com/0x3639/nomctl/internal/service"
	"github.com/0x3639/nomctl/internal/support"
	"github.com/0x3639/nomctl/internal/ui"
	"github.com/0x3639/nomctl/internal/validator"
	"github.com/0x3639/nomctl/internal/walletbackup"
)

// Action identifies a menu entry.
type Action string

// Menu actions, in display order.
const (
	ActionDeploy      Action = "deploy"
	ActionUpgradeNode Action = "upgrade-node"
	ActionRestart     Action = "restart"
	ActionStop        Action = "stop"
	ActionStart       Action = "start"
	ActionMonitor     Action = "monitor"
	ActionStatus      Action = "status"
	ActionDoctor      Action = "doctor"
	ActionAlerts      Action = "alerts"
	ActionSupport     Action = "support"
	ActionResync      Action = "resync"
	ActionRestore     Action = "restore"
	ActionBootstrap   Action = "bootstrap"
	ActionPillarDep   Action = "pillar-deploy"
	ActionConfig      Action = "config"
	ActionAnalytics   Action = "analytics"
	ActionExit        Action = "exit"
)

func printBanner() {
	fmt.Fprintln(os.Stderr, ui.StyleBanner.Render(ui.Banner))
	fmt.Fprintln(os.Stderr, ui.StyleSubtitle.Render("Zenon Network · NoM node control"))
	fmt.Fprintln(os.Stderr)
}

var preflightChecks = preflight.Run

// setupPreflight is used only by deployment and analytics setup. Opening the
// menu or using service, configuration and recovery actions must not depend
// on Internet access or change the host's time synchronization settings.
func setupPreflight(cfg config.Config) error {
	if cfg.SkipPreflight {
		return nil
	}
	ui.Section(os.Stderr, "==== PRE-FLIGHT CHECKS ====")
	if err := preflightChecks(); err != nil {
		return fmt.Errorf("pre-flight check failed: %w", err)
	}
	ui.Success("Pre-flight checks complete. Systems nominal. Go for launch.")
	return nil
}

// Dispatch runs one menu action interactively.
func Dispatch(cfg *config.Config, action Action) error {
	switch action {
	case ActionUpgradeNode:
		return UpgradeNode(*cfg)
	case ActionDeploy:
		return Deploy(*cfg)
	case ActionDeployRelease:
		return DeployRelease(*cfg)
	case ActionUpgradeSource:
		return UpgradeSource(*cfg)
	case ActionUpgradeRelease:
		return UpgradeRelease(*cfg)
	case ActionUpgradeNomctl:
		return upgradeNomctl()
	case ActionWalletBackup:
		return WalletBackup(*cfg)
	case ActionWalletRestore:
		return WalletRestore(*cfg)
	case ActionCreatePoint:
		return CreateRestorePoint(*cfg)
	case ActionRestorePoint:
		return RestorePoint(*cfg)
	case ActionManagePoints:
		return ManageRestorePoints(*cfg)
	case ActionManageBackups:
		return ManageBackups(*cfg)
	case ActionBackupSchedule:
		return BackupScheduleMenu(cfg)
	case ActionMigration:
		return MigrationMenu(*cfg)
	case ActionVerifyRecovery:
		return VerifyRecoveryFiles(*cfg)
	case ActionPillarSetup:
		return PillarSetup(*cfg)
	case ActionPillarStatus:
		return PillarStatus(*cfg)
	case ActionOrchInstall:
		return OrchestratorInstall(*cfg)
	case ActionOrchUpgrade:
		return OrchestratorUpgrade(*cfg)
	case ActionOrchBackup:
		return OrchestratorBackupSync(*cfg)
	case ActionOrchCopySync:
		return OrchestratorCopySync(*cfg)
	case ActionOrchConfig:
		return OrchestratorEditConfig(*cfg)
	case ActionOrchTemplates:
		return OrchestratorSyncTemplates(*cfg)
	case ActionOrchStatus, ActionOrchLogs, ActionOrchReset:
		return OrchestratorAction(*cfg, action)
	case ActionRestart:
		return withLock("restart", func() error { return service.Restart(cfg.ServiceName) })
	case ActionStop:
		return withLock("stop", func() error { return service.Stop(cfg.ServiceName) })
	case ActionStart:
		return withLock("start", func() error { return service.Start(cfg.ServiceName) })
	case ActionMonitor:
		return Monitor(*cfg, true, 20)
	case ActionStatus:
		return Top(*cfg, 2*time.Second, PillarName(), nil)
	case ActionDoctor:
		return CheckNode(*cfg)
	case ActionAlerts:
		return AlertsAction()
	case ActionSupport:
		return SupportBundle(*cfg)
	case ActionResync:
		return Resync(*cfg)
	case ActionRollback:
		return Rollback(*cfg)
	case ActionRestore:
		return Restore(*cfg)
	case ActionBootstrap:
		return Bootstrap(*cfg)
	case ActionAnalytics:
		if err := setupPreflight(*cfg); err != nil {
			return err
		}
		return analytics.Install(*cfg)
	case ActionConfig:
		return ConfigMenu(*cfg)
	case ActionPillarDep:
		return PillarDeploy(*cfg)
	case ActionExit:
		return nil
	}
	return fmt.Errorf("unknown action %q", action)
}

// Version is the nomctl version string recorded in support bundles; the cmd
// package sets it at startup.
var Version = "dev"

// CheckNode shares the command-line report, with external probes off by default.
func CheckNode(cfg config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintln(os.Stderr, "Checking node health; observing progress for 10s… (Ctrl+C cancels)")
	r, err := doctor.Run(ctx, cfg, doctor.Options{Wait: doctor.DefaultWait})
	if err != nil {
		return err
	}
	return doctor.Write(os.Stderr, r, false)
}

// PillarName is installed by the cmd package; it returns the configured
// pillar name for the dashboard.
var PillarName = func() string { return "" }

// AlertsSetup and AlertsStatus are installed by the cmd package so the menu
// can reuse the command implementations without an import cycle.
var (
	AlertsSetup  func() error
	AlertsStatus func() error
	AlertsPaired func() bool
)

// AlertsAction runs setup when unpaired, otherwise shows status.
func AlertsAction() error {
	if AlertsSetup == nil || AlertsStatus == nil || AlertsPaired == nil {
		return errors.New("alerts are not available in this build")
	}
	if AlertsPaired() {
		return AlertsStatus()
	}
	return AlertsSetup()
}

// ProducerPrompts answers producer.Setup's questions from the terminal.
func ProducerPrompts() producer.Prompts {
	return producer.Prompts{
		KeepExisting: func(address string) (bool, error) {
			return Confirm("A producer is already configured: " + address + "\nKeep it?")
		},
		PasswordFor: func(path string, attempt int) (string, error) {
			title := "Password for the existing key file " + path
			if attempt > 1 {
				title += fmt.Sprintf(" (attempt %d of 3)", attempt)
			}
			return Secret(title)
		},
	}
}

// RetryEdit asks whether to reopen the editor after a validation failure.
func RetryEdit(problem error) (bool, error) {
	fmt.Fprintln(os.Stderr, ui.StyleBox.Width(76).Render("config.json is not valid:\n\n"+problem.Error()))
	return Confirm("Reopen the editor and fix it? (No discards the edit)")
}

// ConfigMenu shows config.json actions.
func ConfigMenu(cfg config.Config) error {
	path := producer.ConfigPath(cfg.ZnnDir)
	choice, err := Select("config.json", []huh.Option[string]{
		huh.NewOption("Show every setting", "show"),
		huh.NewOption("Set one setting", "set"),
		huh.NewOption("Edit in $EDITOR", "edit"),
		huh.NewOption("Back", "back"),
	})
	if err != nil {
		return err
	}
	switch choice {
	case "show":
		d, err := nodeconfig.Load(path)
		if err != nil {
			return err
		}
		for _, s := range nodeconfig.Schema {
			v, fromFile := nodeconfig.Effective(d, s)
			if s.Reserved != "" && !fromFile {
				continue
			}
			text := nodeconfig.Format(v)
			if s.Key == "Producer.Password" {
				text = "********"
			}
			src := "default"
			if fromFile {
				src = "file"
			}
			fmt.Fprintf(os.Stderr, "%-22s %-8s %s\n", s.Key, src, text)
		}
		if err := nodeconfig.ValidateStrict(d); err != nil {
			fmt.Fprintln(os.Stderr, "\nProblems:\n  "+strings.ReplaceAll(err.Error(), "\n", "\n  "))
		}
		return nil
	case "set":
		return withLock("config", func() error { return configSet(cfg, path) })
	case "edit":
		return withLock("config", func() error {
			outcome, backup, err := nodeconfig.Edit(path, EditorRunner, RetryEdit, time.Now())
			if err != nil {
				return err
			}
			switch outcome {
			case nodeconfig.EditUnchanged:
				slog.Info("No changes.")
				return nil
			case nodeconfig.EditAborted:
				slog.Warn("Edit discarded; config.json is unchanged.")
				return nil
			}
			ui.Success("config.json written (previous file: " + backup + ")")
			return offerRestart(cfg)
		})
	}
	return nil
}

// EditorRunner opens path in the user's editor; the cmd package sets it.
var EditorRunner nodeconfig.Editor = func(string) error { return errors.New("no editor available") }

func configSet(cfg config.Config, path string) error {
	d, err := nodeconfig.Load(path)
	if err != nil {
		return err
	}
	opts := make([]huh.Option[string], 0, len(nodeconfig.Schema))
	for _, s := range nodeconfig.Schema {
		if s.Reserved != "" {
			continue
		}
		v, _ := nodeconfig.Effective(d, s)
		opts = append(opts, huh.NewOption(fmt.Sprintf("%-22s %s", s.Key, nodeconfig.Format(v)), s.Key))
	}
	key, err := Select("Which setting?", opts)
	if err != nil {
		return err
	}
	s, _ := nodeconfig.Lookup(key)
	current, _ := nodeconfig.Effective(d, s)
	text, err := Input(key+" ("+s.Kind.String()+"): "+s.Help, nodeconfig.Format(current))
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		text = nodeconfig.Format(current)
	}
	value, err := nodeconfig.ParseValue(s, text)
	if err != nil {
		return err
	}
	if err := d.Set(key, value); err != nil {
		return err
	}
	backup, err := nodeconfig.Save(path, d, time.Now())
	if err != nil {
		return err
	}
	ui.Success(key + " = " + nodeconfig.Format(value) + " (previous file: " + backup + ")")
	return offerRestart(cfg)
}

func offerRestart(cfg config.Config) error {
	if !service.IsActive(cfg.ServiceName) {
		return nil
	}
	ok, err := Confirm(cfg.ServiceName + " reads config.json at start. Restart it now?")
	if err != nil || !ok {
		return err
	}
	return service.Restart(cfg.ServiceName)
}

// WalletBackup asks for a passphrase and writes an encrypted wallet backup.
func WalletBackup(cfg config.Config) error {
	p, err := WalletPassphrase(true)
	if err != nil {
		return err
	}
	var res walletbackup.Result
	// The lock is taken after the prompts so a waiting prompt blocks nothing.
	err = withLock("backup wallet", func() error {
		var err error
		res, err = walletbackup.Create(cfg, walletbackup.Options{Passphrase: p})
		return err
	})
	if err != nil {
		return err
	}
	ui.Success("Wallet backup written: " + res.Path)
	fmt.Fprintln(os.Stderr, "Contains "+strings.Join(res.Files, ", ")+". Copy it off this machine and keep the passphrase with it.")
	return nil
}

// WalletRestore picks a wallet backup, asks for its passphrase, restores
// it and restarts a previously running node while holding the operation lock.
func WalletRestore(cfg config.Config) error {
	infos, err := walletbackup.List(cfg)
	if err != nil {
		return err
	}
	if len(infos) == 0 {
		return fmt.Errorf("no wallet backups in %s; use: sudo nomctl restore wallet FILE for one kept elsewhere", walletbackup.Dir(cfg))
	}
	opts := make([]huh.Option[string], 0, len(infos))
	for _, i := range infos {
		label := filepath.Base(i.Path) + "  " + i.ModTime.Format("2006-01-02 15:04")
		opts = append(opts, huh.NewOption(label, i.Path))
	}
	path, err := Select("Which wallet backup?", opts)
	if err != nil {
		return err
	}
	passphrase := ""
	if strings.HasSuffix(path, ".age") {
		if passphrase, err = WalletPassphrase(false); err != nil {
			return err
		}
	}
	archive, err := walletbackup.Open(path, passphrase)
	if err != nil {
		return err
	}
	ok, err := Confirm("Replace the whole wallet directory and config.json with this backup?\nThe node is stopped before replacement and restarted afterward if it was running.\nCurrent files are kept in a recovery directory under the node data directory.")
	if err != nil || !ok {
		return err
	}
	var res walletbackup.RestoreResult
	err = withLock("restore wallet", func() error {
		var err error
		res, err = walletbackup.Restore(cfg, archive, true, time.Now())
		return err
	})
	if err != nil {
		if res.SafetyDir != "" {
			fmt.Fprintln(os.Stderr, "Wallet recovery directory: "+res.SafetyDir)
		}
		return err
	}
	ui.Success("Restored " + strings.Join(res.Files, ", ") + " (previous files: " + res.SafetyDir + ")")
	return nil
}

// PillarDeploy runs the one-step Pillar deployment and prints the result.
// The first option matches what "nomctl pillar deploy" installs: v0.0.x until a
// final go-zenon release is published. A release always asks for confirmation.
func PillarDeploy(cfg config.Config) error {
	if err := setupPreflight(cfg); err != nil {
		return err
	}
	ctx := context.Background()
	client := nodeupgrade.NewReleaseClient(cfg.GitHubToken)
	options := []huh.Option[string]{
		huh.NewOption("go-zenon v0.0.x — official master built from source", string(validator.KindLegacy)),
		huh.NewOption("go-zenon release — prebuilt and verified, syncs from genesis", string(validator.KindGoZenon)),
	}
	// Only the order depends on this lookup, so a failure keeps both choices.
	if _, final, err := nodeupgrade.DefaultRelease(ctx, cfg, client, false); err != nil {
		slog.Debug("final release lookup failed", "err", err)
	} else if final {
		slices.Reverse(options)
	}
	choice, err := Select("SELECT VALIDATOR FOR PILLAR DEPLOYMENT:", options)
	if err != nil {
		return err
	}
	if validator.Kind(choice) == validator.KindGoZenon {
		release, err := ChooseNodeRelease(ctx, client, "", true)
		if err != nil {
			return err
		}
		needsResync := nodeupgrade.DeployNeedsResync(cfg, client.KindFor(release))
		ok, err := ConfirmReleaseDeploy(cfg, client.Repository(), release, needsResync, true)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCancelled
		}
		ui.Section(os.Stderr, "==== DEPLOY A PILLAR: go-zenon "+release.Tag+" + producer key ====")
		var res producer.Result
		err = withLock("pillar deploy", func() error {
			var err error
			res, err = producer.DeployWith(cfg, func(c config.Config) error {
				return nodeupgrade.DeployRelease(ctx, c, client, release, nodeupgrade.DeployOptions{AllowResync: needsResync})
			}, producer.Options{Prompts: ProducerPrompts()})
			return err
		})
		if err != nil {
			return err
		}
		printProducer(res)
		return nil
	}
	ui.Section(os.Stderr, "==== DEPLOY A PILLAR: go-zenon master + producer key ====")
	var res producer.Result
	err = withLock("pillar deploy", func() error {
		var err error
		res, err = producer.Deploy(cfg, producer.Options{Prompts: ProducerPrompts()})
		return err
	})
	if err != nil {
		return err
	}
	printProducer(res)
	return nil
}

func printProducer(res producer.Result) {
	fmt.Fprintf(os.Stderr, "\nProducer address  %s\nKey file          %s\n", res.Address, res.KeyFile)
	if res.Password != "" {
		fmt.Fprintf(os.Stderr, "Password          %s\n                  (also stored in config.json; keep a copy elsewhere)\n", res.Password)
	}
	fmt.Fprintln(os.Stderr, "\n"+producer.NextSteps(res.Address))
}

// PillarSetup creates or configures the producer key.
func PillarSetup(cfg config.Config) error {
	var res producer.Result
	err := withLock("pillar", func() error {
		var err error
		res, err = producer.Setup(cfg, producer.Options{Prompts: ProducerPrompts()})
		return err
	})
	if err != nil {
		return err
	}
	printProducer(res)
	return nil
}

// PillarStatus shows the producer configuration without revealing its password.
func PillarStatus(cfg config.Config) error {
	pc, err := producer.ReadConfig(producer.ConfigPath(cfg.ZnnDir))
	if err != nil {
		return err
	}
	if pc == nil {
		fmt.Fprintln(os.Stderr, "No producer configured.")
		return nil
	}
	fmt.Fprintf(os.Stderr, "Producer address  %s\nKey file          %s, index %d\nPassword          stored in config.json (nomctl pillar status --show-password)\n", pc.Address, producer.KeyFilePath(cfg.ZnnDir), pc.Index)
	return nil
}

// OrchestratorAction checks installation before performing a submenu action.
func OrchestratorAction(cfg config.Config, action Action) error {
	installed, err := orchestrator.Installed(cfg)
	if err != nil {
		return err
	}
	if !installed {
		return orchestrator.ErrNotInstalled
	}
	switch action {
	case ActionOrchReset:
		return OrchestratorHardReset(cfg)
	case ActionOrchLogs:
		return MonitorUnit(cfg.OrchestratorService, true, 20)
	case ActionOrchStatus:
		st, err := service.Status(cfg.OrchestratorService)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: %s\n", cfg.OrchestratorService, st)
		return nil
	}
	return fmt.Errorf("unknown orchestrator action %q", action)
}

// OrchestratorHardReset confirms, then runs the hard reset.
func OrchestratorHardReset(cfg config.Config) error {
	ok, err := Confirm(orchestrator.ConfirmText)
	if err != nil {
		return err
	}
	if !ok {
		slog.Warn("Hard reset cancelled by user")
		return nil
	}
	// The lock is taken only now so the prompt never holds it.
	return withLock("orchestrator hard-reset", func() error { return orchestrator.HardReset(cfg) })
}

// SupportBundle collects a bundle with defaults and prints where it went.
func SupportBundle(cfg config.Config) error {
	res, err := support.Collect(context.Background(), cfg, support.Options{Version: Version})
	if err != nil {
		return err
	}
	ui.Success("Support bundle created")
	fmt.Fprintf(os.Stderr, "\nDiagnostics directory: %s\nBundle:                %s\nCrash markers:         %s\n\nReview the bundle before sharing; configuration contents are never collected.\n", res.Dir, res.Archive, res.Markers)
	return nil
}

var operationLockPath = lock.DefaultPath

// withLock serialises service control and node-data operations with the CLI
// commands and the scheduled backup job.
func withLock(operation string, fn func() error) error {
	l, err := lock.Acquire(operationLockPath, operation)
	if err != nil {
		return err
	}
	defer l.Release()
	return fn()
}

// Monitor ports monitor.sh: follow the journal, or show the last lines with
// a warning when the service is not running.
func Monitor(cfg config.Config, follow bool, lines int) error {
	return MonitorUnit(cfg.ServiceName, follow, lines)
}

// MonitorUnit is Monitor for any systemd unit.
func MonitorUnit(name string, follow bool, lines int) error {
	if follow && !service.IsActive(name) {
		slog.Warn(fmt.Sprintf("%s service is not running. Showing last %d log lines:", name, lines))
		follow = false
	}
	if follow {
		fmt.Fprintln(os.Stderr, ui.StyleBox.Render(fmt.Sprintf("Monitoring %s logs. Press Ctrl+C to stop.", name)))
	}
	return service.Logs(name, follow, lines)
}

// Deploy asks for repository and branch, then runs the deploy.
func Deploy(cfg config.Config) error {
	if err := setupPreflight(cfg); err != nil {
		return err
	}
	repoURL, branch, err := PickSource(cfg)
	if err != nil {
		return err
	}
	return withLock("deploy", func() error { return deploy.Run(cfg, repoURL, branch) })
}

// branchLabel names the node each main branch of the official repository builds.
func branchLabel(repoURL, branch string) string {
	if repoURL == validator.GoZenonRepoURL {
		switch branch {
		case validator.LegacyBranch:
			return branch + " → go-zenon v0.0.x"
		case validator.GoZenonBranch:
			return branch + " → go-zenon (syncs from genesis)"
		}
	}
	return branch
}

// PickSource selects a repository and branch for deployment or upgrade.
func PickSource(cfg config.Config) (string, string, error) {
	opts := make([]huh.Option[string], 0, len(deploy.RepoChoices)+1)
	for _, c := range deploy.RepoChoices {
		opts = append(opts, huh.NewOption(fmt.Sprintf("%s → %s", c.Label, c.URL), c.URL))
	}
	opts = append(opts, huh.NewOption("custom → Provide a custom repository URL", "custom"))
	repoURL, err := Select("SELECT A REPOSITORY:", opts)
	if err != nil {
		return "", "", fmt.Errorf("repository selection cancelled: %w", err)
	}
	if repoURL == "custom" {
		custom, err := Input("Repository URL", "https://github.com/user/repo.git")
		if err != nil {
			return "", "", err
		}
		custom = strings.TrimSpace(custom)
		if custom == "" {
			repoURL = cfg.RepoURL
			slog.Info("No URL provided, using default: " + repoURL)
		} else {
			repoURL = custom
			slog.Info("Using custom repository: " + repoURL)
		}
	} else {
		ui.Success("You selected repository: " + repoURL)
	}

	slog.Info("Fetching branches from " + repoURL)
	var branches []string
	if err := ui.Step("Fetching branches...", func() error {
		var err error
		branches, err = deploy.ListBranches(repoURL)
		return err
	}); err != nil {
		return "", "", err
	}
	bopts := make([]huh.Option[string], 0, len(branches))
	for _, b := range branches {
		bopts = append(bopts, huh.NewOption(branchLabel(repoURL, b), b))
	}
	branch, err := Select("SELECT A BRANCH:", bopts)
	if err != nil {
		return "", "", fmt.Errorf("branch selection cancelled: %w", err)
	}
	ui.Success("You selected branch: " + branch)

	return repoURL, branch, nil
}

// Resync asks for confirmation before wiping chain data.
func Resync(cfg config.Config) error {
	ok, err := Confirm(resync.ConfirmText)
	if err != nil {
		return err
	}
	if !ok {
		slog.Warn("Resync cancelled by user")
		return nil
	}
	return withLock("resync", func() error { return resync.Run(cfg) })
}

// Bootstrap asks for the snapshot URL and whether to keep the previous
// data, confirms, then installs the snapshot.
func Bootstrap(cfg config.Config) error {
	url, err := Input("Snapshot URL (.zip; a .hash sidecar must sit next to it)", cfg.BootstrapURL)
	if err != nil {
		return err
	}
	url = strings.TrimSpace(url)
	if url == "" {
		url = cfg.BootstrapURL
	}
	if err := bootstrap.ValidateURL(url); err != nil {
		return err
	}
	keep, err := Confirm("Keep a copy of the current chain data under " + backup.RestoreDir(cfg) + "?\n(Answer No on a disk too small for both copies.)")
	if err != nil {
		return err
	}
	ok, err := Confirm(bootstrap.ConfirmText)
	if err != nil {
		return err
	}
	if !ok {
		slog.Warn("Bootstrap cancelled by user")
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return withLock("bootstrap", func() error {
		return bootstrap.Run(ctx, cfg, bootstrap.Options{URL: url, Discard: !keep})
	})
}

// Restore lets the user pick an archive and restores it.
func Restore(cfg config.Config) error {
	for {
		archive, err := PickBackup(cfg)
		if err != nil {
			return err
		}
		ok, err := Confirm("Restore chain data from " + archive + "?\nThis restores data only; the installed znnd and its version stay unchanged.\nCurrent chain data is kept as a recovery copy.")
		if err != nil {
			return err
		}
		if !ok {
			return ErrCancelled
		}
		// The picker runs outside the lock, so a scheduled backup may have
		// pruned the chosen archive meanwhile: check under the lock and
		// offer the list again rather than failing.
		gone := false
		err = withLock("restore", func() error {
			if !fsx.Exists(archive) {
				gone = true
				return nil
			}
			return restore.WithHealth(cfg, archive)
		})
		if err != nil || !gone {
			return RecoverChange(cfg, err)
		}
		slog.Warn(archive + " was removed by a backup run in the meantime; pick another")
	}
}

var (
	reMaxBackups = regexp.MustCompile(`^[1-9][0-9]?$`)
	reDays       = regexp.MustCompile(`^[1-9][0-9]*$`)
	reHour       = regexp.MustCompile(`^([0-9]|1[0-9]|2[0-3])$`)
)

// BackupSchedule collects settings without taking a backup or holding the lock.
func BackupSchedule(current *config.Config) error {
	saved, err := backup.ReadSchedule()
	if err != nil {
		return err
	}
	next := *current
	if saved != nil {
		next.BackupDir = saved.Directory
		next.BackupHour = saved.Hour
		next.BackupRetentionDays = saved.RetentionDays
	}
	cfg := &next

	fmt.Fprintln(os.Stderr, "Daily local backups keep 7 days by default (maximum 30). Old chain backups may be pruned sooner to keep disk usage at or below 75%.")
	fmt.Fprintln(os.Stderr, "Setup installs cron if missing on Debian/Ubuntu, then enables and checks the scheduler.")
	for {
		days, err := Input("How many days should local backups be kept? (1-30) ➜", strconv.Itoa(cfg.BackupRetentionDays))
		if err != nil {
			return err
		}
		if strings.TrimSpace(days) == "" {
			break
		}
		n, valid := ParseMaxBackups(days)
		if !valid {
			slog.Warn("Enter a number from 1 to 30.")
			continue
		}
		cfg.BackupRetentionDays = n
		break
	}
	defaultHour := cfg.BackupHour
	if defaultHour < 0 {
		defaultHour = 2
	}
	for {
		hour, err := Input("Daily backup hour (0-23, server time) ➜", strconv.Itoa(defaultHour))
		if err != nil {
			return err
		}
		if strings.TrimSpace(hour) == "" {
			hour = strconv.Itoa(defaultHour)
		}
		h, valid := ParseHour(hour)
		if !valid {
			slog.Warn("Enter an hour from 0 to 23.")
			continue
		}
		cfg.BackupHour = h
		break
	}
	directory, err := Input("Backup destination (absolute path) ➜", cfg.BackupDir)
	if err != nil {
		return err
	}
	if strings.TrimSpace(directory) != "" {
		cfg.BackupDir = directory
	}
	if err := withLock("schedule backups", func() error {
		if err := backup.CheckScheduleUnchanged(saved); err != nil {
			return err
		}
		if saved == nil {
			return backup.LocalSchedule(*cfg)
		}
		return backup.EditLocalSchedule(backup.ScheduleChanges{Hour: &cfg.BackupHour, RetentionDays: &cfg.BackupRetentionDays, Directory: &cfg.BackupDir})
	}); err != nil {
		return err
	}
	next.MaxBackups = 30
	next.BackupCadenceDays = 0
	*current = next
	return nil
}

// ParseMaxBackups validates a 1-30 input the way the bash prompt did.
func ParseMaxBackups(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if !reMaxBackups.MatchString(s) {
		return 0, false
	}
	n, _ := strconv.Atoi(s)
	return n, n <= 30
}

// ParseCadenceDays validates a 1-365 input.
func ParseCadenceDays(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if !reDays.MatchString(s) {
		return 0, false
	}
	n, _ := strconv.Atoi(s)
	return n, n <= 365
}

// ParseHour validates a 0-23 input.
func ParseHour(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if !reHour.MatchString(s) {
		return 0, false
	}
	n, _ := strconv.Atoi(s)
	return n, true
}
