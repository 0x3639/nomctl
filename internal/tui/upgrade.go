package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/0x3639/nomctl/internal/validator"
	"github.com/charmbracelet/huh"
)

// PickNodeRelease defaults to the newest published release (the first entry).
func PickNodeRelease(releases []nodeupgrade.Release) (string, error) {
	return PickNodeReleaseFor("SELECT GO-ZENON RELEASE:", releases)
}

// PickNodeReleaseFor lets the user select a release with a custom heading.
func PickNodeReleaseFor(title string, releases []nodeupgrade.Release) (string, error) {
	if len(releases) == 0 {
		return "", fmt.Errorf("no published releases available")
	}
	options := make([]huh.Option[string], 0, len(releases))
	for i, r := range releases {
		date := r.PublishedAt
		if date.IsZero() {
			date = r.CreatedAt
		}
		label := fmt.Sprintf("%s · %s", r.Tag, date.Format("2006-01-02"))
		if r.Prerelease {
			label += " (prerelease)"
		}
		if i == 0 {
			label += " (most recent)"
		}
		options = append(options, huh.NewOption(label, r.Tag))
	}
	chosen := releases[0].Tag
	sel := huh.NewSelect[string]().Title(title).Options(options...).Value(&chosen).Height(12)
	if err := runForm(sel); err != nil {
		return "", err
	}
	return chosen, nil
}

// ChooseNodeRelease is shared by the CLI and main-menu action.
func ChooseNodeRelease(ctx context.Context, client *nodeupgrade.Client, tag string, pick bool) (nodeupgrade.Release, error) {
	return ChooseNodeReleaseFor(ctx, client, tag, "SELECT GO-ZENON RELEASE:", pick)
}

// ChooseNodeReleaseFor lists releases from client and selects tag or opens a picker.
func ChooseNodeReleaseFor(ctx context.Context, client *nodeupgrade.Client, tag, title string, pick bool) (nodeupgrade.Release, error) {
	releases, err := client.List(ctx)
	if err != nil {
		return nodeupgrade.Release{}, err
	}
	tag = strings.TrimSpace(tag)
	if tag == "" && pick {
		tag, err = PickNodeReleaseFor(title, releases)
		if err != nil {
			return nodeupgrade.Release{}, err
		}
	}
	return nodeupgrade.SelectIn(releases, tag, client.Repository())
}

func ConfirmNodeUpgrade(cfg config.Config, release nodeupgrade.Release) (bool, error) {
	return ConfirmNodeUpgradeWithPlan(cfg, release, nodeupgrade.PlanUpgrade(cfg, validator.KindGoZenon))
}

// ConfirmNodeUpgradeWithPlan describes signed go-zenon release upgrades,
// adding an explicit resync warning if switching back from go-zenon-v1.
func ConfirmNodeUpgradeWithPlan(cfg config.Config, release nodeupgrade.Release, plan nodeupgrade.UpgradePlan) (bool, error) {
	msg := fmt.Sprintf("Upgrade %s to %s from go-zenon-releases?\n\n%s", cfg.BinaryName, release.Tag, upgradeRestorePointSummary(cfg))
	if plan.NeedsResync {
		msg += "\n\nSTORAGE ENGINE SWITCH (pebble -> goleveldb): existing chain data will be wiped after the restore point is captured, and the node will resync from genesis. Wallet and config.json are preserved.\nTip: if you have a pre-switch go-zenon restore point, use 'Restore from restore point' instead to avoid resyncing."
		if plan.HasProducer {
			msg += fmt.Sprintf("\n\nPILLAR WARNING: Producer %s is configured. An in-place resync will cause missed momentums until sync completes.", plan.ProducerAddress)
		}
	}
	msg += fmt.Sprintf("\n\nVerify download, stop %s, save the restore-point data, install at %s,\nstart service, then finish the restore-point archive.", cfg.ServiceName, cfg.BinaryPath())
	return Confirm(msg)
}

