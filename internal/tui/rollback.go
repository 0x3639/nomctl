package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/node"
	"github.com/0x3639/nomctl/internal/producer"
	"github.com/0x3639/nomctl/internal/rollback"
)

// Rollback asks how many momentums to remove, confirms, then rolls back.
func Rollback(cfg config.Config) error {
	if err := rollback.CheckSupported(cfg); err != nil {
		return err
	}
	text, err := Input("How many momentums should be rolled back?", "100")
	if err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ErrCancelled
	}
	count, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return fmt.Errorf("%q is not a number of momentums", text)
	}
	opts := rollback.Options{Momentums: count}
	if err := opts.Validate(); err != nil {
		return err
	}
	ok, err := ConfirmRollback(cfg, opts)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return withLock("rollback", func() error { return rollback.Run(cfg, opts) })
}

// ConfirmRollback describes the rollback before the node is stopped. The current
// height is a hint from the running node; znnd computes the exact plan later.
func ConfirmRollback(cfg config.Config, opts rollback.Options) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cfg.RPCTimeout)
	defer cancel()
	var height uint64
	if m, err := node.NewLocal(cfg.ZnnDir, cfg.RPCTimeout).FrontierMomentum(ctx); err == nil && m != nil {
		height = m.Height
	}
	producing := ""
	if pc, err := producer.ReadConfig(producer.ConfigPath(cfg.ZnnDir)); err == nil && pc != nil {
		producing = pc.Address
	}
	return Confirm(rollbackMessage(cfg, opts, height, producing))
}

func rollbackMessage(cfg config.Config, opts rollback.Options, height uint64, producing string) string {
	var b strings.Builder
	verb := "Roll back"
	if opts.DryRun {
		verb = "Check a rollback of"
	}
	if opts.Height > 0 {
		fmt.Fprintf(&b, "%s the chain to height %d?\n", verb, opts.Height)
	} else {
		fmt.Fprintf(&b, "%s %d momentum(s)?\n", verb, opts.Momentums)
	}
	if height > 0 {
		fmt.Fprintf(&b, "Current height: %d", height)
		if target, ok := rollback.Target(height, opts.Momentums); ok && opts.Height == 0 {
			fmt.Fprintf(&b, " (target about %d)", target)
		}
		b.WriteString("\n")
	}
	if opts.DryRun {
		fmt.Fprintf(&b, "\n%s is stopped briefly while znnd checks the plan. Chain data is not changed.\n", cfg.ServiceName)
	} else {
		fmt.Fprintf(&b, "\n%s is stopped, znnd checks the plan, and the momentums are then removed. If the node was running it starts again and syncs forward from its peers.\n", cfg.ServiceName)
		b.WriteString("\nRemoved momentums are not saved. Create a restore point first if you may want to return to the current state. Wallet and config.json are not touched.\n")
	}
	if producing != "" {
		fmt.Fprintf(&b, "\nPILLAR WARNING: Producer %s is configured. The node misses momentums while it is stopped and until it has synced again.\n", producing)
	}
	return strings.TrimRight(b.String(), "\n")
}
