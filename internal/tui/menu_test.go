package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/deploy"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/0x3639/nomctl/internal/rollback"
	"github.com/0x3639/nomctl/internal/validator"
)

func TestMenuOptions(t *testing.T) {
	opts := MenuOptions()
	want := []string{"Manage node", "Backups & recovery", "Install & upgrade", "Pillar & orchestrator", "Alerts & tools", "Exit"}
	if len(opts) != len(want) {
		t.Fatalf("unexpected options: %+v", opts)
	}
	for i, label := range want {
		if opts[i].Key != label {
			t.Errorf("label %d = %q", i, opts[i].Key)
		}
	}
}

func TestRequestedLabelsAndReachableActions(t *testing.T) {
	labels := map[Action]string{
		ActionDoctor:         "Check my node",
		ActionMigration:      "Migrate to a new device",
		ActionVerifyRecovery: "Verify recovery files",
		ActionRestore:        "Restore from backup",
		ActionBackupSchedule: "Backup status & schedule", ActionManageBackups: "Manage backups",
		ActionCreatePoint: "Create restore point", ActionRestorePoint: "Restore from restore point", ActionManagePoints: "Manage restore points",
		ActionBootstrap: `Restore from "trusted" bootstrap snapshot`,
		ActionDeploy:    "Deploy a node from source", ActionUpgradeSource: "Upgrade a node from source",
		ActionDeployRelease:  "Deploy a node from release",
		ActionUpgradeNode:    "Upgrade a node from signed release",
		ActionUpgradeRelease: "Upgrade a node from release",
		ActionRollback:       "Roll back momentums",
		ActionOrchInstall:    "Install orchestrator",
		ActionOrchUpgrade:    "Upgrade orchestrator",
		ActionOrchBackup:     "Backup sync data",
		ActionOrchCopySync:   "Copy sync data to another server",
		ActionOrchConfig:     "Edit config.json",
		ActionOrchTemplates:  "Apply sync templates",
	}
	seen := map[Action]bool{}
	for group, menu := range menus {
		if group == "" {
			continue
		}
		entries := menuEntries(group)
		if entries[len(entries)-1].action != ActionBack {
			t.Errorf("%s has no Back", group)
		}
		for _, entry := range menu.entries {
			if seen[entry.action] {
				t.Errorf("duplicate action %s", entry.action)
			}
			seen[entry.action] = true
			if expected, ok := labels[entry.action]; ok && entry.label != expected {
				t.Errorf("%s: %q", entry.action, entry.label)
			}
		}
	}
	for action := range labels {
		if !seen[action] {
			t.Errorf("missing action %s", action)
		}
	}
}

func TestMenusDoNotMentionRetiredNames(t *testing.T) {
	for group, menu := range menus {
		for _, entry := range menu.entries {
			text := strings.ToLower(entry.label + " " + entry.description)
			if strings.Contains(text, "beta") || strings.Contains(text, "v1") {
				t.Errorf("%s: %q uses a retired name", group, text)
			}
		}
	}
	for _, choice := range deploy.RepoChoices {
		if !strings.HasSuffix(choice.URL, "/go-zenon.git") {
			t.Errorf("unexpected repository offered: %s", choice.URL)
		}
	}
}

func TestReleasePromptsStateTheResync(t *testing.T) {
	cfg := config.Default()
	rc := nodeupgrade.Release{Tag: "v1.0.0-rc1", Prerelease: true}
	repo := validator.GoZenonReleaseRepo
	switching := nodeupgrade.UpgradePlan{InstalledValidator: validator.KindLegacy, TargetValidator: validator.KindGoZenon,
		HasChainData: true, NeedsResync: true, HasProducer: true, ProducerAddress: "z1producer"}
	got := releaseUpgradeMessage(cfg, repo, rc, switching)
	for _, want := range []string{"v1.0.0-rc1", repo, "RELEASE CANDIDATE", "COMPLETE RESYNC REQUIRED", "PILLAR WARNING", "z1producer", "restore point"} {
		if !strings.Contains(got, want) {
			t.Errorf("switch prompt lacks %q:\n%s", want, got)
		}
	}
	final := nodeupgrade.Release{Tag: "v1.0.0"}
	got = releaseUpgradeMessage(cfg, repo, final, nodeupgrade.UpgradePlan{InstalledValidator: validator.KindGoZenon, HasChainData: true})
	if strings.Contains(got, "RELEASE CANDIDATE") || strings.Contains(got, "RESYNC REQUIRED") || !strings.Contains(got, "chain data is kept") {
		t.Errorf("same-line upgrade prompt:\n%s", got)
	}
	got = releaseDeployMessage(cfg, repo, rc, true, true)
	for _, want := range []string{"syncs from genesis", "will be wiped", "PILLAR WARNING"} {
		if !strings.Contains(got, want) {
			t.Errorf("deploy prompt lacks %q:\n%s", want, got)
		}
	}
	if branchLabel(validator.GoZenonRepoURL, "main") == "main" || branchLabel("https://example.invalid/fork.git", "main") != "main" {
		t.Error("only the official repository's branches have known contents")
	}
}

