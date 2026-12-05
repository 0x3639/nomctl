// Package validator identifies Zenon node implementations (go-zenon vs
// go-zenon-v1), detects their on-disk storage engines (goleveldb vs Pebble v2),
// and enforces storage-compatibility and resync-approval rules before
// destructive operations touch live chain data.
package validator

import (
	"debug/buildinfo"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Kind identifies a Zenon node implementation.
type Kind string

const (
	KindUnknown   Kind = ""
	KindGoZenon   Kind = "go-zenon"
	KindGoZenonV1 Kind = "go-zenon-v1"
)

// Engine identifies the on-disk chain database format.
type Engine string

const (
	EngineUnknown Engine = ""
	EngineLevelDB Engine = "goleveldb"
	EnginePebble  Engine = "pebble"
)

// Canonical upstream coordinates for both implementations.
const (
	GoZenonRepoURL     = "https://github.com/zenon-network/go-zenon.git"
	GoZenonBranch      = "master"
	GoZenonReleaseRepo = "zenon-network/go-zenon-releases"
	GoZenonGoVersion   = "1.23.0"

	GoZenonV1RepoURL     = "https://github.com/0x3639/go-zenon-v1.git"
	GoZenonV1Branch      = "main"
	GoZenonV1ReleaseRepo = "0x3639/go-zenon-v1"
	GoZenonV1GoVersion   = "1.26.0"
)

// Engine returns the storage engine used by k.
func (k Kind) Engine() Engine {
	switch k {
	case KindGoZenon:
		return EngineLevelDB
	case KindGoZenonV1:
		return EnginePebble
	default:
		return EngineUnknown
	}
}

// IsBeta reports whether k is currently an early beta implementation.
func (k Kind) IsBeta() bool { return k == KindGoZenonV1 }

// String returns a human-readable identifier for k.
func (k Kind) String() string {
	if k == "" {
		return "unknown"
	}
	return string(k)
}

// String returns a human-readable identifier for e.
func (e Engine) String() string {
	if e == "" {
		return "unknown"
	}
	return string(e)
}

// ParseKind parses a user-supplied validator name.
func ParseKind(s string) (Kind, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "go-zenon":
		return KindGoZenon, nil
	case "go-zenon-v1":
		return KindGoZenonV1, nil
	default:
		return KindUnknown, fmt.Errorf("unknown validator %q (choose go-zenon or go-zenon-v1)", s)
	}
}

// KindForRepo infers the validator implementation from a repository URL or
// owner/repo slug.
func KindForRepo(repo string) Kind {
	s := strings.TrimSpace(strings.ToLower(repo))
	s = strings.TrimSuffix(strings.TrimRight(s, "/"), ".git")
	if s == "" {
		return KindUnknown
	}
	base := path.Base(s)
	switch base {
	case "go-zenon-v1":
		return KindGoZenonV1
	case "go-zenon", "go-zenon-releases":
		return KindGoZenon
	default:
		if strings.Contains(s, "go-zenon-v1") {
			return KindGoZenonV1
		}
		if strings.Contains(s, "go-zenon") {
			return KindGoZenon
		}
		return KindUnknown
	}
}

// DetectBinary inspects a compiled Go executable's embedded build metadata
// without executing it (safe on noexec filesystems). It checks the main module
// path first and then storage dependencies to handle forks as well.
func DetectBinary(binaryPath string) (Kind, Engine) {
	if strings.TrimSpace(binaryPath) == "" {
		return KindUnknown, EngineUnknown
	}
	info, err := buildinfo.ReadFile(binaryPath)
	if err != nil {
		return KindUnknown, EngineUnknown
	}
	return detectBuildInfo(info)
}

func detectBuildInfo(info *buildinfo.BuildInfo) (Kind, Engine) {
	if info == nil {
		return KindUnknown, EngineUnknown
	}
	mainPath := strings.ToLower(strings.TrimSpace(info.Main.Path))
	switch {
	case mainPath == "github.com/0x3639/go-zenon-v1" || strings.HasSuffix(mainPath, "/go-zenon-v1"):
		return KindGoZenonV1, EnginePebble
	case strings.HasSuffix(mainPath, "/go-zenon"):
		return KindGoZenon, EngineLevelDB
	}
	hasPebble, hasLevelDB := false, false
	for _, dep := range info.Deps {
		if dep == nil {
			continue
		}
		p := strings.ToLower(dep.Path)
		if p == "github.com/cockroachdb/pebble/v2" || p == "github.com/cockroachdb/pebble" {
			hasPebble = true
		}
		if p == "github.com/syndtr/goleveldb" {
			hasLevelDB = true
		}
	}
	if hasPebble && !hasLevelDB {
		return KindGoZenonV1, EnginePebble
	}
	if hasLevelDB && !hasPebble {
		return KindGoZenon, EngineLevelDB
	}
	return KindUnknown, EngineUnknown
}

// DetectVersionOutput classifies `znnd version` stdout when buildinfo is
// unavailable (for example, test scripts or stripped non-Go wrappers).
func DetectVersionOutput(output string) Kind {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "znnd version ") && strings.Contains(lower, "(commit ") {
			return KindGoZenonV1
		}
		if strings.HasPrefix(lower, "git-commit-hash:") || strings.HasPrefix(lower, "commit hash:") {
			return KindGoZenon
		}
	}
	return KindUnknown
}

