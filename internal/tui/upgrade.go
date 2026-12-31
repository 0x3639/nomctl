package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/nodeupgrade"
	"github.com/charmbracelet/huh"
)

// PickNodeRelease defaults to the newest published release (the first entry).
func PickNodeRelease(releases []nodeupgrade.Release) (string, error) {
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
	sel := huh.NewSelect[string]().Title("SELECT GO-ZENON RELEASE:").Options(options...).Value(&chosen).Height(12)
	if err := runForm(sel); err != nil {
		return "", err
	}
	return chosen, nil
}

// ChooseNodeRelease lists releases from client and selects tag or opens a picker.
// It is shared by the CLI and the main menu.
func ChooseNodeRelease(ctx context.Context, client *nodeupgrade.Client, tag string, pick bool) (nodeupgrade.Release, error) {
	tag = strings.TrimSpace(tag)
	if accept := client.Spec().AcceptTag; tag != "" && accept != nil && !accept(tag) {
		return nodeupgrade.Release{}, fmt.Errorf("--release cannot install %q: for v0.0.x, build from source or use upgrade-node --signed", tag)
	}
	releases, err := client.List(ctx)
	if err != nil {
		return nodeupgrade.Release{}, err
	}
	if tag == "" && pick {
		tag, err = PickNodeRelease(releases)
		if err != nil {
			return nodeupgrade.Release{}, err
		}
	}
	return nodeupgrade.SelectIn(releases, tag, client.Repository())
}

// ConfirmNodeUpgradeWithPlan describes signed v0.0.x release upgrades,
// adding an explicit resync warning when existing chain data cannot be kept.
func ConfirmNodeUpgradeWithPlan(cfg config.Config, release nodeupgrade.Release, plan nodeupgrade.UpgradePlan) (bool, error) {
	msg := fmt.Sprintf("Upgrade %s to %s from go-zenon-releases?\n\n%s", cfg.BinaryName, release.Tag, upgradeRestorePointSummary(cfg))
	if plan.NeedsResync {
		msg += resyncNotice(plan)
		if plan.InstalledValidator.IsPebble() {
			msg += "\nTip: if you have a restore point from before the switch, use 'Restore from restore point' instead to avoid resyncing."
		}
		if plan.HasProducer {
			msg += fmt.Sprintf("\n\nPILLAR WARNING: Producer %s is configured. An in-place resync will cause missed momentums until sync completes.", plan.ProducerAddress)
		}
	}
	msg += fmt.Sprintf("\n\nVerify download, stop %s, save the restore-point data, install at %s,\nstart service, then finish the restore-point archive.", cfg.ServiceName, cfg.BinaryPath())
	return Confirm(msg)
}

