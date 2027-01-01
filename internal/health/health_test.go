package health

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/0x3639/nomctl/internal/doctor"
	"github.com/0x3639/nomctl/internal/metrics"
	"github.com/0x3639/nomctl/internal/node"
)

func healthy(height uint64) doctor.NodeObservation {
	return doctor.NodeObservation{Sample: metrics.Sample{
		Service: metrics.ServiceSample{ActiveState: "active", MainPID: 42, Since: time.Unix(123, 0)},
		Node:    metrics.NodeSample{Reachable: true, State: node.Done, CurrentHeight: height, FrontierHeight: height, FrontierKnown: true, NumPeers: 8, Version: "v1", Commit: "abc"},
	}, Identity: doctor.Identity{Installed: doctor.Digest{SHA256: "expected"}, Running: doctor.Digest{SHA256: "expected"}}}
}

// quiet leaves the height at its first value for d.
func quiet(d time.Duration) func(*doctor.NodeObservation) {
	return func(o *doctor.NodeObservation) {
		o.Sample.Node.CurrentHeight, o.Sample.Node.FrontierHeight = 10, 10
		o.Sample.Taken = o.Sample.Taken.Add(d)
	}
}

func TestEvaluate(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*doctor.NodeObservation)
	}{
		{"healthy", "healthy", func(*doctor.NodeObservation) {}},
		{"catching up", "syncing", func(o *doctor.NodeObservation) {
			o.Sample.Node.State = node.Syncing
			o.Sample.Node.FrontierKnown = false
		}},
		{"short quiet spell", "unknown", quiet(25 * time.Second)},
		{"quiet just under the limit", "unknown", quiet(metrics.StalledAfter - 400*time.Millisecond)},
		{"stalled", "stalled", quiet(metrics.StalledAfter)},
		{"quiet with an old frontier", "stalled", func(o *doctor.NodeObservation) {
			quiet(25 * time.Second)(o)
			o.Sample.Node.FrontierAge = metrics.StalledAfter + time.Second
		}},
		{"quiet while catching up", "unknown", func(o *doctor.NodeObservation) {
			quiet(25 * time.Second)(o)
			o.Sample.Node.State = node.Syncing
			o.Sample.Node.FrontierAge = time.Hour
		}},
		{"old frontier", "stalled", func(o *doctor.NodeObservation) { o.Sample.Node.FrontierAge = 5 * time.Minute }},
		{"down", "failed", func(o *doctor.NodeObservation) { o.Sample.Service.ActiveState = "failed" }},
		{"RPC failure", "failed", func(o *doctor.NodeObservation) { o.Sample.Node.Reachable = false }},
		{"no peers", "failed", func(o *doctor.NodeObservation) { o.Sample.Node.NumPeers = 0 }},
		{"restart", "failed", func(o *doctor.NodeObservation) { o.Sample.Service.NRestarts = 1 }},
		{"PID reused", "failed", func(o *doctor.NodeObservation) { o.Sample.Service.Since = time.Unix(124, 0) }},
		{"wrong binary", "failed", func(o *doctor.NodeObservation) { o.Identity.Running.SHA256 = "wrong" }},
		{"missing identity", "unknown", func(o *doctor.NodeObservation) { o.Identity.Installed.SHA256 = "" }},
		{"missing commit", "unknown", func(o *doctor.NodeObservation) { o.Sample.Node.Commit = "" }},
		{"uncertain service", "unknown", func(o *doctor.NodeObservation) { o.Problem = "unavailable" }},
		{"height decreased", "failed", func(o *doctor.NodeObservation) { o.Sample.Node.CurrentHeight = 9 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := healthy(11)
			tc.edit(&after)
			got, reasons := Evaluate([]doctor.NodeObservation{healthy(10), after}, "expected")
			if got != tc.want || len(reasons) == 0 {
				t.Fatalf("%s %v, want %s", got, reasons, tc.want)
			}
		})
	}
	if got, _ := Evaluate([]doctor.NodeObservation{healthy(10)}, "expected"); got != "unknown" {
		t.Fatal(got)
	}
}

