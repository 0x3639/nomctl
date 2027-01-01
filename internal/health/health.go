// Package health observes a node after a data or executable change. It never
// starts services, changes data, or performs automatic rollback.
package health

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/doctor"
	"github.com/0x3639/nomctl/internal/metrics"
	"github.com/0x3639/nomctl/internal/node"
)

const (
	// DefaultWindow is how long a node is always observed, so an early crash or
	// restart is seen even when the chain advances at once.
	DefaultWindow = 30 * time.Second
	// MaxWindow bounds a check whose first window was inconclusive. Pillars miss
	// slots, so a healthy node often sees no momentum for 30 seconds and
	// sometimes for well over a minute. It leaves room to observe for
	// metrics.StalledAfter between the first and last sample.
	MaxWindow = 3 * time.Minute

	sampleInterval = 5 * time.Second
)

type Report struct {
	Started        time.Time                `json:"started"`
	Finished       time.Time                `json:"finished"`
	Outcome        string                   `json:"outcome"`
	Reasons        []string                 `json:"reasons"`
	Before         doctor.NodeObservation   `json:"before"`
	After          []doctor.NodeObservation `json:"after"`
	ExpectedSHA256 string                   `json:"expected_sha256"`
}

func (r Report) Passed() bool { return r.Outcome == "healthy" || r.Outcome == "syncing" }

// Failure carries the exact matching recovery point to interactive callers.
type Failure struct {
	Report     Report
	RecoveryID string
	DataOnly   bool
	Cause      error
}

func (e *Failure) Error() string {
	text := "post-change health: " + e.Report.Outcome
	if len(e.Report.Reasons) > 0 {
		text += "; " + strings.Join(e.Report.Reasons, "; ")
	}
	if e.Cause != nil {
		// Callers add a recovery point to the failure Check returned, which
		// describes the same report. Show only what the cause adds.
		if cause := strings.TrimPrefix(strings.TrimPrefix(e.Cause.Error(), text), "; "); cause != "" {
			text += "; " + cause
		}
	}
	if e.RecoveryID != "" {
		text += fmt.Sprintf("; retained recovery point %s; review 'nomctl restore point %s%s' before recovery", e.RecoveryID, e.RecoveryID, map[bool]string{true: " --data-only", false: ""}[e.DataOnly])
	}
	return text
}
func (e *Failure) Unwrap() error { return e.Cause }

func Observe(ctx context.Context, cfg config.Config) doctor.NodeObservation {
	return doctor.ObserveNode(ctx, cfg)
}

// Check observes the node for window. If that is inconclusive it keeps watching,
// up to MaxWindow in total, and finishes as soon as the node passes.
func Check(ctx context.Context, cfg config.Config, before doctor.NodeObservation, expected string, window time.Duration) (Report, error) {
	return newObserver(cfg).check(ctx, before, expected, window, MaxWindow)
}

// CheckWithin observes the node for window and never longer.
func CheckWithin(ctx context.Context, cfg config.Config, before doctor.NodeObservation, expected string, window time.Duration) (Report, error) {
	return newObserver(cfg).check(ctx, before, expected, window, window)
}

// observer takes samples and keeps time, so tests can replay minutes of chain
// activity at once.
type observer struct {
	take  func(context.Context) doctor.NodeObservation
	now   func() time.Time
	pause func(context.Context)
}

func newObserver(cfg config.Config) observer {
	return observer{
		take: func(ctx context.Context) doctor.NodeObservation { return Observe(ctx, cfg) },
		now:  time.Now,
		pause: func(ctx context.Context) {
			timer := time.NewTimer(sampleInterval)
			defer timer.Stop()
			select {
			case <-ctx.Done():
			case <-timer.C:
			}
		},
	}
}

func (o observer) check(ctx context.Context, before doctor.NodeObservation, expected string, window, limit time.Duration) (Report, error) {
	if window < time.Second || window > 5*time.Minute {
		return Report{}, fmt.Errorf("health observation must be between 1s and 5m")
	}
	r := Report{Started: time.Now().UTC(), Before: before, ExpectedSHA256: expected, After: []doctor.NodeObservation{}}
	o.collect(ctx, &r, window, false)
	// A failure is conclusive. Too little evidence, or a quiet chain, is not.
	if ctx.Err() == nil && limit > window && (r.Outcome == "unknown" || r.Outcome == "stalled") {
		slog.Info(fmt.Sprintf("Node health is not confirmed yet: %s. Watching for up to %s more...", strings.Join(r.Reasons, "; "), limit-window))
		// Only a pass ends this early: one unanswered RPC must not turn a quiet
		// chain into a failure. Restarts and lost height still fail at the end.
		o.collect(ctx, &r, limit-window, true)
	}
	r.Finished = time.Now().UTC()
	if ctx.Err() != nil {
		r.Outcome, r.Reasons = "unknown", []string{"health observation was interrupted"}
		return r, &Failure{Report: r, Cause: ctx.Err()}
	}
	if !r.Passed() {
		return r, &Failure{Report: r}
	}
	return r, nil
}

// collect adds samples to r for window, keeping its outcome current. With
// untilPass it stops as soon as the node passes.
func (o observer) collect(ctx context.Context, r *Report, window time.Duration, untilPass bool) {
	ctx, stop := context.WithTimeout(ctx, window)
	defer stop()
	end := o.now().Add(window)
	r.Outcome, r.Reasons = Evaluate(r.After, r.ExpectedSHA256)
	for ctx.Err() == nil && o.now().Before(end) {
		sample := o.take(ctx)
		// A deadline can interrupt collection midway through service/RPC
		// identity checks. Keep only observations completed within the window.
		if ctx.Err() != nil {
			return
		}
		r.After = append(r.After, sample)
		r.Outcome, r.Reasons = Evaluate(r.After, r.ExpectedSHA256)
		if untilPass && r.Passed() {
			return
		}
		o.pause(ctx)
	}
}

