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
	"github.com/0x3639/nomctl/internal/validator"
)

var (
	flagDeployRepo    string
	flagDeployBranch  string
	flagDeployV1Beta  bool
	flagDeployVersion string
	flagDeployYes     bool
	flagDeployResync  bool
)

var deployCmd = &cobra.Command{
	Use:   "deploy",
	Short: "Deploy a node from source, or use --v1-beta for a go-zenon-v1 release",
	Long: `By default, installs build dependencies and the Go toolchain, clones the
repository, builds the node binary, installs it, creates and enables the
systemd unit and starts the service.

Use --v1-beta to deploy a prebuilt go-zenon-v1 (Early Beta) release from
0x3639/go-zenon-v1 (overridable via NOMCTL_V1_RELEASE_REPO) without building
from source. go-zenon-v1 uses CockroachDB Pebble v2 storage and performs a
complete sync from genesis. If an existing node is already installed, use
"nomctl upgrade-node --v1-beta" instead so a protected restore point is created
before switching.`,
	Args:        cobra.NoArgs,
	Annotations: rootOnly(),
	RunE: func(cmd *cobra.Command, _ []string) error {
		if !flagDeployV1Beta {
			return withLock("deploy", func() error { return deploy.Run(cfg, flagDeployRepo, flagDeployBranch) })
		}
		interactive := ui.Interactive()
		if !interactive && !flagDeployYes {
			return fmt.Errorf("non-interactive --v1-beta deploys require --yes")
		}
		client, err := nodeupgrade.NewV1Client(cfg.V1ReleaseRepo, cfg.GitHubToken)
		if err != nil {
			return err
		}
		release, err := tui.ChooseNodeReleaseFor(cmd.Context(), client, flagDeployVersion, "SELECT GO-ZENON-V1 (EARLY BETA) RELEASE:", interactive && !flagDeployYes)
		if errors.Is(err, tui.ErrCancelled) {
			return errCancelled
		}
		if err != nil {
			return err
		}
		dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir)
		needsResync := validator.UpgradeNeedsResync(dataEngine, validator.EnginePebble, hasChainData)
		allowResync := flagDeployResync
		if !flagDeployYes {
			ok, err := tui.ConfirmV1BetaDeploy(cfg, client.Repository(), release, needsResync, false)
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
		return withLock("deploy go-zenon-v1", func() error {
			return nodeupgrade.DeployRelease(cmd.Context(), cfg, client, release, nodeupgrade.DeployOptions{AllowResync: allowResync})
		})
	},
}

func init() {
	deployCmd.Flags().StringVar(&flagDeployRepo, "repo", "", "git repository URL (NOMCTL_REPO_URL; incompatible with --v1-beta)")
	deployCmd.Flags().StringVar(&flagDeployBranch, "branch", "", "git branch name (NOMCTL_BRANCH_NAME; incompatible with --v1-beta)")
	deployCmd.Flags().BoolVar(&flagDeployV1Beta, "v1-beta", false, "deploy a prebuilt go-zenon-v1 (early beta) release instead of building source")
	deployCmd.Flags().StringVar(&flagDeployVersion, "version", "", "install this go-zenon-v1 release tag (requires --v1-beta)")
	deployCmd.Flags().BoolVarP(&flagDeployYes, "yes", "y", false, "skip prompts; use the newest release with --v1-beta")
	deployCmd.Flags().BoolVar(&flagDeployResync, "resync", false, "allow wiping leftover incompatible chain data (keeps wallet and config; requires --v1-beta)")
	applyFlags[deployCmd] = applyDeployFlags
	rootCmd.AddCommand(deployCmd)
}

func applyDeployFlags(cmd *cobra.Command) error {
	if !flagDeployV1Beta && cmd.Flags().Changed("version") {
		return fmt.Errorf("--version requires --v1-beta")
	}
	if !flagDeployV1Beta && cmd.Flags().Changed("resync") {
		return fmt.Errorf("--resync requires --v1-beta")
	}
	if flagDeployV1Beta && (cmd.Flags().Changed("repo") || cmd.Flags().Changed("branch")) {
		return fmt.Errorf("--repo and --branch cannot be combined with --v1-beta")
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
