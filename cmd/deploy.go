package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/0x3639/nomctl/internal/deploy"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/0x3639/nomctl/internal/tui"
	"github.com/0x3639/nomctl/internal/ui"
)

var (
	flagDeployRepo    string
	flagDeployBranch  string
	flagDeployRelease bool
	flagDeployVersion string
	flagDeployYes     bool
	flagDeployResync  bool
)

var deployCmd = &cobra.Command{
	Use:   "deploy",
	Short: "Deploy a node from source, or use --release for a prebuilt release",
	Long: `By default, installs build dependencies and the Go toolchain, clones the
repository, builds the node binary, installs it, creates and enables the
systemd unit and starts the service.

Use --release to deploy a prebuilt release from zenon-network/go-zenon,
including release candidates, without building from source. Checksums are
verified before installing. The new node syncs from genesis: chain data left by
another node is wiped only with --resync, or after you confirm it. If a node is
already installed, use "nomctl upgrade-node --release" instead so a protected
restore point is created before switching.`,
	Args:        cobra.NoArgs,
	Annotations: rootOnly(),
	RunE: func(cmd *cobra.Command, _ []string) error {
		if !flagDeployRelease {
			return withLock("deploy", func() error { return deploy.Run(cfg, flagDeployRepo, flagDeployBranch) })
		}
		interactive := ui.Interactive()
		if !interactive && !flagDeployYes {
			return fmt.Errorf("non-interactive --release deploys require --yes")
		}
		client := nodeupgrade.NewReleaseClient(cfg.GitHubToken)
		release, err := tui.ChooseNodeRelease(cmd.Context(), client, flagDeployVersion, interactive && !flagDeployYes)
		if errors.Is(err, tui.ErrCancelled) {
			return errCancelled
		}
		if err != nil {
			return err
		}
		needsResync := nodeupgrade.DeployNeedsResync(cfg, client.KindFor(release))
		allowResync := flagDeployResync
		if !flagDeployYes {
			ok, err := tui.ConfirmReleaseDeploy(cfg, client.Repository(), release, needsResync, false)
			if errors.Is(err, tui.ErrCancelled) {
				return errCancelled
			}
			if err != nil {
				return err
			}
			if !ok {
				return errCancelled
			}
			if needsResync {
				allowResync = true
			}
		}
		return withLock("deploy release", func() error {
			return nodeupgrade.DeployRelease(cmd.Context(), cfg, client, release, nodeupgrade.DeployOptions{AllowResync: allowResync})
		})
	},
}

func init() {
	deployCmd.Flags().StringVar(&flagDeployRepo, "repo", "", "git repository URL (NOMCTL_REPO_URL; incompatible with --release)")
	deployCmd.Flags().StringVar(&flagDeployBranch, "branch", "", "git branch name (NOMCTL_BRANCH_NAME; incompatible with --release)")
	deployCmd.Flags().BoolVar(&flagDeployRelease, "release", false, "deploy a prebuilt go-zenon release instead of building source")
	deployCmd.Flags().StringVar(&flagDeployVersion, "version", "", "install this release tag (requires --release)")
	deployCmd.Flags().BoolVarP(&flagDeployYes, "yes", "y", false, "skip prompts; use the newest release with --release")
	deployCmd.Flags().BoolVar(&flagDeployResync, "resync", false, "approve wiping leftover chain data (keeps wallet and config; requires --release)")
	applyFlags[deployCmd] = applyDeployFlags
	rootCmd.AddCommand(deployCmd)
}

func applyDeployFlags(cmd *cobra.Command) error {
	if !flagDeployRelease && cmd.Flags().Changed("version") {
		return fmt.Errorf("--version requires --release")
	}
	if !flagDeployRelease && cmd.Flags().Changed("resync") {
		return fmt.Errorf("--resync requires --release")
	}
	if flagDeployRelease && (cmd.Flags().Changed("repo") || cmd.Flags().Changed("branch")) {
		return fmt.Errorf("--repo and --branch cannot be combined with --release")
	}
	if cmd.Flags().Changed("repo") {
		if strings.TrimSpace(flagDeployRepo) == "" {
			return fmt.Errorf("--repo cannot be empty")
		}
		flagDeployRepo = strings.TrimSpace(flagDeployRepo)
	}
	if cmd.Flags().Changed("branch") {
		if strings.TrimSpace(flagDeployBranch) == "" {
			return fmt.Errorf("--branch cannot be empty")
		}
		flagDeployBranch = strings.TrimSpace(flagDeployBranch)
	}
	if cmd.Flags().Changed("version") {
		if strings.TrimSpace(flagDeployVersion) == "" {
			return fmt.Errorf("--version cannot be empty")
		}
		flagDeployVersion = strings.TrimSpace(flagDeployVersion)
	}
	return cfg.Validate()
}