// DetectBinaryWithVersion combines buildinfo inspection with a fallback to
// `znnd version` output.
func DetectBinaryWithVersion(binaryPath, versionOutput string) (Kind, Engine) {
	kind, engine := DetectBinary(binaryPath)
	if kind != KindUnknown {
		return kind, engine
	}
	if kind = DetectVersionOutput(versionOutput); kind != KindUnknown {
		return kind, kind.Engine()
	}
	return KindUnknown, EngineUnknown
}

// chainDirs are the chain storage directories inspected on disk.
var chainDirs = []string{"nom", "cache", "consensus", "network"}

// DetectDataDir inspects znnDir's chain storage directories to determine the
// on-disk database format and whether any chain data is present. Mixed or
// unrecognized layouts return EngineUnknown with hasChainData=true so callers
// fail closed rather than assuming compatibility.
func DetectDataDir(znnDir string) (engine Engine, hasChainData bool) {
	if strings.TrimSpace(znnDir) == "" {
		return EngineUnknown, false
	}
	var names []string
	for _, dir := range chainDirs {
		full := filepath.Join(znnDir, dir)
		entries, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		for _, e := range entries {
			hasChainData = true
			names = append(names, dir+"/"+e.Name())
			if e.IsDir() {
				// Inspect one level deeper (e.g. network/libp2p-peerstore or nested DBs).
				subEntries, err := os.ReadDir(filepath.Join(full, e.Name()))
				if err == nil {
					for _, sub := range subEntries {
						names = append(names, dir+"/"+e.Name()+"/"+sub.Name())
					}
				}
			}
		}
	}
	if !hasChainData {
		return EngineUnknown, false
	}
	return DetectArchiveEntries(names), true
}

// DetectArchiveEntries classifies a tar or zip entry list as Pebble v2 or
// goleveldb. Both standard backups (nom/...) and bootstrap zips
// (backup/nom.bak/...) are recognized. Conflicting markers return EngineUnknown.
func DetectArchiveEntries(names []string) Engine {
	hasPebble, hasLevelDB := false, false
	for _, raw := range names {
		clean := strings.TrimPrefix(strings.ReplaceAll(raw, "\\", "/"), "./")
		clean = strings.Trim(clean, "/")
		if clean == "" {
			continue
		}
		parts := strings.Split(clean, "/")
		for _, part := range parts {
			if part == "libp2p-peerstore" {
				hasPebble = true
			}
		}
		base := parts[len(parts)-1]
		switch {
		case strings.HasPrefix(base, "OPTIONS-"), strings.HasSuffix(base, ".sst"), base == "FORMAT-VERSION":
			hasPebble = true
		case base == "CURRENT", strings.HasSuffix(base, ".ldb"):
			hasLevelDB = true
		}
	}
	if hasPebble && !hasLevelDB {
		return EnginePebble
	}
	if hasLevelDB && !hasPebble {
		return EngineLevelDB
	}
	return EngineUnknown
}

// DataCompatible reports whether binaryEngine and dataEngine are both known
// and identical. Modeled directly in LAWS.bend / test/bend/model.bend.
func DataCompatible(binaryEngine, dataEngine Engine) bool {
	return (binaryEngine == EngineLevelDB && dataEngine == EngineLevelDB) ||
		(binaryEngine == EnginePebble && dataEngine == EnginePebble)
}

// DataOnlyAllowed reports whether a data-only restore or bootstrap archive
// with dataEngine may be applied to an installed node with binaryEngine.
//
// Rules (mirrored in test/bend/model.bend):
//   - Pebble binary (go-zenon-v1): requires confirmed Pebble data; LevelDB and
//     unrecognized data are rejected.
//   - LevelDB binary (go-zenon): rejects Pebble data; accepts LevelDB and
//     legacy archives without engine markers.
//   - Unknown binary (uninstalled or non-standard executable): allows any data
//     since no binary engine conflict is established.
func DataOnlyAllowed(binaryEngine, dataEngine Engine) bool {
	switch binaryEngine {
	case EnginePebble:
		return dataEngine == EnginePebble
	case EngineLevelDB:
		return dataEngine != EnginePebble
	default:
		return true
	}
}

// UpgradeNeedsResync reports whether replacing the node binary with one using
// targetEngine requires wiping existing chain data and resyncing from genesis.
//
// Rules (mirrored in test/bend/model.bend):
//   - No existing chain data: never needs a wipe.
//   - Matching known engine (goleveldb->goleveldb, pebble->pebble): no resync.
//   - Targeting Pebble with non-Pebble data (LevelDB or unknown): resync required.
//   - Targeting LevelDB with Pebble data: resync required.
//   - Targeting LevelDB with unknown legacy data, or unknown target: no forced wipe.
func UpgradeNeedsResync(currentEngine, targetEngine Engine, hasChainData bool) bool {
	if !hasChainData {
		return false
	}
	if DataCompatible(currentEngine, targetEngine) {
		return false
	}
	switch targetEngine {
	case EnginePebble:
		return currentEngine != EnginePebble
	case EngineLevelDB:
		return currentEngine == EnginePebble
	default:
		return false
	}
}

// UpgradeAllowed enforces that every node upgrade has a prepared restore point,
// and that any engine-incompatible upgrade has explicit resync approval before
// touching live chain data. Modeled directly in LAWS.bend / test/bend/model.bend.
func UpgradeAllowed(needsResync, resyncApproved, restorePointReady bool) bool {
	return restorePointReady && (!needsResync || resyncApproved)
}
