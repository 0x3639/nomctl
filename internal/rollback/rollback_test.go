package rollback

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/execx"
	"github.com/0x3639/nomctl/internal/validator"
)

const hash = "ab54f0c1ab54f0c1ab54f0c1ab54f0c1ab54f0c1ab54f0c1ab54f0c1ab54f0c1"

// fixture installs a scripted node at height 500 that refuses to touch chain
// data while its service is active, like znnd's data directory lock does.
func fixture(t *testing.T, state string) (cfg config.Config, events func() string) {
	t.Helper()
	execx.Configure(false, nil)
	oldDetect := detectBinary
	t.Cleanup(func() { detectBinary = oldDetect })
	detectBinary = func(string) (string, validator.Kind) { return "v1.0.0-rc1", validator.KindGoZenon }
	root := t.TempDir()
	cfg = config.Default()
	cfg.InstallDir = filepath.Join(root, "bin")
	cfg.ZnnDir = filepath.Join(root, "data")
	log := filepath.Join(root, "events")
	t.Setenv("EVENTS", log)
	t.Setenv("STATE", filepath.Join(root, "state"))
	t.Setenv("HEIGHT", filepath.Join(root, "height"))
	for _, v := range []string{"DRY_FAIL", "DRY_TARGET", "ROLL_EXIT", "ROLL_OUTPUT", "FAIL_STOP", "AFTER_STOP", "SIGNAL", "SIGNAL_AT"} {
		t.Setenv(v, "")
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "state"), state)
	write(filepath.Join(root, "height"), "500")
	write(cfg.BinaryPath(), `#!/bin/sh
[ "$1" = --data ] && [ "$3" = rollback ] || exit 64
shift 3
echo "znnd $*" >> "$EVENTS"
case "$(cat "$STATE")" in inactive|failed) ;; *) echo 'error: data directory is locked' >&2; exit 1 ;; esac
from=$(cat "$HEIGHT")
case "$1" in
  --height) target=$2 ;;
  --blocks) target=$((from - $2)) ;;
  *) exit 64 ;;
esac
[ "$target" -ge 1 ] && [ "$target" -le "$from" ] || { echo 'error: invalid target' >&2; exit 1; }
case "$*" in
  *--dry-run*)
    if [ "$SIGNAL_AT" = plan ]; then kill -s "$SIGNAL" "$PPID"; sleep 5; exit 1; fi
    [ -z "$DRY_FAIL" ] || { echo 'error: missing inverse patch' >&2; exit 1; }
    if [ "$target" = "$from" ]; then echo "already at height $from (`+hash+`); nothing to roll back"; exit 0; fi
    echo 'dry-run: no databases were modified'
    echo '  data:      /data'
    echo "  from:      height $from (`+hash+`)"
    echo "  target:    height ${DRY_TARGET:-$target} (`+hash+`)"
    echo "  rollback:  $((from - target)) momentum(s)"
    exit 0 ;;
esac
if [ "$SIGNAL_AT" = rollback ]; then
  # Like znnd: finish the current batch, then report where it stopped.
  trap 'echo interrupted >> "$EVENTS"; stopping=1' INT
  kill -s "$SIGNAL" "$PPID"
  while [ -z "$stopping" ]; do sleep 0.02; done
  sleep 0.1
  echo 495 > "$HEIGHT"; echo 'error: rollback stopped at height 495' >&2; exit 1
fi
if [ -n "$ROLL_EXIT" ]; then printf 'rollback progress: 1/10\nerror: rollback stopped\n' >&2; exit "$ROLL_EXIT"; fi
echo "$target" > "$HEIGHT"
if [ -n "$ROLL_OUTPUT" ]; then echo "$ROLL_OUTPUT"; exit 0; fi
echo 'rollback complete'
echo "  from:      height $from (`+hash+`)"
echo "  to:        height $target (`+hash+`)"
echo "  removed:   $((from - target)) momentum(s) in 1 batch(es)"
`)
	write(filepath.Join(root, "tools", "systemctl"), `#!/bin/sh
case "$1" in
  status) exit 0 ;;
  show)
    if [ "$SIGNAL_AT" = before-rollback ] && grep -q dry-run "$EVENTS" 2>/dev/null && ! grep -q signalled "$EVENTS"; then
      echo signalled >> "$EVENTS"; kill -s "$SIGNAL" "$PPID"; sleep 0.2
    fi
    printf 'LoadState=loaded\nActiveState=%s\n' "$(cat "$STATE")" ;;
  stop)
    echo stop >> "$EVENTS"
    [ -z "$FAIL_STOP" ] || exit 1
    printf %s "${AFTER_STOP:-inactive}" > "$STATE" ;;
  start) echo start >> "$EVENTS"; printf active > "$STATE" ;;
  *) exit 1 ;;
esac
`)
	t.Setenv("PATH", filepath.Join(root, "tools")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cfg, func() string {
		data, err := os.ReadFile(log)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		return string(data)
	}
}