// briefly samples on the real clock without the usual pause in between.
func briefly(take func(context.Context) doctor.NodeObservation) observer {
	return observer{take: take, now: time.Now, pause: func(context.Context) { time.Sleep(time.Millisecond) }}
}

func TestCancellationNeverPasses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var n uint64
	o := briefly(func(context.Context) doctor.NodeObservation {
		n++
		if n == 2 {
			cancel()
		}
		return healthy(n)
	})
	r, err := o.check(ctx, healthy(999), "expected", time.Second, time.Minute)
	if r.Passed() || !errors.Is(err, context.Canceled) {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestRecoveryCommandPreservesDataOnly(t *testing.T) {
	e := &Failure{RecoveryID: "point", DataOnly: true, Report: Report{Outcome: "failed"}}
	if !strings.Contains(e.Error(), "'nomctl restore point point --data-only'") {
		t.Fatal(e.Error())
	}
}

func TestWindowExpiryDiscardsIncompleteSample(t *testing.T) {
	for _, complete := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(complete), func(t *testing.T) {
			calls := 0
			o := briefly(func(ctx context.Context) doctor.NodeObservation {
				calls++
				if calls <= complete {
					return healthy(uint64(calls))
				}
				<-ctx.Done()
				return doctor.NodeObservation{}
			})
			r, err := o.check(context.Background(), healthy(999), "expected", time.Second, time.Second)
			if len(r.After) != complete || r.Passed() != (complete == 2) || (err == nil) != r.Passed() {
				t.Fatalf("complete=%d: %+v, %v", complete, r, err)
			}
			if complete < 2 && r.Outcome != "unknown" {
				t.Fatalf("insufficient evidence must be unknown: %+v", r)
			}
		})
	}
}

func TestIntermediateHeightDecreaseFails(t *testing.T) {
	for _, frontier := range []bool{false, true} {
		samples := []doctor.NodeObservation{healthy(10), healthy(12), healthy(13)}
		if frontier {
			samples[2].Sample.Node.FrontierHeight = 11
		} else {
			samples[2].Sample.Node.CurrentHeight = 11
		}
		// Recovery above the earlier maximum must not conceal the regression.
		for range 2 {
			outcome, reasons := Evaluate(samples, "expected")
			if outcome != "failed" || !strings.Contains(strings.Join(reasons, " "), "backwards") {
				t.Fatalf("frontier=%t: %s %v", frontier, outcome, reasons)
			}
			samples = append(samples, healthy(14))
		}
	}
}

// watch runs a full-length check on a fake clock. The chain's momentums arrive
// at the given offsets from the start; edit changes individual observations.
func watch(t *testing.T, limit time.Duration, momentums []time.Duration, edit func(elapsed time.Duration, o *doctor.NodeObservation)) (r Report, took time.Duration) {
	t.Helper()
	start := time.Unix(1_000, 0)
	now := start
	o := observer{now: func() time.Time { return now }, pause: func(context.Context) { now = now.Add(sampleInterval) }}
	o.take = func(context.Context) doctor.NodeObservation {
		elapsed := now.Sub(start)
		n := healthy(10)
		n.Sample.Taken = now
		newest := -10 * time.Second
		for _, at := range momentums {
			if at <= elapsed {
				n.Sample.Node.CurrentHeight++
				n.Sample.Node.FrontierHeight++
				newest = at
			}
		}
		n.Sample.Node.FrontierAge = elapsed - newest
		if edit != nil {
			edit(elapsed, &n)
		}
		return n
	}
	r, err := o.check(context.Background(), healthy(999), "expected", DefaultWindow, limit)
	if (err == nil) != r.Passed() {
		t.Fatalf("outcome %s disagrees with error %v", r.Outcome, err)
	}
	return r, now.Sub(start)
}

// On 2027-01-01 mainnet produced no momentum for 40 seconds (height 14938623 to
// 14938624). A healthy node checked in that gap was reported as stalled and its
// operator was offered a rollback.
func TestQuietChainIsNotAStall(t *testing.T) {
	for _, gap := range []time.Duration{31 * time.Second, 40 * time.Second, 100 * time.Second} {
		r, took := watch(t, MaxWindow, []time.Duration{gap}, nil)
		if r.Outcome != "healthy" {
			t.Errorf("gap %s: %s %v", gap, r.Outcome, r.Reasons)
		}
		if took < gap || took > gap+sampleInterval {
			t.Errorf("gap %s: finished after %s, want as soon as the chain advanced", gap, took)
		}
	}
}