// ShowsStall reports whether a chain height that did not change proves a stall.
// It does once the node was observed for metrics.StalledAfter, or when a synced
// node's newest momentum is already that old. A shorter quiet spell is normal
// between momentums. Mirrored in test/bend/model.bend.
func ShowsStall(observed time.Duration, oldFrontier bool) bool {
	return oldFrontier || observed >= metrics.StalledAfter
}

// Evaluate compares progress only between observations of one incarnation.
// Pre-change heights are evidence, never a post-change progress baseline.
func Evaluate(samples []doctor.NodeObservation, expected string) (string, []string) {
	unknown := func(s string) (string, []string) { return "unknown", []string{s} }
	failed := func(s string) (string, []string) { return "failed", []string{s} }
	if len(samples) < 2 {
		return unknown("not enough post-change observations")
	}
	last := samples[len(samples)-1]
	s := last.Sample.Service
	n := last.Sample.Node
	if s.ActiveState == "failed" || s.ActiveState == "inactive" {
		return failed("node service is not running")
	}
	if last.Problem != "" || s.Error != "" || s.ActiveState != "active" || s.MainPID <= 0 || s.Since.IsZero() {
		return unknown("service identity could not be established around RPC")
	}
	if !n.Reachable {
		return failed("node RPC did not become responsive within the observation window")
	}
	if expected == "" || last.Identity.Running.SHA256 == "" || last.Identity.Installed.SHA256 == "" {
		return unknown("installed or running znnd checksum is unavailable")
	}
	if last.Identity.Running.SHA256 != expected || last.Identity.Installed.SHA256 != expected {
		return failed("running or installed znnd does not match the intended executable")
	}
	if n.Version == "" || n.Commit == "" {
		return unknown("RPC znnd version or commit is unavailable")
	}
	if n.NumPeers < 1 || n.State == node.NotEnoughPeers {
		return failed("node has no usable peers")
	}
	var first, previous *doctor.NodeObservation
	for i := range samples {
		o := &samples[i]
		svc := o.Sample.Service
		if svc.MainPID > 0 && (svc.MainPID != s.MainPID || !svc.Since.Equal(s.Since) || svc.NRestarts != s.NRestarts) {
			return failed("node restarted during post-change observation")
		}
		if o.Problem == "changed" {
			return failed("service changed during RPC collection")
		}
		if o.Problem == "" && o.Sample.Node.Reachable && svc.MainPID == s.MainPID && !svc.Since.IsZero() {
			if previous != nil && (o.Sample.Node.CurrentHeight < previous.Sample.Node.CurrentHeight || o.Sample.Node.FrontierKnown && previous.Sample.Node.FrontierKnown && o.Sample.Node.FrontierHeight < previous.Sample.Node.FrontierHeight) {
				return failed("chain height moved backwards within one process")
			}
			previous = o
			if first == nil {
				first = o
			}
		}
	}
	if first == nil || first == &samples[len(samples)-1] {
		return unknown("RPC has not supplied two stable observations yet")
	}
	if n.CurrentHeight < first.Sample.Node.CurrentHeight || n.FrontierKnown && first.Sample.Node.FrontierKnown && n.FrontierHeight < first.Sample.Node.FrontierHeight {
		return failed("chain height moved backwards within one process")
	}
	progress := n.CurrentHeight > first.Sample.Node.CurrentHeight || n.FrontierKnown && first.Sample.Node.FrontierKnown && n.FrontierHeight > first.Sample.Node.FrontierHeight
	if !progress {
		observed := last.Sample.Taken.Sub(first.Sample.Taken)
		shown := observed.Truncate(time.Second)
		if !ShowsStall(observed, n.State == node.Done && (n.Stalled || n.FrontierAge > metrics.StalledAfter)) {
			return unknown(fmt.Sprintf("no new momentum in the %s observed, which is normal when Pillars miss slots; this is too short to show a stall", shown))
		}
		return "stalled", []string{fmt.Sprintf("no chain progress in the %s observed; inspect logs and recheck", shown)}
	}
	if n.State == node.Syncing {
		return "syncing", []string{"RPC responds, peers are connected, and chain height is advancing; catching up continues"}
	}
	if n.State != node.Done || !n.FrontierKnown {
		return unknown("sync state or ledger frontier is unavailable")
	}
	if n.Stalled || n.FrontierAge > metrics.StalledAfter {
		return "stalled", []string{"frontier remains old despite reported progress"}
	}
	return "healthy", []string{"service, RPC, peers, progress and intended znnd identity are confirmed"}
}

func Write(w io.Writer, r Report) {
	fmt.Fprintf(w, "Node health after change: %s\n", r.Outcome)
	for _, reason := range r.Reasons {
		fmt.Fprintln(w, "  "+reason)
	}
	show := func(label string, o doctor.NodeObservation) {
		n := o.Sample.Node
		fmt.Fprintf(w, "%s: service=%s, height=%d/%d, peers=%d, restarts=%d\n  znnd version=%s commit=%s\n  installed SHA-256=%s\n  running SHA-256=%s\n", label, o.Sample.Service.ActiveState, n.CurrentHeight, n.TargetHeight, n.NumPeers, o.Sample.Service.NRestarts, o.Identity.Version, o.Identity.Commit, o.Identity.Installed.SHA256, o.Identity.Running.SHA256)
	}
	show("Before", r.Before)
	if len(r.After) > 0 {
		show("After", r.After[len(r.After)-1])
	}
}
