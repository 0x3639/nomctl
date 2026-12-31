package cmd

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/0x3639/nomctl/internal/rollback"
	"github.com/0x3639/nomctl/internal/tui"
	"github.com/0x3639/nomctl/internal/ui"
)

var (
	flagRollbackHeight       uint64
	flagRollbackDryRun       bool
	flagRollbackRebuildCache bool
	flagRollbackCompact      bool
	flagRollbackYes          bool
)

var rollbackCmd = &cobra.Command{
	Use:   "rollback [MOMENTUMS]",
	Short: "Roll back a node by a number of momentums",
	Long: `Rewinds chain data without a full resync. Give the number of momentums to
remove, or an absolute target with --height. Requires go-zenon v1.0.0-rc1 or
later. Wallet and config.json are not touched.

The node is stopped, znnd checks the plan without changing anything, and only
then are momentums removed. If the node was running it is started again and
syncs forward from its peers; stop it first to keep it at the target height.

--dry-run only checks and prints the plan. The node is still stopped briefly,
because znnd needs exclusive access to the chain data.

Removed momentums are not saved. To be able to undo a rollback without syncing
forward again, create a restore point first ("nomctl backup point").

Ctrl+C stops at a safe point. The node is then left stopped and the command to
resume is printed; it uses --height, because repeating the momentum count would
remove more momentums.`,
	Example: `  sudo nomctl rollback 100
  sudo nomctl rollback --height 1500000 --dry-run`,
	Args:        cobra.MaximumNArgs(1),
	Annotations: diagnostic(), // Recovery and its resume command must work offline.
	RunE: func(cmd *cobra.Command, args []string) error {
		opts, err := rollbackOptions(cmd, args)
		if err != nil {
			return err
		}
		if err := rollback.CheckSupported(cfg); err != nil {
			return err
		}
		if !flagRollbackYes {
			if !ui.Interactive() {
				return errors.New("non-interactive rollbacks require --yes")
			}
			ok, err := tui.ConfirmRollback(cfg, opts)
			if errors.Is(err, tui.ErrCancelled) {
				return errCancelled
			}
			if err != nil {
				return err
			}
			if !ok {
				return errCancelled
			}
		}
		return withLock("rollback", func() error { return rollback.Run(cfg, opts) })
	},
}

func rollbackOptions(cmd *cobra.Command, args []string) (rollback.Options, error) {
	opts := rollback.Options{
		RebuildCache: flagRollbackRebuildCache,
		Compact:      flagRollbackCompact,
		DryRun:       flagRollbackDryRun,
	}
	byHeight := cmd.Flags().Changed("height")
	if byHeight == (len(args) == 1) {
		return opts, errors.New("give either the number of momentums to roll back or --height")
	}
	if byHeight {
		opts.Height = flagRollbackHeight
	} else {
		n, err := strconv.ParseUint(args[0], 10, 64)
		if err != nil {
			return opts, fmt.Errorf("%q is not a number of momentums", args[0])
		}
		opts.Momentums = n
	}
	return opts, opts.Validate()
}

func init() {
	rollbackCmd.Flags().Uint64Var(&flagRollbackHeight, "height", 0, "roll back to this momentum height instead of a number of momentums")
	rollbackCmd.Flags().BoolVar(&flagRollbackDryRun, "dry-run", false, "check and print the plan without changing chain data (stops the node briefly)")
	rollbackCmd.Flags().BoolVar(&flagRollbackRebuildCache, "rebuild-cache", false, "rebuild the node cache now instead of on the next start")
	rollbackCmd.Flags().BoolVar(&flagRollbackCompact, "compact", false, "reclaim disk space after the rollback (cannot be interrupted)")
	rollbackCmd.Flags().BoolVarP(&flagRollbackYes, "yes", "y", false, "skip the confirmation")
	rootCmd.AddCommand(rollbackCmd)
}
