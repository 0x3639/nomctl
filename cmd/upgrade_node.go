package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/0x3639/nomctl/internal/tui"
	"github.com/0x3639/nomctl/internal/ui"
	"github.com/spf13/cobra"
)

var (
	flagNodeUpgradeKeep    string
	flagNodeUpgradeVersion string
	flagNodeUpgradeYes     bool
	flagNodeUpgradeSigned  bool
	flagNodeUpgradeRelease bool
	flagNodeUpgradeResync  bool
	flagNodeUpgradeRepo    string
	flagNodeUpgradeBranch  string
)

var upgradeNodeCmd = &cobra.Command{
	Use:   "upgrade-node",
	Short: "Upgrade a node from source, a --release, or a --signed v0.0.x release",
	Long: `By default, build the configured repository and branch while the node runs,
then create a protected restore point, install, start, and finish its archive. --repo and
--branch override NOMCTL_REPO_URL and NOMCTL_BRANCH_NAME. Requires an existing
node installation and preserves its service unit.

Use --release to install a published release from zenon-network/go-zenon,
including release candidates (newest first). Releases are verified via
SHA256CHECKSUMS.txt and GitHub asset SHA-256 digests, and pinned GPG
verification is enforced automatically whenever SHA256CHECKSUMS.txt.asc is
published. Chain data from v0.0.x nodes cannot be used: switching captures a
full protected restore point, then wipes chain data (keeping wallet and
config.json) and resyncs from genesis. Later upgrades between these releases,
including from a release candidate to the final version, keep chain data.

Use --signed to stay on v0.0.x with a signed release from
zenon-network/go-zenon-releases (newest first). Its GPG signature and SHA-256
are verified before stopping the node. The same restore-point, installation,
restart and archive sequence follows.

--version requires --release or --signed and selects an exact published release
tag. --repo and --branch cannot be combined with --release or --signed.
--resync approves wiping chain data during non-interactive (--yes) upgrades that
need a resync; it is not required, and nothing is wiped, for other upgrades.

Before any upgrade, a restore point is required. nomctl creates it automatically
to back up the current chain data and installed znnd so you can recover if needed.
It records the znnd version, commit, validator, storage engine, and SHA-256.
All paths check space before downtime. Wallet and config use a separate encrypted
backup.

Choose --restore-point-keep indefinite (default) to keep the point until you
delete it individually, or 1-30 days to make it eligible for manual pruning after
that time. Both actions are in Manage restore points; nothing is auto-deleted.

--yes skips prompts, using the configured source repository/branch by default or
the newest published release with --release or --signed. --yes does not skip the
required restore point or the --resync approval.`,
	Args:        cobra.NoArgs,
	Annotations: rootOnly(),
	RunE: func(cmd *cobra.Command, _ []string) error {
		interactive := ui.Interactive()
		if !interactive && !flagNodeUpgradeYes {
			return fmt.Errorf("non-interactive node upgrades require --yes")
		}
		if interactive && !flagNodeUpgradeYes && !cmd.Flags().Changed("restore-point-keep") {
			if err := tui.ChooseUpgradeRestorePointKeep(&cfg); err != nil {
				return err
			}
		}
		if flagNodeUpgradeRelease {
			client := nodeupgrade.NewReleaseClient(cfg.GitHubToken)
			release, err := tui.ChooseNodeRelease(cmd.Context(), client, flagNodeUpgradeVersion, interactive && !flagNodeUpgradeYes)
			if errors.Is(err, tui.ErrCancelled) {
				return errCancelled
			}
			if err != nil {
				return err
			}
			plan := nodeupgrade.PlanUpgrade(cfg, client.KindFor(release))
			allowResync := flagNodeUpgradeResync
			if !flagNodeUpgradeYes {
				ok, err := tui.ConfirmReleaseUpgrade(cfg, client.Repository(), release, plan)
				if errors.Is(err, tui.ErrCancelled) {
					return errCancelled
				}
				if err != nil {
					return err
				}
				if !ok {
					return errCancelled
				}
				if plan.NeedsResync {
					allowResync = true
				}
			}
			return finishInteractiveChange(withLock("upgrade to release", func() error {
				return nodeupgrade.RunWithOptions(cmd.Context(), cfg, client, release, nodeupgrade.Options{AllowResync: allowResync})
			}), interactive && !flagNodeUpgradeYes)
		}
		if !flagNodeUpgradeSigned {
			plan := nodeupgrade.PlanSourceUpgrade(cmd.Context(), cfg, cfg.RepoURL, cfg.BranchName)
			allowResync := flagNodeUpgradeResync
			if !flagNodeUpgradeYes {
				ok, err := tui.ConfirmSourceUpgradeWithPlan(cfg, plan)
				if errors.Is(err, tui.ErrCancelled) {
					return errCancelled
				}
				if err != nil {
					return err
				}
				if !ok {
					return errCancelled
				}
				if plan.NeedsResync {
					allowResync = true
				}
			}
			return finishInteractiveChange(withLock("upgrade node from source", func() error {
				return nodeupgrade.FromSourceWithOptions(cmd.Context(), cfg, cfg.RepoURL, cfg.BranchName, nodeupgrade.Options{AllowResync: allowResync})
			}), interactive && !flagNodeUpgradeYes)
		}
		client := nodeupgrade.NewSignedClient(cfg.GitHubToken)
		release, err := tui.ChooseNodeRelease(cmd.Context(), client, flagNodeUpgradeVersion, interactive && !flagNodeUpgradeYes)
		if errors.Is(err, tui.ErrCancelled) {
			return errCancelled
		}
		if err != nil {
			return err
		}
		plan := nodeupgrade.PlanUpgrade(cfg, client.KindFor(release))
		allowResync := flagNodeUpgradeResync
		if !flagNodeUpgradeYes {
			ok, err := tui.ConfirmNodeUpgradeWithPlan(cfg, release, plan)
			if errors.Is(err, tui.ErrCancelled) {
				return errCancelled
			}
			if err != nil {
				return err
			}
			if !ok {
				return errCancelled
			}
			if plan.NeedsResync {
				allowResync = true
			}
		}
		return finishInteractiveChange(withLock("upgrade node", func() error {
			return nodeupgrade.RunWithOptions(cmd.Context(), cfg, client, release, nodeupgrade.Options{AllowResync: allowResync})
		}), interactive && !flagNodeUpgradeYes)
	},
}

