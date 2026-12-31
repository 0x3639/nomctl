package cmd

import (
	"regexp"
	"strings"
	"testing"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestNodeUpgradeFlags(t *testing.T) {
	oldCfg := cfg
	flags := upgradeNodeCmd.Flags()
	type flagState struct {
		flag    *pflag.Flag
		value   string
		changed bool
	}
	var saved []flagState
	flags.VisitAll(func(f *pflag.Flag) { saved = append(saved, flagState{f, f.Value.String(), f.Changed}) })
	t.Cleanup(func() {
		cfg = oldCfg
		for _, state := range saved {
			if err := state.flag.Value.Set(state.value); err != nil {
				t.Error(err)
			}
			state.flag.Changed = state.changed
		}
	})
	for _, tc := range []struct {
		name            string
		args            []string
		signed, wantErr bool
	}{
		{"configured source by default", nil, false, false},
		{"source point days", []string{"--restore-point-keep", "7"}, false, false},
		{"signed point indefinite", []string{"--signed", "--restore-point-keep", "indefinite"}, true, false},
		{"invalid point days", []string{"--restore-point-keep", "31"}, false, true},
		{"invalid signed point days", []string{"--signed", "--restore-point-keep", "0"}, true, true},
		{"unattended source", []string{"--yes"}, false, false},
		{"source overrides", []string{"--repo", "https://example.invalid/chosen.git", "--branch", "next"}, false, false},
		{"signed picker", []string{"--signed"}, true, false},
		{"signed version", []string{"--signed", "--version", "v0.0.10"}, true, false},
		{"unattended signed", []string{"--signed", "--yes"}, true, false},
		{"release picker", []string{"--release"}, false, false},
		{"release version", []string{"--release", "--version", "v1.0.0-rc1"}, false, false},
		{"release with resync", []string{"--release", "--resync", "--yes"}, false, false},
		{"signed and release conflict", []string{"--signed", "--release"}, true, true},
		{"release with repo conflict", []string{"--release", "--repo", "https://example.invalid/chosen.git"}, false, true},
		{"release with branch conflict", []string{"--release", "--branch", "main"}, false, true},
		{"version requires signed", []string{"--version", "v0.0.10"}, false, true},
		{"empty version requires signed", []string{"--version", ""}, false, true},
		{"signed disabled with version", []string{"--signed=false", "--version", "v0.0.10"}, false, true},
		{"repo with signed", []string{"--signed", "--repo", "https://example.invalid/chosen.git"}, true, true},
		{"branch with signed", []string{"--signed", "--branch", "next"}, true, true},
		{"empty repo", []string{"--repo", ""}, false, true},
		{"empty branch", []string{"--branch", " "}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags.VisitAll(func(f *pflag.Flag) {
				if err := f.Value.Set(f.DefValue); err != nil {
					t.Fatal(err)
				}
				f.Changed = false
			})
			cfg = config.Default()
			cfg.RepoURL = "https://example.invalid/default.git"
			cfg.BranchName = "configured"
			if err := flags.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if flagNodeUpgradeSigned != tc.signed {
				t.Fatalf("signed=%v, want %v", flagNodeUpgradeSigned, tc.signed)
			}
			if err := applyNodeUpgradeFlags(upgradeNodeCmd); (err != nil) != tc.wantErr {
				t.Fatal(err)
			}
			if tc.name == "source point days" && cfg.RestorePointKeepDays != 7 {
				t.Fatal("upgrade retention flag ignored")
			}
			if tc.name == "signed point indefinite" && cfg.RestorePointKeepDays != 0 {
				t.Fatal("indefinite retention flag ignored")
			}
			if tc.name == "source overrides" {
				if cfg.RepoURL != "https://example.invalid/chosen.git" || cfg.BranchName != "next" {
					t.Fatal("source flags did not override configuration")
				}
			} else if cfg.RepoURL != "https://example.invalid/default.git" || cfg.BranchName != "configured" {
				t.Fatal("configured source changed unexpectedly")
			}
		})
	}
	if flags.Lookup("source") != nil {
		t.Fatal("obsolete --source flag still registered")
	}
}