func height(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("HEIGHT"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestRunStopsChecksRollsBackAndRestarts(t *testing.T) {
	for _, tc := range []struct {
		name, state  string
		opts         Options
		want, events string
	}{
		{"momentums on a running node", "active", Options{Momentums: 100}, "400",
			"stop\nznnd --blocks 100 --dry-run\nznnd --height 400\nstart\n"},
		{"height with maintenance", "active", Options{Height: 7, RebuildCache: true, Compact: true}, "7",
			"stop\nznnd --height 7 --rebuild-cache --compact --dry-run\nznnd --height 7 --rebuild-cache --compact\nstart\n"},
		{"stopped node stays stopped", "inactive", Options{Momentums: 1}, "499",
			"stop\nznnd --blocks 1 --dry-run\nznnd --height 499\n"},
		{"dry run changes nothing", "active", Options{Momentums: 100, DryRun: true}, "500",
			"stop\nznnd --blocks 100 --dry-run\nstart\n"},
		{"already there", "active", Options{Height: 500}, "500",
			"stop\nznnd --height 500 --dry-run\nstart\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, events := fixture(t, tc.state)
			if err := Run(cfg, tc.opts); err != nil {
				t.Fatal(err)
			}
			if got := height(t); got != tc.want {
				t.Errorf("height = %s, want %s", got, tc.want)
			}
			if got := events(); got != tc.events {
				t.Errorf("events:\n%s\nwant:\n%s", got, tc.events)
			}
		})
	}
}

// Every failure before the rollback starts must leave the height alone and
// return a running node to service.
func TestFailuresBeforeRollbackRestoreTheNode(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		opts Options
	}{
		{"dry run fails", map[string]string{"DRY_FAIL": "1"}, Options{Momentums: 10}},
		{"plan differs from the request", map[string]string{"DRY_TARGET": "3"}, Options{Momentums: 10}},
		{"height differs from the request", map[string]string{"DRY_TARGET": "3"}, Options{Height: 10}},
		{"more momentums than the chain has", nil, Options{Momentums: 500}},
		{"height above the frontier", nil, Options{Height: 501}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, events := fixture(t, "active")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			err := Run(cfg, tc.opts)
			if err == nil || !strings.Contains(err.Error(), "chain data is unchanged") {
				t.Fatalf("err = %v", err)
			}
			if got := height(t); got != "500" {
				t.Errorf("height changed to %s", got)
			}
			got := events()
			if strings.Count(got, "znnd") != 1 || !strings.Contains(got, "--dry-run\nstart\n") {
				t.Errorf("events:\n%s", got)
			}
		})
	}
}

func TestRollbackRequiresConfirmedStop(t *testing.T) {
	for _, env := range [][2]string{{"FAIL_STOP", "1"}, {"AFTER_STOP", "deactivating"}} {
		t.Run(env[0], func(t *testing.T) {
			cfg, events := fixture(t, "active")
			t.Setenv(env[0], env[1])
			if err := Run(cfg, Options{Momentums: 10}); err == nil {
				t.Fatal("unconfirmed stop accepted")
			}
			if got := events(); strings.Contains(got, "znnd") || height(t) != "500" {
				t.Errorf("chain data reached without a confirmed stop:\n%s", got)
			}
		})
	}
}

