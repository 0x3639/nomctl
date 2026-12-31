// Package rollback rewinds a stopped go-zenon node by a number of momentums with
// `znnd rollback`, without resyncing from genesis.
package rollback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/execx"
	"github.com/0x3639/nomctl/internal/logx"
	"github.com/0x3639/nomctl/internal/service"
	"github.com/0x3639/nomctl/internal/validator"
)

// ErrUnsupported is returned for nodes that have no rollback command.
var ErrUnsupported = errors.New("rolling back momentums requires go-zenon v1.0.0-rc1 or later")

// Options selects the rollback. Exactly one of Momentums and Height is set.
type Options struct {
	Momentums    uint64 // remove this many momentums from the frontier
	Height       uint64 // or roll back to this height
	RebuildCache bool   // rebuild the cache now instead of on the next start
	Compact      bool   // reclaim disk space afterward
	DryRun       bool   // check and report the plan without changing chain data
}

// Validate checks that the options name exactly one target.
func (o Options) Validate() error {
	switch {
	case o.Momentums > 0 && o.Height > 0:
		return errors.New("choose a number of momentums or a target height, not both")
	case o.Momentums == 0 && o.Height == 0:
		return errors.New("the number of momentums or the target height must be at least 1")
	}
	return nil
}

// Plan is what znnd reported it would do. Target equals From when there is
// nothing to remove.
type Plan struct {
	From, Target         uint64
	FromHash, TargetHash string
	NothingToDo          bool
}

// Target returns the height left after removing momentums from frontier. It
// refuses to remove nothing or the genesis momentum at height 1.
// Mirrored in test/bend/model.bend.
func Target(frontier, momentums uint64) (uint64, bool) {
	if momentums == 0 || momentums >= frontier {
		return 0, false
	}
	return frontier - momentums, true
}

// Allowed gates the first change to chain data: a node with a rollback command,
// a confirmed stop, and a checked plan matching the request.
// Mirrored in test/bend/model.bend.
func Allowed(supported, stopped, planned bool) bool {
	return supported && stopped && planned
}

// matches reports whether znnd planned exactly the requested rollback.
func (p Plan) matches(o Options) bool {
	if o.Height > 0 {
		return p.Target == o.Height && p.Target <= p.From
	}
	target, ok := Target(p.From, o.Momentums)
	return ok && p.Target == target
}

var detectBinary = func(path string) (version string, kind validator.Kind) {
	version, _, kind, _ = backup.BinaryIdentity(path)
	return version, kind
}

// CheckSupported reports whether the installed node can roll back. Older nodes
// are never started with an argument they do not understand.
func CheckSupported(cfg config.Config) error {
	st, err := os.Stat(cfg.BinaryPath())
	if err != nil {
		return fmt.Errorf("read installed node binary: %w", err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("installed node binary must be a regular file: %s", cfg.BinaryPath())
	}
	if version, kind := detectBinary(cfg.BinaryPath()); kind != validator.KindGoZenon {
		return fmt.Errorf("%w; installed: %s %s", ErrUnsupported, kind, version)
	}
	return nil
}

// Run stops the node, has znnd check the plan, rolls back, and starts the node
// again if it was running. The caller must hold the node-operation lock.
//
// Until the rollback itself starts, any failure returns the node to its original
// state. If the rollback then fails or is interrupted, the node stays stopped so
// it cannot sync forward from an unintended height, and the error explains how to
// resume.
func Run(cfg config.Config, opts Options) error {
	if err := opts.Validate(); err != nil {
		return err
	}
	if err := CheckSupported(cfg); err != nil {
		return err
	}
	// Ctrl+C must not leave the node down without explanation: it cancels the
	// current znnd step, and the paths below restart the node or explain.
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	state, err := service.Status(cfg.ServiceName)
	if err != nil {
		return err
	}
	restart := func() error {
		if !state.Running() {
			return nil
		}
		slog.Info("Starting " + cfg.ServiceName + "...")
		return service.Start(cfg.ServiceName)
	}
	slog.Info("Stopping " + cfg.ServiceName + " for the rollback...")
	if err := service.Stop(cfg.ServiceName); err != nil {
		return errors.Join(err, restart())
	}

	slog.Info("Checking the rollback plan (nothing is changed)...")
	plan, err := check(ctx, cfg, opts)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return errors.Join(fmt.Errorf("rollback was not started and chain data is unchanged: %w", err), restart())
	}
	if plan.NothingToDo {
		slog.Info(fmt.Sprintf("The node is already at height %d; nothing to roll back.", plan.From))
		return restart()
	}
	slog.Info(fmt.Sprintf("Plan: height %d (%s) -> %d (%s), removing %d momentum(s).",
		plan.From, plan.FromHash, plan.Target, plan.TargetHash, plan.From-plan.Target))
	if opts.DryRun {
		logx.Success("Dry run complete; chain data is unchanged.")
		return restart()
	}
	stopped, err := service.Status(cfg.ServiceName)
	if err == nil && !Allowed(true, stopped.Stopped(), plan.matches(opts)) {
		err = fmt.Errorf("%s is %s", cfg.ServiceName, stopped)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("rollback was not started and chain data is unchanged: %w", err), restart())
	}

	slog.Info(fmt.Sprintf("Rolling back to height %d; Ctrl+C stops at a safe point...", plan.Target))
	// Always pass the absolute height: a repeated momentum count would remove
	// more momentums after an interruption.
	height := Options{Height: plan.Target, RebuildCache: opts.RebuildCache, Compact: opts.Compact}
	out, err := znnd(ctx, cfg, height, false)
	if errors.Is(err, execx.ErrNotStarted) {
		// This includes a Ctrl+C that arrived just before the launch.
		return errors.Join(fmt.Errorf("rollback was not started and chain data is unchanged: %w", err), restart())
	}
	if err == nil {
		err = checkResult(out, plan.Target)
	}
	if err != nil {
		return incomplete(cfg, height, err)
	}
	logx.Success(fmt.Sprintf("Rolled back to height %d (%s).", plan.Target, plan.TargetHash))
	if !state.Running() {
		slog.Info(cfg.ServiceName + " was not running and stays stopped. Start it with: sudo nomctl start")
		return nil
	}
	if err := restart(); err != nil {
		return fmt.Errorf("the rollback is complete, but the node did not start: %w", err)
	}
	slog.Info("The node syncs forward again from its peers. Watch it with: sudo nomctl top")
	return nil
}

