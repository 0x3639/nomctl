package cmd

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"

	"github.com/0x3639/nomctl/internal/config"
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
	Short: "Deploy a node from the final go-zenon release or from source",
	Long: `Installs the node binary, creates and enables the systemd unit and starts the
service.

On a server without a node, the newest final go-zenon release is installed once
one is published. Until then, or when --repo, --branch or the matching
NOMCTL_REPO_URL and NOMCTL_BRANCH_NAME settings choose a source, the node is
built from source with a managed Go toolchain. An installed node is always
rebuilt from source. To build v0.0.x, use --branch master.

Use --release to choose any prebuilt release from zenon-network/go-zenon,
including release candidates, without building from source. Checksums are
verified before installing. The new node syncs from genesis: chain data left by
another node is wiped only with --resync, or after you confirm it. If a node is
already installed, use "nomctl upgrade-node --release" instead so a protected
restore point is created before switching.`,
	Args:        cobra.NoArgs,
	Annotations: rootOnly(),
	RunE: func(cmd *cobra.Command, _ []string) error {
		interactive := ui.Interactive()
		ask := interactive && !flagDeployYes
		client := nodeupgrade.NewReleaseClient(cfg.GitHubToken)
		var release nodeupgrade.Release
		var err error
		if flagDeployRelease {
			if !interactive && !flagDeployYes {
				return fmt.Errorf("non-interactive --release deploys require --yes")
			}
			release, err = tui.ChooseNodeRelease(cmd.Context(), client, flagDeployVersion, ask)
			if errors.Is(err, tui.ErrCancelled) {
				return errCancelled
			}
			if err != nil {
				return err
			}
		} else {
			var ok bool
			release, ok, err = nodeupgrade.DefaultRelease(cmd.Context(), cfg, client, deploySourceChosen(cmd, cfg))
			if err != nil {
				return fmt.Errorf("%w; retry, or build from source with --branch", err)
			}
			if !ok {
				return withLock("deploy", func() error { return deploy.Run(cfg, flagDeployRepo, flagDeployBranch) })
			}
			slog.Info("Deploying the final release go-zenon " + release.Tag + "; use --branch to build from source instead.")
		}
		allowResync, err := approveReleaseDeploy(client, release, ask, flagDeployResync, false)
		if err != nil {
			return err
		}
		return withLock("deploy release", func() error {
			return nodeupgrade.DeployRelease(cmd.Context(), cfg, client, release, nodeupgrade.DeployOptions{AllowResync: allowResync})
		})
	},
}

// deploySourceChosen reports whether the operator selected what to build.
func deploySourceChosen(cmd *cobra.Command, cfg config.Config) bool {
	return cmd.Flags().Changed("repo") || cmd.Flags().Changed("branch") ||
		cfg.RepoURL != config.DefaultRepoURL || cfg.BranchName != config.DefaultBranchName
}

// approveReleaseDeploy asks for confirmation when ask is set and reports whether
// leftover chain data may be wiped. Without a prompt only --resync approves that.
func approveReleaseDeploy(client *nodeupgrade.Client, release nodeupgrade.Release, ask, resync, forPillar bool) (bool, error) {
	if !ask {
		return resync, nil
	}
	needsResync := nodeupgrade.DeployNeedsResync(cfg, client.KindFor(release))
	ok, err := tui.ConfirmReleaseDeploy(cfg, client.Repository(), release, needsResync, forPillar)
	if errors.Is(err, tui.ErrCancelled) {
		return false, errCancelled
	}
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errCancelled
	}
	return resync || needsResync, nil
}

func init() {
	deployCmd.Flags().StringVar(&flagDeployRepo, "repo", "", "git repository URL (NOMCTL_REPO_URL; incompatible with --release)")
	deployCmd.Flags().StringVar(&flagDeployBranch, "branch", "", "git branch name (NOMCTL_BRANCH_NAME; incompatible with --release)")
	deployCmd.Flags().BoolVar(&flagDeployRelease, "release", false, "choose a prebuilt go-zenon release, including release candidates")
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