// Once znnd starts removing momentums the node must not be started on an
// unintended height, and the hint must resume by absolute height.
func TestIncompleteRollbackLeavesNodeStopped(t *testing.T) {
	for _, tc := range []struct{ name, exit, output, want string }{
		{"interrupted", "1", "", "sudo nomctl rollback --height 490 --compact"},
		{"uncertain state", "2", "", "Restore a restore point"},
		{"wrong final height", "", "rollback complete\n  to:        height 495 (" + hash + ")", "expected 490"},
		{"unrecognized output", "", "done", "unexpected znnd rollback output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, events := fixture(t, "active")
			t.Setenv("ROLL_EXIT", tc.exit)
			t.Setenv("ROLL_OUTPUT", tc.output)
			err := Run(cfg, Options{Momentums: 10, Compact: true})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "left stopped") {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.exit != "" && (!strings.Contains(err.Error(), "rollback stopped") || strings.Contains(err.Error(), "progress")) {
				t.Errorf("err = %v, want only the reason from znnd", err)
			}
			if strings.Contains(events(), "start\n") {
				t.Errorf("node started after an incomplete rollback:\n%s", events())
			}
		})
	}
}

// A real signal during any step must either change nothing and return the node to
// service, or leave it stopped with the command to resume.
func TestSignalsDuringEachStep(t *testing.T) {
	for _, name := range []string{"INT", "TERM"} {
		for _, step := range []string{"plan", "before-rollback"} {
			t.Run(name+" "+step, func(t *testing.T) {
				cfg, events := fixture(t, "active")
				t.Setenv("SIGNAL", name)
				t.Setenv("SIGNAL_AT", step)
				err := Run(cfg, Options{Momentums: 10})
				if err == nil || !strings.Contains(err.Error(), "chain data is unchanged") || height(t) != "500" {
					t.Fatalf("height %s, err = %v", height(t), err)
				}
				if got := events(); strings.Contains(got, "znnd --height") || !strings.HasSuffix(got, "start\n") {
					t.Errorf("events:\n%s", got)
				}
			})
		}
		t.Run(name+" rollback", func(t *testing.T) {
			cfg, events := fixture(t, "active")
			t.Setenv("SIGNAL", name)
			t.Setenv("SIGNAL_AT", "rollback")
			err := Run(cfg, Options{Momentums: 10})
			if err == nil || !strings.Contains(err.Error(), "sudo nomctl rollback --height 490") || height(t) != "495" {
				t.Fatalf("height %s, err = %v", height(t), err)
			}
			if got := events(); strings.Count(got, "interrupted\n") != 1 || strings.Contains(got, "start\n") {
				t.Errorf("events:\n%s", got)
			}
		})
	}
}

func TestUnsupportedNodesAreNeverStoppedOrRun(t *testing.T) {
	for _, kind := range []validator.Kind{validator.KindLegacy, validator.KindUnofficial, validator.KindUnknown} {
		cfg, events := fixture(t, "active")
		detectBinary = func(string) (string, validator.Kind) { return "v0.0.10", kind }
		if err := Run(cfg, Options{Momentums: 1}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v", kind, err)
		}
		if got := events(); got != "" {
			t.Errorf("%s: node touched: %s", kind, got)
		}
	}
}

func TestOptionsAndTarget(t *testing.T) {
	for _, opts := range []Options{{}, {Momentums: 1, Height: 1}, {DryRun: true}} {
		if opts.Validate() == nil {
			t.Errorf("%+v accepted", opts)
		}
	}
	if (Options{Momentums: 1}).Validate() != nil || (Options{Height: 1}).Validate() != nil {
		t.Error("valid options refused")
	}
	for _, tc := range []struct {
		frontier, count, want uint64
		ok                    bool
	}{{10, 3, 7, true}, {10, 9, 1, true}, {10, 10, 0, false}, {10, 11, 0, false}, {10, 0, 0, false}, {0, 1, 0, false}} {
		if got, ok := Target(tc.frontier, tc.count); got != tc.want || ok != tc.ok {
			t.Errorf("Target(%d, %d) = %d, %v", tc.frontier, tc.count, got, ok)
		}
	}
}
