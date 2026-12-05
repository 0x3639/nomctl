package backup

import (
	"context"
	"debug/buildinfo"
	"strings"
	"time"

	"github.com/0x3639/nomctl/internal/execx"
	"github.com/0x3639/nomctl/internal/validator"
)

// BinaryInfo reads version/build identity from a selected local executable.
func BinaryInfo(path string) (version, commit string) { return savedBinaryInfo(path) }

// BinaryIdentity reads version, commit, validator kind and storage engine from
// a local executable. Build metadata is read without executing the binary so
// detection works even on noexec filesystems; `version` output supplies
// ldflags-injected metadata (such as go-zenon-v1's -buildvcs=false releases).
func BinaryIdentity(path string) (version, commit string, kind validator.Kind, engine validator.Engine) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := execx.New(path, "version").Context(ctx).OutputLimited(16 << 10)
	if err == nil {
		version, commit = parseBinaryInfo(output)
	}
	kind, engine = validator.DetectBinaryWithVersion(path, output)
	// Go build metadata can retain a source revision when the command is
	// unavailable (including a noexec backup filesystem).
	if info, err := buildinfo.ReadFile(path); err == nil {
		if version == "" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			version = info.Main.Version
		}
		for _, setting := range info.Settings {
			if commit == "" && setting.Key == "vcs.revision" {
				commit = setting.Value
			}
		}
	}
	return version, commit, kind, engine
}

// savedBinaryInfo reads identity from the exact saved znnd, never from a live
// RPC endpoint that may refer to another node. Failure is informational only.
func savedBinaryInfo(path string) (version, commit string) {
	version, commit, _, _ = BinaryIdentity(path)
	return version, commit
}

func validIdentityToken(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	return strings.IndexFunc(value, func(r rune) bool { return r < 32 || r > 126 }) < 0
}

func parseBinaryInfo(output string) (version, commit string) {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		// go-zenon-v1 format: "znnd version v0.1.0-rc1 (commit 17e2411...)"
		if strings.HasPrefix(strings.ToLower(trimmed), "znnd version ") {
			rest := strings.TrimSpace(trimmed[len("znnd version "):])
			if v, after, ok := strings.Cut(rest, " (commit "); ok && strings.HasSuffix(after, ")") {
				v = strings.TrimSpace(v)
				c := strings.TrimSpace(strings.TrimSuffix(after, ")"))
				if validIdentityToken(v) && !strings.ContainsAny(v, " \t") {
					version = v
				}
				if validIdentityToken(c) && !strings.ContainsAny(c, " \t") {
					commit = c
				}
				continue
			}
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		// Version metadata is shown in terminal prompts. Accept a bounded,
		// printable identifier rather than arbitrary command output.
		if !validIdentityToken(value) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "version":
			version = value
		case "commit hash", "git-commit-hash":
			commit = value
		}
	}
	return version, commit
}