func init() {
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeKeep, "restore-point-keep", "indefinite", "restore point retention: 1-30 days or indefinite; deletion is always manual in the UI")
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeVersion, "version", "", "install this published release tag (requires --release or --signed)")
	upgradeNodeCmd.Flags().BoolVarP(&flagNodeUpgradeYes, "yes", "y", false, "skip prompts; use configured source, or newest release with --release or --signed")
	upgradeNodeCmd.Flags().BoolVar(&flagNodeUpgradeSigned, "signed", false, "upgrade from a signed v0.0.x release instead of source")
	upgradeNodeCmd.Flags().BoolVar(&flagNodeUpgradeRelease, "release", false, "upgrade or switch to a prebuilt go-zenon release")
	upgradeNodeCmd.Flags().BoolVar(&flagNodeUpgradeResync, "resync", false, "approve wiping chain data (after creating the restore point) when the upgrade needs a resync")
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeRepo, "repo", "", "source repository URL (incompatible with --release and --signed)")
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeBranch, "branch", "", "source branch (incompatible with --release and --signed)")
	applyFlags[upgradeNodeCmd] = applyNodeUpgradeFlags
	rootCmd.AddCommand(upgradeNodeCmd)
}

func applyNodeUpgradeFlags(cmd *cobra.Command) error {
	if cmd.Flags().Changed("restore-point-keep") {
		days, err := backup.ParseRestorePointKeep(flagNodeUpgradeKeep)
		if err != nil {
			return err
		}
		cfg.RestorePointKeepDays = days
	}
	if flagNodeUpgradeSigned && flagNodeUpgradeRelease {
		return fmt.Errorf("--release and --signed cannot be combined")
	}
	releaseMode := flagNodeUpgradeSigned || flagNodeUpgradeRelease
	if !releaseMode && cmd.Flags().Changed("version") {
		return fmt.Errorf("--version requires --release or --signed")
	}
	if releaseMode && (cmd.Flags().Changed("repo") || cmd.Flags().Changed("branch")) {
		return fmt.Errorf("--repo and --branch cannot be combined with --release or --signed")
	}
	if cmd.Flags().Changed("repo") {
		if strings.TrimSpace(flagNodeUpgradeRepo) == "" {
			return fmt.Errorf("--repo cannot be empty")
		}
		cfg.RepoURL = strings.TrimSpace(flagNodeUpgradeRepo)
	}
	if cmd.Flags().Changed("branch") {
		if strings.TrimSpace(flagNodeUpgradeBranch) == "" {
			return fmt.Errorf("--branch cannot be empty")
		}
		cfg.BranchName = strings.TrimSpace(flagNodeUpgradeBranch)
	}
	return cfg.Validate()
}