// incomplete explains how to finish a rollback that stopped after it started.
func incomplete(cfg config.Config, opts Options, cause error) error {
	if execx.ExitCode(cause) == 2 {
		return fmt.Errorf("rollback failed and znnd reports uncertain chain data; %s is left stopped. Restore a restore point or run 'sudo nomctl resync' before starting it: %w", cfg.ServiceName, cause)
	}
	resume := fmt.Sprintf("sudo nomctl rollback --height %d", opts.Height)
	if opts.RebuildCache {
		resume += " --rebuild-cache"
	}
	if opts.Compact {
		resume += " --compact"
	}
	return fmt.Errorf("rollback did not finish; %s is left stopped. Resume with '%s', or run 'sudo nomctl start' to sync forward from the current height: %w", cfg.ServiceName, resume, cause)
}

func check(ctx context.Context, cfg config.Config, opts Options) (Plan, error) {
	out, err := znnd(ctx, cfg, opts, true)
	if err != nil {
		return Plan{}, err
	}
	plan, err := parsePlan(out)
	if err != nil {
		return Plan{}, err
	}
	if !plan.matches(opts) {
		return Plan{}, fmt.Errorf("znnd planned height %d -> %d, which is not the requested rollback", plan.From, plan.Target)
	}
	return plan, nil
}

func znnd(ctx context.Context, cfg config.Config, opts Options, dryRun bool) (string, error) {
	args := []string{"--data", cfg.ZnnDir, "rollback"}
	if opts.Height > 0 {
		args = append(args, "--height", strconv.FormatUint(opts.Height, 10))
	} else {
		args = append(args, "--blocks", strconv.FormatUint(opts.Momentums, 10))
	}
	if opts.RebuildCache {
		args = append(args, "--rebuild-cache")
	}
	if opts.Compact {
		args = append(args, "--compact")
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	out, err := execx.New(cfg.BinaryPath(), args...).RunGraceful(ctx)
	// Progress was already streamed; repeat only the line giving the reason.
	var failed *execx.Error
	if errors.As(err, &failed) {
		lines := strings.Split(strings.TrimSpace(failed.Output), "\n")
		err = &execx.Error{Cmd: "znnd rollback", Err: failed.Err, Output: lines[len(lines)-1]}
	}
	return out, err
}

var (
	reHeight  = regexp.MustCompile(`^\s*(from|target|to):\s+height (\d+) \(([0-9a-zA-Z]+)\)\s*$`)
	reAlready = regexp.MustCompile(`^already at height (\d+) \(([0-9a-zA-Z]+)\); nothing to roll back\s*$`)
)

type heightHash struct {
	height uint64
	hash   string
}

// parseHeights reads the labelled heights following the header line. Unexpected
// output is an error, never an assumed success.
func parseHeights(out, header string) (map[string]heightHash, error) {
	lines := strings.Split(out, "\n")
	if !strings.HasPrefix(lines[0], header) {
		return nil, fmt.Errorf("unexpected znnd rollback output %q", lines[0])
	}
	found := map[string]heightHash{}
	for _, line := range lines[1:] {
		if m := reHeight.FindStringSubmatch(line); m != nil {
			height, err := strconv.ParseUint(m[2], 10, 64)
			if err != nil {
				return nil, err
			}
			found[m[1]] = heightHash{height, m[3]}
		}
	}
	return found, nil
}

func parseAlready(out string) (heightHash, bool) {
	m := reAlready.FindStringSubmatch(out)
	if m == nil {
		return heightHash{}, false
	}
	height, err := strconv.ParseUint(m[1], 10, 64)
	return heightHash{height, m[2]}, err == nil
}

func parsePlan(out string) (Plan, error) {
	if at, ok := parseAlready(out); ok {
		return Plan{From: at.height, Target: at.height, FromHash: at.hash, TargetHash: at.hash, NothingToDo: true}, nil
	}
	heights, err := parseHeights(out, "dry-run:")
	if err != nil {
		return Plan{}, err
	}
	from, hasFrom := heights["from"]
	target, hasTarget := heights["target"]
	if !hasFrom || !hasTarget || target.height == 0 {
		return Plan{}, errors.New("znnd did not report the rollback heights")
	}
	return Plan{From: from.height, Target: target.height, FromHash: from.hash, TargetHash: target.hash}, nil
}

func checkResult(out string, target uint64) error {
	if at, ok := parseAlready(out); ok && at.height == target {
		return nil
	}
	heights, err := parseHeights(out, "rollback complete")
	if err != nil {
		return err
	}
	if to, ok := heights["to"]; !ok || to.height != target {
		return fmt.Errorf("znnd reported height %d after the rollback, expected %d", to.height, target)
	}
	return nil
}
