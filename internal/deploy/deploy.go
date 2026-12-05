// Package deploy ports deploy.sh and build.sh: install build dependencies and
// the Go toolchain, clone and build the node, install the binary and create
// the systemd unit.
package deploy

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/execx"
	"github.com/0x3639/nomctl/internal/fsx"
	"github.com/0x3639/nomctl/internal/logx"
	"github.com/0x3639/nomctl/internal/service"
	"github.com/0x3639/nomctl/internal/ui"
	"github.com/0x3639/nomctl/internal/validator"
)

// OfficialRepoURL and OfficialBranch are what a Pillar builds: the
// zenon-network repository's master, regardless of NOMCTL_REPO_URL and
// NOMCTL_BRANCH_NAME, which stay for test nodes.
const (
	OfficialRepoURL = validator.GoZenonRepoURL
	OfficialBranch  = validator.GoZenonBranch
)

// RepoChoices lists the repositories offered by the interactive deploy menu.
var RepoChoices = []struct{ Label, URL string }{
	{"zenon-network", validator.GoZenonRepoURL},
	{"hypercore-one", "https://github.com/hypercore-one/go-zenon.git"},
	{"go-zenon-v1 (early beta)", validator.GoZenonV1RepoURL},
}

// GoVersionForRepo returns the Go toolchain version to use when building
// repoURL from source. An explicit non-default NOMCTL_GO_VERSION always wins;
// otherwise go-zenon-v1 automatically selects Go 1.26.0.
func GoVersionForRepo(cfg config.Config, repoURL string) string {
	if cfg.GoVersion == config.DefaultGoVersion && validator.KindForRepo(repoURL) == validator.KindGoZenonV1 {
		return config.DefaultV1GoVersion
	}
	return cfg.GoVersion
}

// DefaultBranchForRepo returns the default branch for repoURL when branch is empty.
func DefaultBranchForRepo(cfg config.Config, repoURL string) string {
	if validator.KindForRepo(repoURL) == validator.KindGoZenonV1 && cfg.BranchName == config.DefaultBranchName {
		return validator.GoZenonV1Branch
	}
	return cfg.BranchName
}

// Run performs the full deploy: dependencies, Go, clone+build, service, start.
func Run(cfg config.Config, repoURL, branch string) error {
	if repoURL == "" {
		repoURL = cfg.RepoURL
	}
	if branch == "" {
		branch = DefaultBranchForRepo(cfg, repoURL)
	}
	if targetKind := validator.KindForRepo(repoURL); targetKind != validator.KindUnknown {
		if dataEngine, hasChainData := validator.DetectDataDir(cfg.ZnnDir); validator.UpgradeNeedsResync(dataEngine, targetKind.Engine(), hasChainData) {
			return fmt.Errorf("existing chain data in %s (%s) is incompatible with %s (%s); use 'sudo nomctl upgrade-node' to create a protected restore point before switching and resyncing",
				cfg.ZnnDir, dataEngine, targetKind, targetKind.Engine())
		}
	}
	buildCfg := cfg
	buildCfg.GoVersion = GoVersionForRepo(cfg, repoURL)
	if err := os.MkdirAll(buildCfg.WorkDir, 0o755); err != nil {
		return fmt.Errorf("create work dir: %w", err)
	}
	if err := ui.Step("Installing system dependencies...", InstallDependencies); err != nil {
		return fmt.Errorf("failed to install system dependencies: %w", err)
	}
	if err := ui.Step("Installing Go...", func() error { return InstallGo(buildCfg) }); err != nil {
		return fmt.Errorf("failed to install Go: %w", err)
	}
	if err := CloneAndBuild(buildCfg, repoURL, branch); err != nil {
		return fmt.Errorf("failed to build binary: %w", err)
	}
	if err := ui.Step("Configuring service...", func() error { return CreateService(buildCfg) }); err != nil {
		return fmt.Errorf("failed to configure service: %w", err)
	}
	if err := ui.Step("Starting "+buildCfg.ServiceName+" service...", func() error { return service.Start(buildCfg.ServiceName) }); err != nil {
		return fmt.Errorf("failed to start %s service: %w", buildCfg.ServiceName, err)
	}
	logx.Success(buildCfg.ServiceName + " service started successfully")
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, ui.StyleAccent.Bold(true).Render("# Welcome Home 👽"))
	fmt.Fprintln(os.Stderr)
	return nil
}

