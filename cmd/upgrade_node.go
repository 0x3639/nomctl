package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/0x3639/nomctl/internal/tui"
	"github.com/0x3639/nomctl/internal/ui"
	"github.com/0x3639/nomctl/internal/validator"
	"github.com/spf13/cobra"
)

var (
	flagNodeUpgradeKeep    string
	flagNodeUpgradeVersion string
	flagNodeUpgradeYes     bool
	flagNodeUpgradeSigned  bool
	flagNodeUpgradeV1Beta  bool
	flagNodeUpgradeResync  bool
	flagNodeUpgradeRepo    string
	flagNodeUpgradeBranch  string
)

var upgradeNodeCmd = &cobra.Command{
	Use:   "upgrade-node",
	Short: "Upgrade a node from source, --signed release, or --v1-beta release",
	Long: `By default, build the configured repository and branch while the node runs,
then create a protected restore point, install, start, and finish its archive. --repo and
--branch override NOMCTL_REPO_URL and NOMCTL_BRANCH_NAME. Requires an existing
node installation and preserves its service unit.

Use --signed to select a published release from zenon-network/go-zenon-releases
(newest first). Its GPG signature and SHA-256 are verified before stopping the
node. The same restore-point, installation, restart and archive sequence follows.

Use --v1-beta to upgrade or switch to a go-zenon-v1 (Early Beta) release from
0x3639/go-zenon-v1 (overridable via NOMCTL_V1_RELEASE_REPO). Releases are
verified via SHA256CHECKSUMS.txt and GitHub asset SHA-256 digests, and pinned
GPG verification is enforced automatically whenever SHA256CHECKSUMS.txt.asc is
published. Switching from go-zenon (goleveldb) to go-zenon-v1 (Pebble v2)
captures a full protected restore point, then wipes chain data (keeping wallet
and config.json) to perform a complete resync from genesis. Upgrading an
already-installed go-zenon-v1 node preserves Pebble chain data without resyncing.

--version requires --signed or --v1-beta and selects an exact published release tag.
--repo and --branch cannot be combined with --signed or --v1-beta.
--resync approves wiping incompatible chain data during non-interactive (--yes)
cross-engine switches; it is not required for same-engine upgrades.

Before any upgrade, a restore point is required. nomctl creates it automatically
to back up the current chain data and installed znnd so you can recover if needed.
It records the znnd version, commit, validator, storage engine, and SHA-256.
All paths check space before downtime. Wallet and config use a separate encrypted
backup.

Choose --restore-point-keep indefinite (default) to keep the point until you
delete it individually, or 1-30 days to make it eligible for manual pruning after
that time. Both actions are in Manage restore points; nothing is auto-deleted.

--yes skips prompts, using the configured source repository/branch by default or
the newest published release with --signed or --v1-beta. --yes does not skip the
required restore point or the --resync gate on storage-engine switches.`,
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
		if flagNodeUpgradeV1Beta {
			client, err := nodeupgrade.NewV1Client(cfg.V1ReleaseRepo, cfg.GitHubToken)
			if err != nil {
				return err
			}
			release, err := tui.ChooseNodeReleaseFor(cmd.Context(), client, flagNodeUpgradeVersion, "SELECT GO-ZENON-V1 (EARLY BETA) RELEASE:", interactive && !flagNodeUpgradeYes)
			if errors.Is(err, tui.ErrCancelled) {
				return errCancelled
			}
			if err != nil {
				return err
			}
			plan := nodeupgrade.PlanUpgrade(cfg, validator.KindGoZenonV1)
			allowResync := flagNodeUpgradeResync
			if !flagNodeUpgradeYes {
				ok, err := tui.ConfirmV1BetaUpgrade(cfg, client.Repository(), release, plan)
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
			return finishInteractiveChange(withLock("upgrade to go-zenon-v1", func() error {
				return nodeupgrade.RunWithOptions(cmd.Context(), cfg, client, release, nodeupgrade.Options{AllowResync: allowResync})
			}), interactive && !flagNodeUpgradeYes)
		}
		if !flagNodeUpgradeSigned {
			plan := nodeupgrade.PlanUpgrade(cfg, validator.KindForRepo(cfg.RepoURL))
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
		client := nodeupgrade.NewClient(cfg.GitHubToken)
		release, err := tui.ChooseNodeRelease(cmd.Context(), client, flagNodeUpgradeVersion, interactive && !flagNodeUpgradeYes)
		if errors.Is(err, tui.ErrCancelled) {
			return errCancelled
		}
		if err != nil {
			return err
		}
		plan := nodeupgrade.PlanUpgrade(cfg, validator.KindGoZenon)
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
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeVersion, "version", "", "install this published release tag (requires --signed or --v1-beta)")
	upgradeNodeCmd.Flags().BoolVarP(&flagNodeUpgradeYes, "yes", "y", false, "skip prompts; use configured source, or newest release with --signed or --v1-beta")
	upgradeNodeCmd.Flags().BoolVar(&flagNodeUpgradeSigned, "signed", false, "upgrade from a signed go-zenon release instead of source")
	upgradeNodeCmd.Flags().BoolVar(&flagNodeUpgradeV1Beta, "v1-beta", false, "upgrade or switch to a go-zenon-v1 (early beta) release")
	upgradeNodeCmd.Flags().BoolVar(&flagNodeUpgradeResync, "resync", false, "approve wiping incompatible chain data (after creating the restore point) when switching storage engines")
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeRepo, "repo", "", "source repository URL (incompatible with --signed and --v1-beta)")
	upgradeNodeCmd.Flags().StringVar(&flagNodeUpgradeBranch, "branch", "", "source branch (incompatible with --signed and --v1-beta)")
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
	if flagNodeUpgradeSigned && flagNodeUpgradeV1Beta {
		return fmt.Errorf("--signed and --v1-beta cannot be combined")
	}
	releaseMode := flagNodeUpgradeSigned || flagNodeUpgradeV1Beta
	if !releaseMode && cmd.Flags().Changed("version") {
		return fmt.Errorf("--version requires --signed or --v1-beta")
	}
	if releaseMode && (cmd.Flags().Changed("repo") || cmd.Flags().Changed("branch")) {
		return fmt.Errorf("--repo and --branch cannot be combined with --signed or --v1-beta")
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
