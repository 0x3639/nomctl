package deploy

import (
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/execx"
	"github.com/0x3639/nomctl/internal/validator"
)

// SourceKind identifies the node that branch of repoURL builds by reading its
// go.mod. zenon-network/go-zenon holds go-zenon and v0.0.x on different branches, so
// the repository URL alone cannot answer this. An unrecognized source returns
// KindUnknown without an error.
func SourceKind(ctx context.Context, repoURL, branch string) (validator.Kind, error) {
	dir, err := os.MkdirTemp("", "nomctl-source-")
	if err != nil {
		return validator.KindUnknown, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	clone := filepath.Join(dir, "source")
	if err := execx.New("git", "clone", "--quiet", "--depth", "1", "--no-checkout", "--single-branch", "--branch", branch, "--", repoURL, clone).Context(ctx).Run(); err != nil {
		return validator.KindUnknown, fmt.Errorf("read branch %s of %s: %w", branch, repoURL, err)
	}
	goMod, err := execx.New("git", "-C", clone, "show", "HEAD:go.mod").Context(ctx).Output()
	if err != nil {
		slog.Debug("source has no readable go.mod", "repo", repoURL, "branch", branch, "err", err)
		return validator.KindUnknown, nil
	}
	return validator.KindForGoMod([]byte(goMod)), nil
}

func goModKind(srcDir string) validator.Kind {
	data, err := os.ReadFile(filepath.Join(srcDir, "go.mod"))
	if err != nil {
		return validator.KindUnknown
	}
	return validator.KindForGoMod(data)
}

// BuildSource clones and builds without installing or touching the service.
// srcDir must be absent or empty. It returns the binary and exact source commit.
func BuildSource(ctx context.Context, cfg config.Config, repoURL, branch, srcDir string) (string, string, error) {
	slog.Info(fmt.Sprintf("Cloning branch %s from %s...", branch, repoURL))
	if err := execx.New("git", "clone", "--branch", branch, "--single-branch", "--", repoURL, srcDir).Context(ctx).Run(); err != nil {
		return "", "", fmt.Errorf("clone source: %w", err)
	}
	commit, err := execx.New("git", "-C", srcDir, "rev-parse", "HEAD").Context(ctx).Output()
	if err != nil {
		return "", "", fmt.Errorf("identify source commit: %w", err)
	}
	if _, err := hex.DecodeString(commit); err != nil || (len(commit) != 40 && len(commit) != 64) {
		return "", "", fmt.Errorf("invalid source commit %q", commit)
	}
	if cfg.BinaryName == "" || filepath.Base(cfg.BinaryName) != cfg.BinaryName || strings.HasPrefix(cfg.BinaryName, ".") {
		return "", "", fmt.Errorf("invalid node binary name %q", cfg.BinaryName)
	}
	built := filepath.Join(srcDir, "build", cfg.BinaryName)
	slog.Info(fmt.Sprintf("Building %s from commit %s...", cfg.BinaryName, commit))
	buildArgs := []string{"build", "-o", built, "./cmd/" + cfg.BinaryName}
	buildEnv := []string{"GO111MODULE=on", "GOWORK=off"}
	if goModKind(srcDir).IsPebble() {
		// The Pebble node is pure Go and embeds version/commit via ldflags.
		buildEnv = append(buildEnv, "CGO_ENABLED=0")
		buildArgs = []string{
			"build", "-trimpath",
			"-ldflags", fmt.Sprintf("-s -w -X main.Version=source-%s -X main.Commit=%s", branch, commit),
			"-o", built, "./cmd/" + cfg.BinaryName,
		}
	}
	if err := execx.New(cfg.GoBinary(), buildArgs...).
		Context(ctx).Dir(srcDir).Env(buildEnv...).Run(); err != nil {
		return "", "", fmt.Errorf("build %s: %w", cfg.BinaryName, err)
	}
	st, err := os.Lstat(built)
	if err != nil {
		return "", "", fmt.Errorf("read built binary: %w", err)
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		return "", "", fmt.Errorf("build did not produce a regular, nonempty node binary")
	}
	return built, commit, nil
}