// InstallDependencies installs git, make and gcc via apt when missing. The
// bash toolkit could assume git because it had been cloned with it; a
// binary install cannot.
func InstallDependencies() error {
	slog.Info("Installing dependencies...")
	var missing []string
	for _, tool := range []string{"git", "make", "gcc"} {
		if execx.Exists(tool) {
			continue
		}
		slog.Info(fmt.Sprintf("%s could not be found. Installing %s...", tool, tool))
		missing = append(missing, tool)
	}
	if len(missing) == 0 {
		return nil
	}
	if err := execx.Run("apt-get", "update", "-qq"); err != nil {
		return fmt.Errorf("failed to update package lists: %w", err)
	}
	return execx.Run("apt-get", append([]string{"install", "-y"}, missing...)...)
}

// InstallGo downloads the configured Go toolchain into WorkDir/go unless the
// exact version is already present.
func InstallGo(cfg config.Config) error {
	desired := "go" + cfg.GoVersion
	if fsx.Exists(cfg.GoBinary()) {
		current, err := goVersion(cfg.GoBinary())
		if err == nil && current == desired {
			slog.Info(fmt.Sprintf("Go %s already installed – skipping download.", cfg.GoVersion))
			return nil
		}
		slog.Info(fmt.Sprintf("Found Go version %s, expected %s – re-installing.", current, desired))
		if err := fsx.RenameExisting(cfg.GoRoot()); err != nil {
			return err
		}
	}
	url, err := cfg.GoURL()
	if err != nil {
		return err
	}
	slog.Info("Downloading and installing Go...")
	tarball := filepath.Join(cfg.WorkDir, "go.tar.gz")
	if err := fsx.Download(url, tarball, 5*time.Minute); err != nil {
		return fmt.Errorf("failed to download Go from %s: %w", url, err)
	}
	defer func() { _ = os.Remove(tarball) }()
	if err := execx.Run("tar", "-C", cfg.WorkDir, "-xzf", tarball); err != nil {
		return err
	}
	logx.Success("Go installed successfully.")
	return nil
}

// goVersion returns e.g. "go1.23.0" for the given go executable.
func goVersion(goBin string) (string, error) {
	out, err := execx.Output(goBin, "version")
	if err != nil {
		return "", err
	}
	return ParseGoVersion(out), nil
}

// ParseGoVersion extracts the third field of `go version` output.
func ParseGoVersion(out string) string {
	fields := strings.Fields(out)
	if len(fields) < 3 {
		return ""
	}
	return fields[2]
}

// ListBranches returns the remote branches of repoURL with "master" first,
// matching the ordering of the interactive bash menu.
func ListBranches(repoURL string) ([]string, error) {
	out, err := execx.Output("git", "ls-remote", "--heads", repoURL)
	if err != nil {
		return nil, fmt.Errorf("unable to connect to repository: %w", err)
	}
	branches := ParseBranches(out)
	if len(branches) == 0 {
		return nil, fmt.Errorf("no branches found in %s", repoURL)
	}
	return branches, nil
}

// ParseBranches parses `git ls-remote --heads` output, placing master/main first.
func ParseBranches(out string) []string {
	var branches []string
	hasMaster := false
	hasMain := false
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "refs/heads/")
		switch name {
		case "master":
			hasMaster = true
			continue
		case "main":
			hasMain = true
			continue
		}
		branches = append(branches, name)
	}
	sort.Strings(branches)
	if hasMain {
		branches = append([]string{"main"}, branches...)
	}
	if hasMaster {
		branches = append([]string{"master"}, branches...)
	}
	return branches
}