func UpgradeNode(cfg config.Config) error {
	ctx := context.Background()
	client := nodeupgrade.NewClient(cfg.GitHubToken)
	release, err := ChooseNodeRelease(ctx, client, "", true)
	if err != nil {
		return err
	}
	plan := nodeupgrade.PlanUpgrade(cfg, validator.KindGoZenon)
	if err := ChooseUpgradeRestorePointKeep(&cfg); err != nil {
		return err
	}
	ok, err := ConfirmNodeUpgradeWithPlan(cfg, release, plan)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return RecoverChange(cfg, withLock("upgrade node", func() error {
		return nodeupgrade.RunWithOptions(ctx, cfg, client, release, nodeupgrade.Options{AllowResync: plan.NeedsResync})
	}))
}

// ConfirmV1BetaDeploy warns about Early Beta status and full genesis sync before
// installing go-zenon-v1 from scratch.
func ConfirmV1BetaDeploy(cfg config.Config, repo string, release nodeupgrade.Release, needsResync, forPillar bool) (bool, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Deploy go-zenon-v1 %s (EARLY BETA) from %s?\n\n", release.Tag, repo)
	b.WriteString("EARLY BETA NOTICE: go-zenon-v1 is an early beta validator using CockroachDB Pebble v2 storage. It requires a complete sync from genesis (existing go-zenon bootstrap snapshots are incompatible).\n")
	if forPillar {
		b.WriteString("\nPILLAR WARNING: Do not run production Pillar keys on early beta software without independent review and verified cold backups.\n")
	}
	if needsResync {
		fmt.Fprintf(&b, "\nLeftover incompatible chain data in %s will be wiped before starting (wallet and config.json are preserved).\n", cfg.ZnnDir)
	}
	fmt.Fprintf(&b, "\nVerify release checksums, install at %s, configure %s, and start syncing from genesis.", cfg.BinaryPath(), cfg.ServiceUnit())
	return Confirm(b.String())
}

// ConfirmV1BetaUpgrade explains the Early Beta warning, mandatory restore point,
// and full resync / Pillar downtime impact when switching from go-zenon.
func ConfirmV1BetaUpgrade(cfg config.Config, repo string, release nodeupgrade.Release, plan nodeupgrade.UpgradePlan) (bool, error) {
	var b strings.Builder
	if plan.NeedsResync {
		fmt.Fprintf(&b, "Switch %s to go-zenon-v1 %s (EARLY BETA) from %s?\n\n", cfg.BinaryName, release.Tag, repo)
		b.WriteString("EARLY BETA & COMPLETE RESYNC REQUIRED:\n")
		b.WriteString("go-zenon-v1 uses CockroachDB Pebble v2 instead of goleveldb. After saving your pre-upgrade restore point, nomctl will wipe nom, network, consensus, cache and log (keeping wallet and config.json) and resync from genesis.\n")
		b.WriteString("You can revert to your previous synced go-zenon binary and chain data at any time via 'Restore from restore point'.\n")
		if plan.HasProducer {
			fmt.Fprintf(&b, "\nPILLAR WARNING: Producer %s is configured on this node.\nAn in-place resync will cause missed momentums for the entire sync duration. For production Pillars, test on a fresh server first and keep verified cold backups.\n", plan.ProducerAddress)
		}
	} else {
		fmt.Fprintf(&b, "Upgrade go-zenon-v1 to %s (EARLY BETA) from %s?\n\n", release.Tag, repo)
		b.WriteString("Existing Pebble chain data is compatible and will be preserved (no resync required).\n")
	}
	fmt.Fprintf(&b, "\n%s\n\nVerify download, stop %s, save the restore-point data, install at %s,\nstart service, then finish the restore-point archive.", upgradeRestorePointSummary(cfg), cfg.ServiceName, cfg.BinaryPath())
	return Confirm(b.String())
}

// DeployV1Beta installs a verified go-zenon-v1 release on a fresh node.
func DeployV1Beta(cfg config.Config) error {
	if err := setupPreflight(cfg); err != nil {
		return err
	}
	ctx := context.Background()
	client, err := nodeupgrade.NewV1Client(cfg.V1ReleaseRepo, cfg.GitHubToken)
	if err != nil {
		return err
	}
	release, err := ChooseNodeReleaseFor(ctx, client, "", "SELECT GO-ZENON-V1 (EARLY BETA) RELEASE:", true)
	if err != nil {
		return err
	}
	dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir)
	needsResync := validator.UpgradeNeedsResync(dataEngine, validator.EnginePebble, hasChainData)
	ok, err := ConfirmV1BetaDeploy(cfg, client.Repository(), release, needsResync, false)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return withLock("deploy go-zenon-v1", func() error {
		return nodeupgrade.DeployRelease(ctx, cfg, client, release, nodeupgrade.DeployOptions{AllowResync: needsResync})
	})
}