func TestReleaseTagRejectedBeforeDownload(t *testing.T) {
	// An unusable tag is refused before GitHub is contacted.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ChooseNodeRelease(ctx, nodeupgrade.NewReleaseClient(""), "v0.0.10", false)
	if err == nil || !strings.Contains(err.Error(), "--signed") {
		t.Fatalf("v0.0.x tag: %v", err)
	}
}

func TestRollbackPrompt(t *testing.T) {
	cfg := config.Default()
	got := rollbackMessage(cfg, rollback.Options{Momentums: 100}, 5000, "z1producer")
	for _, want := range []string{"Roll back 100 momentum(s)?", "Current height: 5000 (target about 4900)", "restore point", "z1producer"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
	got = rollbackMessage(cfg, rollback.Options{Height: 42, DryRun: true}, 0, "")
	if !strings.Contains(got, "to height 42?") || !strings.Contains(got, "not changed") || strings.Contains(got, "PILLAR") || strings.Contains(got, "Current height") {
		t.Errorf("dry-run prompt:\n%s", got)
	}
}

func TestSubmenuNavigation(t *testing.T) {
	steps := []struct {
		menu, previous, choice Action
		err                    error
	}{
		{"", "", menuBackups, nil},
		{menuBackups, "", ActionCreatePoint, nil},
		{menuBackups, ActionCreatePoint, ActionRestore, nil},
		{menuBackups, ActionRestore, ActionBack, nil},
		{"", menuBackups, menuInstall, nil},
		{menuInstall, "", "", ErrCancelled},
		{"", menuInstall, ActionExit, nil},
	}
	index := 0
	choose := func(menu, previous Action) (Action, error) {
		if index >= len(steps) {
			t.Fatal("menu did not exit")
		}
		step := steps[index]
		index++
		if menu != step.menu || previous != step.previous {
			t.Fatalf("step %d: menu=%s previous=%s", index, menu, previous)
		}
		return step.choice, step.err
	}
	var calls []Action
	dispatch := func(_ *config.Config, a Action) error { calls = append(calls, a); return ErrCancelled }
	cfg := config.Default()
	if err := runMenus(&cfg, choose, dispatch); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != ActionCreatePoint || calls[1] != ActionRestore {
		t.Fatal(calls)
	}
}

func TestOrchestratorNestedMenuNavigation(t *testing.T) {
	if got := menuTitle(menuOrchestrator); got != "nomctl › Pillar & orchestrator › Orchestrator" {
		t.Fatalf("menuTitle(menuOrchestrator) = %q", got)
	}
	steps := []struct {
		menu, previous, choice Action
		err                    error
	}{
		{"", "", menuPillar, nil},
		{menuPillar, "", menuOrchestrator, nil},
		{menuOrchestrator, "", ActionOrchTemplates, nil},
		{menuOrchestrator, ActionOrchTemplates, ActionBack, nil},
		{menuPillar, menuOrchestrator, ActionBack, nil},
		{"", menuPillar, ActionExit, nil},
	}
	index := 0
	choose := func(menu, previous Action) (Action, error) {
		if index >= len(steps) {
			t.Fatal("menu did not exit")
		}
		step := steps[index]
		index++
		if menu != step.menu || previous != step.previous {
			t.Fatalf("step %d: menu=%s previous=%s, want menu=%s previous=%s", index, menu, previous, step.menu, step.previous)
		}
		return step.choice, step.err
	}
	var calls []Action
	dispatch := func(_ *config.Config, a Action) error { calls = append(calls, a); return nil }
	cfg := config.Default()
	if err := runMenus(&cfg, choose, dispatch); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != ActionOrchTemplates {
		t.Fatalf("calls = %v", calls)
	}
}

func TestParsers(t *testing.T) {
	for in, want := range map[string]int{"1": 1, "30": 30, "7": 7} {
		if n, ok := ParseMaxBackups(in); !ok || n != want {
			t.Errorf("ParseMaxBackups(%q) = %d,%v", in, n, ok)
		}
	}
	for _, in := range []string{"0", "31", "abc", "", "100"} {
		if _, ok := ParseMaxBackups(in); ok {
			t.Errorf("ParseMaxBackups(%q) should be invalid", in)
		}
	}
	if n, ok := ParseCadenceDays("365"); !ok || n != 365 {
		t.Error("365 days should be valid")
	}
	if _, ok := ParseCadenceDays("366"); ok {
		t.Error("366 days should be invalid")
	}
	for in, want := range map[string]int{"0": 0, "9": 9, "10": 10, "23": 23} {
		if n, ok := ParseHour(in); !ok || n != want {
			t.Errorf("ParseHour(%q) = %d,%v", in, n, ok)
		}
	}
	for _, in := range []string{"24", "-1", "x", ""} {
		if _, ok := ParseHour(in); ok {
			t.Errorf("ParseHour(%q) should be invalid", in)
		}
	}
}

func TestDispatchUnknown(t *testing.T) {
	cfg := config.Default()
	if err := Dispatch(&cfg, Action("bogus")); err == nil {
		t.Error("unknown action should error")
	}
}