// CloneAndBuild clones repoURL@branch into WorkDir and builds the node with
// the managed Go toolchain while the installed service keeps running. Only
// after a successful build does it stop the node and install the binary.
func CloneAndBuild(cfg config.Config, repoURL, branch string) error {
	slog.Info(fmt.Sprintf("Using repository %s with branch %s", repoURL, branch))

	srcDir := cfg.SourceDir()
	if err := fsx.RenameExisting(srcDir); err != nil {
		return fmt.Errorf("failed to prepare directories: %w", err)
	}
	built, _, err := BuildSource(context.Background(), cfg, repoURL, branch, srcDir)
	if err != nil {
		return err
	}

	if err := ui.Step("Stopping "+cfg.ServiceName+" in case it is running...", func() error {
		return service.StopIfRunning(cfg.ServiceName)
	}); err != nil {
		return err
	}

	if err := ui.Step("Installing "+cfg.BinaryName+" binary...", func() error {
		return fsx.CopyFile(built, cfg.BinaryPath(), 0o755)
	}); err != nil {
		return fmt.Errorf("failed to install %s binary: %w", cfg.BinaryName, err)
	}
	logx.Success("Build completed successfully")
	return nil
}

// UnitFile renders the systemd unit for the node service.
func UnitFile(cfg config.Config) string {
	return fmt.Sprintf(`[Unit]
Description=%[1]s service
After=network.target
[Service]
LimitNOFILE=32768
User=root
Group=root
Type=simple
SuccessExitStatus=SIGKILL 9
ExecStart=:%[2]s --data %[3]s
KillMode=control-group
Restart=on-failure
TimeoutStopSec=30s
TimeoutStartSec=10s
[Install]
WantedBy=multi-user.target
`, cfg.BinaryName, systemdArg(cfg.BinaryPath()), systemdArg(cfg.ZnnDir))
}

// systemdArg quotes an ExecStart argument and escapes unit specifiers. The
// command uses the : prefix to disable environment expansion in all arguments.
// Quoted-string escapes keep path whitespace and control bytes in one value.
func systemdArg(value string) string {
	return strings.ReplaceAll(strconv.Quote(value), "%", "%%")
}

// CreateService writes the node unit when it is missing or differs from
// what nomctl renders (so fixes to the unit reach existing nodes on their
// next deploy), then reloads and enables it.
func CreateService(cfg config.Config) error {
	slog.Info(fmt.Sprintf("Checking if %s is already set up...", cfg.ServiceUnit()))
	want := UnitFile(cfg)
	current, err := os.ReadFile(cfg.ServiceUnitPath())
	changed := false
	switch {
	case err == nil && string(current) == want:
		slog.Info(cfg.ServiceUnit() + " is up to date.")
	case err == nil:
		slog.Info("Updating " + cfg.ServiceUnit() + " to the current unit definition...")
		if err := service.WriteUnit(cfg.ServiceUnitPath(), want); err != nil {
			return err
		}
		changed = true
	default:
		slog.Info("Creating " + cfg.ServiceUnit() + "...")
		if err := service.WriteUnit(cfg.ServiceUnitPath(), want); err != nil {
			return err
		}
	}
	if err := service.DaemonReload(); err != nil {
		return err
	}
	if err := service.Enable(cfg.ServiceUnit()); err != nil {
		return err
	}
	// A changed unit only takes effect on the next (re)start; deploy stops
	// the node before installing, but apply it here too in case it is running.
	if changed && service.IsActive(cfg.ServiceName) {
		slog.Info("Restarting " + cfg.ServiceUnit() + " to apply the updated unit...")
		if err := service.RestartUnit(cfg.ServiceUnit()); err != nil {
			return err
		}
	}
	logx.Success(cfg.ServiceUnit() + " is set up.")
	return nil
}