// UpgradeV1Beta upgrades an existing node to a go-zenon-v1 release (with
// automatic restore point and resync when switching from go-zenon).
func UpgradeV1Beta(cfg config.Config) error {
	ctx := context.Background()
	client, err := nodeupgrade.NewV1Client(cfg.V1ReleaseRepo, cfg.GitHubToken)
	if err != nil {
		return err
	}
	release, err := ChooseNodeReleaseFor(ctx, client, "", "SELECT GO-ZENON-V1 (EARLY BETA) RELEASE:", true)
	if err != nil {
		return err
	}
	plan := nodeupgrade.PlanUpgrade(cfg, validator.KindGoZenonV1)
	if err := ChooseUpgradeRestorePointKeep(&cfg); err != nil {
		return err
	}
	ok, err := ConfirmV1BetaUpgrade(cfg, client.Repository(), release, plan)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return RecoverChange(cfg, withLock("upgrade to go-zenon-v1", func() error {
		return nodeupgrade.RunWithOptions(ctx, cfg, client, release, nodeupgrade.Options{AllowResync: plan.NeedsResync})
	}))
}

// ConfirmSourceUpgrade describes downtime and the mandatory safety backup.
func ConfirmSourceUpgrade(cfg config.Config) (bool, error) {
	return ConfirmSourceUpgradeWithPlan(cfg, nodeupgrade.PlanUpgrade(cfg, validator.KindForRepo(cfg.RepoURL)))
}

// ConfirmSourceUpgradeWithPlan includes storage-engine resync and Pillar
// warnings when building across implementations (e.g. go-zenon <-> go-zenon-v1).
func ConfirmSourceUpgradeWithPlan(cfg config.Config, plan nodeupgrade.UpgradePlan) (bool, error) {
	msg := fmt.Sprintf("Upgrade a node from source?\n\nRepository: %s\nBranch: %s\n\n%s", cfg.RepoURL, cfg.BranchName, upgradeRestorePointSummary(cfg))
	if plan.NeedsResync {
		msg += fmt.Sprintf("\n\nSTORAGE ENGINE SWITCH (%s -> %s): chain data will be wiped after the restore point is captured, and the node will resync from genesis (wallet and config.json are preserved).", plan.DataEngine, plan.TargetEngine)
		if plan.HasProducer {
			msg += fmt.Sprintf("\n\nPILLAR WARNING: Producer %s is configured. An in-place resync will cause missed momentums until sync completes.", plan.ProducerAddress)
		}
	}
	msg += fmt.Sprintf("\n\nBuild while the node runs, then stop %s, save the restore-point data,\ninstall at %s, start, and finish the restore-point archive.", cfg.ServiceName, cfg.BinaryPath())
	return Confirm(msg)
}

func upgradeRestorePointSummary(cfg config.Config) string {
	keep := "Keep indefinitely; delete individually in Manage restore points."
	if cfg.RestorePointKeepDays > 0 {
		keep = fmt.Sprintf("Eligible for manual pruning after %d day(s) in Manage restore points; never auto-deleted.", cfg.RestorePointKeepDays)
	}
	return "A restore point is required: nomctl backs up current chain data and znnd before installing.\n" +
		keep + "\nWallet and config use a separate encrypted backup."
}

func UpgradeSource(cfg config.Config) error {
	if err := setupPreflight(cfg); err != nil {
		return err
	}
	repo, branch, err := PickSource(cfg)
	if err != nil {
		return err
	}
	cfg.RepoURL, cfg.BranchName = repo, branch
	plan := nodeupgrade.PlanUpgrade(cfg, validator.KindForRepo(repo))
	if err := ChooseUpgradeRestorePointKeep(&cfg); err != nil {
		return err
	}
	ok, err := ConfirmSourceUpgradeWithPlan(cfg, plan)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return RecoverChange(cfg, withLock("upgrade node from source", func() error {
		return nodeupgrade.FromSourceWithOptions(context.Background(), cfg, repo, branch, nodeupgrade.Options{AllowResync: plan.NeedsResync})
	}))
}