func TestBackupScheduleCommand(t *testing.T) {
	command, _, err := rootCmd.Find([]string{"backup", "schedule"})
	if err != nil || command != backupScheduleCmd || command.Annotations[annotationRoot] != "true" {
		t.Fatal("schedule command missing or unprivileged", err)
	}
	for _, flag := range []string{"retention-days", "hour"} {
		if command.Flags().Lookup(flag) == nil {
			t.Errorf("missing %s", flag)
		}
	}
}

func TestDeployAndPillarReleaseFlags(t *testing.T) {
	oldCfg := cfg
	t.Cleanup(func() { cfg = oldCfg })

	reset := func(flags *pflag.FlagSet) {
		flags.VisitAll(func(f *pflag.Flag) {
			if err := f.Value.Set(f.DefValue); err != nil {
				t.Fatal(err)
			}
			f.Changed = false
		})
		cfg = config.Default()
	}

	for _, tc := range []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"source default", nil, false},
		{"release", []string{"--release"}, false},
		{"release version and yes", []string{"--release", "--version", "v1.0.0-rc1", "--yes"}, false},
		{"release with resync", []string{"--release", "--resync", "--yes"}, false},
		{"version requires release", []string{"--version", "v1.0.0-rc1"}, true},
		{"resync requires release", []string{"--resync"}, true},
		{"release rejects repo", []string{"--release", "--repo", "https://example.invalid/chosen.git"}, true},
		{"release rejects branch", []string{"--release", "--branch", "main"}, true},
		{"empty version rejected", []string{"--release", "--version", " "}, true},
	} {
		t.Run("deploy/"+tc.name, func(t *testing.T) {
			reset(deployCmd.Flags())
			if err := deployCmd.Flags().Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if err := applyDeployFlags(deployCmd); (err != nil) != tc.wantErr {
				t.Fatalf("applyDeployFlags(%v) = %v, wantErr=%v", tc.args, err, tc.wantErr)
			}
		})
	}
	reset(deployCmd.Flags())

	for _, tc := range []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"stable default", nil, false},
		{"release opt-in", []string{"--release", "--version", "v1.0.0-rc1", "--yes"}, false},
		{"release with resync", []string{"--release", "--resync", "--yes"}, false},
		{"version requires release", []string{"--version", "v1.0.0-rc1"}, true},
		{"resync requires release", []string{"--resync"}, true},
		{"empty version rejected", []string{"--release", "--version", ""}, true},
	} {
		t.Run("pillar-deploy/"+tc.name, func(t *testing.T) {
			reset(pillarDeployCmd.Flags())
			if err := pillarDeployCmd.Flags().Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if err := applyPillarDeployFlags(pillarDeployCmd); (err != nil) != tc.wantErr {
				t.Fatalf("applyPillarDeployFlags(%v) = %v, wantErr=%v", tc.args, err, tc.wantErr)
			}
		})
	}
	reset(pillarDeployCmd.Flags())
}

func TestDeploySourceChosen(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		edit func(*config.Config)
		want bool
	}{
		{"defaults", nil, nil, false},
		{"branch flag naming the default", []string{"--branch", "master"}, nil, true},
		{"repo flag", []string{"--repo", "https://example.invalid/fork.git"}, nil, true},
		{"configured branch", nil, func(c *config.Config) { c.BranchName = "main" }, true},
		{"configured repository", nil, func(c *config.Config) { c.RepoURL = "https://example.invalid/fork.git" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := &cobra.Command{}
			command.Flags().String("repo", "", "")
			command.Flags().String("branch", "", "")
			if err := command.Flags().Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			c := config.Default()
			if tc.edit != nil {
				tc.edit(&c)
			}
			if got := deploySourceChosen(command, c); got != tc.want {
				t.Fatalf("deploySourceChosen = %v, want %v", got, tc.want)
			}
		})
	}
}

// Exact versions such as v1.0.0 are fine; the node itself is just go-zenon.
var retiredName = regexp.MustCompile(`(?i)\bv1([^.0-9]|$)|\bbeta\b`)

func TestHelpDoesNotMentionRetiredNames(t *testing.T) {
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		text := strings.Join([]string{c.Use, c.Short, c.Long, c.Example, c.Flags().FlagUsages()}, "\n")
		if found := retiredName.FindString(text); found != "" {
			t.Errorf("%s: help mentions %q", c.CommandPath(), found)
		}
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if retiredName.MatchString(f.Name) {
				t.Errorf("%s: flag --%s", c.CommandPath(), f.Name)
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
}
