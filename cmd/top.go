package cmd

import (
	"context"
	"errors"
	"time"

	"github.com/spf13/cobra"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/tui"
	"github.com/0x3639/nomctl/internal/ui"
	"github.com/0x3639/nomctl/internal/update"
	"github.com/0x3639/nomctl/internal/validator"
)

var flagTopInterval time.Duration

var topCmd = &cobra.Command{
	Use:         "top",
	Short:       "Live dashboard of sync, process and host metrics",
	Long:        "Refreshes the nomctl status view every --interval in the terminal. Press q to quit.",
	Args:        cobra.NoArgs,
	Annotations: diagnostic(),
	RunE: func(*cobra.Command, []string) error {
		if !ui.Interactive() {
			return errors.New("nomctl top needs a terminal; use nomctl status for scripts")
		}
		if flagTopInterval < 500*time.Millisecond {
			return errors.New("--interval must be at least 500ms")
		}
		var notes []string
		if cfg.UpdateCheck && !flagNoUpdateCheck {
			nodeVer, _, nodeKind, _ := backup.BinaryIdentity(cfg.BinaryPath())
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			c := update.Run(ctx, update.Options{
				Repo:          cfg.ReleaseRepo,
				NodeRepo:      cfg.RepoURL,
				NodeBranch:    cfg.BranchName,
				NodeValidator: nodeKind,
				V1ReleaseRepo: cfg.V1ReleaseRepo,
				GitHubToken:   cfg.GitHubToken,
			})
			cancel()
			notes = update.LinesForNode(c, version, nodeVer, "")
			if nodeKind != validator.KindGoZenonV1 {
				tui.NodeRemoteCommit = c.NodeRemote
				tui.NodeBranch = c.NodeBranch
			}
		}
		return tui.Top(cfg, flagTopInterval, pillarName(), notes)
	},
}

func init() {
	topCmd.Flags().DurationVar(&flagTopInterval, "interval", 2*time.Second, "refresh interval")
	topCmd.Flags().BoolVar(&flagNoUpdateCheck, "no-update-check", false, "skip the GitHub update check (NOMCTL_UPDATE_CHECK=false)")
	rootCmd.AddCommand(topCmd)
}