func TestStallIsReportedWithinMaxWindow(t *testing.T) {
	r, took := watch(t, MaxWindow, nil, nil)
	if r.Outcome != "stalled" || took != MaxWindow {
		t.Fatalf("%s %v after %s", r.Outcome, r.Reasons, took)
	}
	// Without a usable frontier age, the observed time alone must show it.
	r, _ = watch(t, MaxWindow, nil, func(_ time.Duration, o *doctor.NodeObservation) { o.Sample.Node.FrontierAge = 0 })
	if r.Outcome != "stalled" {
		t.Fatalf("%s %v", r.Outcome, r.Reasons)
	}
}

func TestExplicitWindowIsNeverExtended(t *testing.T) {
	r, took := watch(t, DefaultWindow, []time.Duration{40 * time.Second}, nil)
	if r.Outcome != "unknown" || took != DefaultWindow {
		t.Fatalf("%s %v after %s", r.Outcome, r.Reasons, took)
	}
}

func TestConclusiveResultsFinishOnTime(t *testing.T) {
	steady := []time.Duration{3 * time.Second, 13 * time.Second, 23 * time.Second}
	for _, tc := range []struct {
		name, want string
		edit       func(time.Duration, *doctor.NodeObservation)
	}{
		{"healthy", "healthy", nil},
		// Early progress must not hide a crash later in the first window.
		{"late restart", "failed", func(elapsed time.Duration, o *doctor.NodeObservation) {
			if elapsed >= 20*time.Second {
				o.Sample.Service.MainPID, o.Sample.Service.NRestarts = 43, 1
			}
		}},
		{"down", "failed", func(_ time.Duration, o *doctor.NodeObservation) { o.Sample.Service.ActiveState = "failed" }},
	} {
		r, took := watch(t, MaxWindow, steady, tc.edit)
		if r.Outcome != tc.want || took != DefaultWindow {
			t.Errorf("%s: %s %v after %s", tc.name, r.Outcome, r.Reasons, took)
		}
	}
}

func TestProblemsWhileWatchingLonger(t *testing.T) {
	gap := []time.Duration{60 * time.Second}
	// One unanswered RPC while waiting is not a failed node.
	r, _ := watch(t, MaxWindow, gap, func(elapsed time.Duration, o *doctor.NodeObservation) {
		if elapsed == 40*time.Second {
			o.Sample.Node = metrics.NodeSample{}
		}
	})
	if r.Outcome != "healthy" {
		t.Errorf("one missed RPC: %s %v", r.Outcome, r.Reasons)
	}
	// A restart is, even if the chain advances afterwards.
	r, _ = watch(t, MaxWindow, gap, func(elapsed time.Duration, o *doctor.NodeObservation) {
		if elapsed >= 40*time.Second {
			o.Sample.Service.MainPID, o.Sample.Service.NRestarts = 43, 1
		}
	})
	if r.Outcome != "failed" {
		t.Errorf("restart: %s %v", r.Outcome, r.Reasons)
	}
}

func TestFailureDoesNotRepeatItself(t *testing.T) {
	report := Report{Outcome: "stalled", Reasons: []string{"no progress"}}
	e := &Failure{Report: report, RecoveryID: "point", Cause: &Failure{Report: report}}
	if got := e.Error(); strings.Count(got, "no progress") != 1 || !strings.Contains(got, "nomctl restore point point") {
		t.Error(got)
	}
	// Anything the inner failure adds is still shown.
	e.Cause = &Failure{Report: report, Cause: errors.New("disk full")}
	if got := e.Error(); strings.Count(got, "no progress") != 1 || !strings.Contains(got, "disk full") {
		t.Error(got)
	}
	e.Cause = &Failure{Report: Report{Outcome: "failed", Reasons: []string{"no peers"}}}
	if got := e.Error(); !strings.Contains(got, "no peers") {
		t.Error(got)
	}
}