func UpgradeNode(cfg config.Config) error {
	ctx := context.Background()
	client := nodeupgrade.NewSignedClient(cfg.GitHubToken)
	release, err := ChooseNodeRelease(ctx, client, "", true)
	if err != nil {
		return err
	}
	plan := nodeupgrade.PlanUpgrade(cfg, client.KindFor(release))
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

// releaseCandidateNotice is empty for final releases.
func releaseCandidateNotice(release nodeupgrade.Release) string {
	if !release.Prerelease {
		return ""
	}
	return fmt.Sprintf("RELEASE CANDIDATE: %s is a pre-release for testing before the final version.\n", release.Tag)
}

func resyncNotice(plan nodeupgrade.UpgradePlan) string {
	return fmt.Sprintf("\n\nCOMPLETE RESYNC REQUIRED (%s -> %s): existing chain data will be wiped after the restore point is captured, and the node will resync from genesis. Wallet and config.json are preserved.", plan.InstalledValidator, plan.TargetValidator)
}

// ConfirmReleaseDeploy explains release status and the full sync from genesis before
// installing a go-zenon release from scratch.
func ConfirmReleaseDeploy(cfg config.Config, repo string, release nodeupgrade.Release, needsResync, forPillar bool) (bool, error) {
	return Confirm(releaseDeployMessage(cfg, repo, release, needsResync, forPillar))
}

func releaseDeployMessage(cfg config.Config, repo string, release nodeupgrade.Release, needsResync, forPillar bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Deploy go-zenon %s from %s?\n\n", release.Tag, repo)
	b.WriteString(releaseCandidateNotice(release))
	b.WriteString("This node syncs from genesis. Chain data, backups and bootstrap snapshots from v0.0.x nodes cannot be used.\n")
	if forPillar && release.Prerelease {
		b.WriteString("\nPILLAR WARNING: Do not run production Pillar keys on a release candidate without independent review and verified cold backups.\n")
	}
	if needsResync {
		fmt.Fprintf(&b, "\nLeftover chain data in %s will be wiped before starting (wallet and config.json are preserved).\n", cfg.ZnnDir)
	}
	fmt.Fprintf(&b, "\nVerify release checksums, install at %s, configure %s, and start syncing from genesis.", cfg.BinaryPath(), cfg.ServiceUnit())
	return b.String()
}

// ConfirmReleaseUpgrade explains the mandatory restore point and the full resync and
// Pillar downtime when switching from another node.
func ConfirmReleaseUpgrade(cfg config.Config, repo string, release nodeupgrade.Release, plan nodeupgrade.UpgradePlan) (bool, error) {
	return Confirm(releaseUpgradeMessage(cfg, repo, release, plan))
}

func releaseUpgradeMessage(cfg config.Config, repo string, release nodeupgrade.Release, plan nodeupgrade.UpgradePlan) string {
	var b strings.Builder
	if plan.NeedsResync {
		fmt.Fprintf(&b, "Switch %s from %s to go-zenon %s from %s?\n\n", cfg.BinaryName, plan.InstalledValidator, release.Tag, repo)
		b.WriteString(releaseCandidateNotice(release))
		fmt.Fprintf(&b, "COMPLETE RESYNC REQUIRED: go-zenon %s cannot use the chain data of the installed node. After saving your pre-upgrade restore point, nomctl will wipe nom, network, consensus, cache and log (keeping wallet and config.json) and resync from genesis.\n", release.Tag)
		b.WriteString("You can return to your previous binary and synced chain data at any time via 'Restore from restore point'.\n")
		if plan.HasProducer {
			fmt.Fprintf(&b, "\nPILLAR WARNING: Producer %s is configured on this node.\nThe resync will cause missed momentums until it completes. For production Pillars, sync a fresh server first and keep verified cold backups.\n", plan.ProducerAddress)
		}
	} else {
		fmt.Fprintf(&b, "Upgrade to go-zenon %s from %s?\n\n", release.Tag, repo)
		b.WriteString(releaseCandidateNotice(release))
		if plan.HasChainData {
			b.WriteString("The installed node uses the same chain data format, so chain data is kept (no resync).\n")
		} else {
			b.WriteString("No chain data was found; the node will sync from genesis.\n")
		}
	}
	fmt.Fprintf(&b, "\n%s\n\nVerify download, stop %s, save the restore-point data, install at %s,\nstart service, then finish the restore-point archive.", upgradeRestorePointSummary(cfg), cfg.ServiceName, cfg.BinaryPath())
	return b.String()
}

// DeployRelease installs a verified go-zenon release on a fresh node.
func DeployRelease(cfg config.Config) error {
	if err := setupPreflight(cfg); err != nil {
		return err
	}
	ctx := context.Background()
	client := nodeupgrade.NewReleaseClient(cfg.GitHubToken)
	release, err := ChooseNodeRelease(ctx, client, "", true)
	if err != nil {
		return err
	}
	needsResync := nodeupgrade.DeployNeedsResync(cfg, client.KindFor(release))
	ok, err := ConfirmReleaseDeploy(cfg, client.Repository(), release, needsResync, false)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return withLock("deploy release", func() error {
		return nodeupgrade.DeployRelease(ctx, cfg, client, release, nodeupgrade.DeployOptions{AllowResync: needsResync})
	})
}

// UpgradeRelease upgrades an existing node to a go-zenon release, with an
// automatic restore point and a full resync when switching from another node.
func UpgradeRelease(cfg config.Config) error {
	ctx := context.Background()
	client := nodeupgrade.NewReleaseClient(cfg.GitHubToken)
	release, err := ChooseNodeRelease(ctx, client, "", true)
	if err != nil {
		return err
	}
	plan := nodeupgrade.PlanUpgrade(cfg, client.KindFor(release))
	if err := ChooseUpgradeRestorePointKeep(&cfg); err != nil {
		return err
	}
	ok, err := ConfirmReleaseUpgrade(cfg, client.Repository(), release, plan)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return RecoverChange(cfg, withLock("upgrade to release", func() error {
		return nodeupgrade.RunWithOptions(ctx, cfg, client, release, nodeupgrade.Options{AllowResync: plan.NeedsResync})
	}))
}

// ConfirmSourceUpgradeWithPlan describes downtime and the mandatory restore
// point, adding resync and Pillar warnings when chain data cannot be kept.
func ConfirmSourceUpgradeWithPlan(cfg config.Config, plan nodeupgrade.UpgradePlan) (bool, error) {
	msg := fmt.Sprintf("Upgrade a node from source?\n\nRepository: %s\nBranch: %s\n\n%s", cfg.RepoURL, cfg.BranchName, upgradeRestorePointSummary(cfg))
	if plan.NeedsResync {
		msg += resyncNotice(plan)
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
	plan := nodeupgrade.PlanSourceUpgrade(context.Background(), cfg, repo, branch)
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
