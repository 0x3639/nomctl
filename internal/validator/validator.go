// Package validator identifies Zenon node implementations (go-zenon, the legacy
// v0.0.x node, and unofficial builds), detects their on-disk storage engines
// (goleveldb vs Pebble v2), and enforces storage-compatibility and
// resync-approval rules before destructive operations touch live chain data.
//
// zenon-network/go-zenon publishes both go-zenon and the legacy v0.0.x node
// under the same repository name and Go module path, so classification relies on
// the storage engine a node is built with.
package validator

import (
	"debug/buildinfo"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Kind identifies a Zenon node implementation. Values are recorded in restore
// points and reports, so KindLegacy keeps the value older nomctl versions wrote.
type Kind string

const (
	KindUnknown Kind = ""
	// KindLegacy is the original goleveldb node (v0.0.x).
	KindLegacy Kind = "go-zenon"
	// KindGoZenon is the official Pebble v2 node, v1.0.0-rc1 and later. Forks
	// that keep the official module path cannot be told apart from it once
	// built, so they count as go-zenon and share its chain data.
	KindGoZenon Kind = "go-zenon-pebble"
	// KindUnofficial is a Pebble v2 node built from any other Go module. Its
	// chain data is never assumed to be usable by go-zenon.
	KindUnofficial Kind = "unofficial-pebble"
)

// Engine identifies the on-disk chain database format.
type Engine string

const (
	EngineUnknown Engine = ""
	EngineLevelDB Engine = "goleveldb"
	EnginePebble  Engine = "pebble"
)

// Canonical upstream coordinates. The source repository holds both nodes:
// GoZenonBranch builds go-zenon and LegacyBranch builds v0.0.x.
const (
	GoZenonRepoURL    = "https://github.com/zenon-network/go-zenon.git"
	LegacyBranch      = "master"
	SignedReleaseRepo = "zenon-network/go-zenon-releases"

	GoZenonBranch      = "main"
	GoZenonReleaseRepo = "zenon-network/go-zenon"
)

const (
	goZenonModule = "github.com/zenon-network/go-zenon"
	pebbleModule  = "github.com/cockroachdb/pebble"
	leveldbModule = "github.com/syndtr/goleveldb"
)

// Engine returns the storage engine used by k.
func (k Kind) Engine() Engine {
	switch k {
	case KindLegacy:
		return EngineLevelDB
	case KindGoZenon, KindUnofficial:
		return EnginePebble
	default:
		return EngineUnknown
	}
}

// IsPebble reports whether k is any Pebble-based node, official or not.
func (k Kind) IsPebble() bool { return k.Engine() == EnginePebble }

// String returns a human-readable identifier for k. Restore points can record a
// value from an older nomctl version; those builds were never official.
func (k Kind) String() string {
	switch k {
	case KindUnknown:
		return "unknown"
	case KindLegacy:
		return "go-zenon v0.0.x"
	case KindGoZenon:
		return "go-zenon"
	default:
		return "unofficial build"
	}
}

// String returns a human-readable identifier for e.
func (e Engine) String() string {
	if e == "" {
		return "unknown"
	}
	return string(e)
}

var reGoZenonMajor = regexp.MustCompile(`^` + regexp.QuoteMeta(goZenonModule) + `/v\d{1,9}$`)

var reReleaseTag = regexp.MustCompile(`^v(\d{1,9})\.\d{1,9}\.\d{1,9}(?:[-+][0-9A-Za-z.+-]+)?$`)

// KindForTag classifies a zenon-network/go-zenon release tag. That repository
// also publishes v0.0.x releases, so the major version selects the node.
func KindForTag(tag string) Kind {
	m := reReleaseTag.FindStringSubmatch(strings.TrimSpace(tag))
	if m == nil {
		return KindUnknown
	}
	if major, err := strconv.Atoi(m[1]); err != nil {
		return KindUnknown
	} else if major >= 1 {
		return KindGoZenon
	}
	return KindLegacy
}

// IsCurrentTag reports whether tag is a go-zenon release rather than v0.0.x.
func IsCurrentTag(tag string) bool { return KindForTag(tag) == KindGoZenon }

// FinalRelease reports whether a published go-zenon release is finished. Both
// GitHub's prerelease flag and a suffix such as -rc1 rule it out, so forgetting
// one of them never promotes a release candidate. Mirrored in
// test/bend/model.bend.
func FinalRelease(tag string, prerelease bool) bool {
	return IsCurrentTag(tag) && !prerelease && !strings.Contains(tag, "-")
}

// DeploysRelease reports whether a deploy without --release installs the final
// go-zenon release instead of building from source. A chosen source always wins,
// and an installed node is never switched this way. Mirrored in
// test/bend/model.bend.
func DeploysRelease(sourceChosen, nodeInstalled, finalRelease bool) bool {
	return finalRelease && !sourceChosen && !nodeInstalled
}

// KindForGoMod classifies a source tree from its go.mod. go-zenon and v0.0.x
// share a repository name and module path, so the storage dependency decides.
func KindForGoMod(data []byte) Kind {
	var module, block string
	var deps []string
	for _, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// Only require entries are dependencies: exclude, replace and retract
		// blocks can name the other storage engine.
		directive := block
		switch {
		case fields[0] == ")":
			block = ""
			continue
		case block == "" && len(fields) == 2 && fields[1] == "(":
			block = fields[0]
			continue
		case block == "":
			directive, fields = fields[0], fields[1:]
		}
		switch {
		case directive == "module" && len(fields) == 1:
			module = strings.Trim(fields[0], `"`)
		case directive == "require" && len(fields) == 2:
			deps = append(deps, strings.Trim(fields[0], `"`))
		}
	}
	kind, _ := classify(module, deps)
	return kind
}

// classify identifies a node by its storage dependency. The module path is used
// only to separate official Pebble nodes from unofficial ones.
func classify(module string, deps []string) (Kind, Engine) {
	hasPebble, hasLevelDB := false, false
	for _, dep := range deps {
		dep = strings.ToLower(dep)
		if dep == pebbleModule || strings.HasPrefix(dep, pebbleModule+"/v") {
			hasPebble = true
		}
		if dep == leveldbModule {
			hasLevelDB = true
		}
	}
	switch {
	case hasPebble && !hasLevelDB:
		if !isGoZenonModule(module) {
			return KindUnofficial, EnginePebble
		}
		return KindGoZenon, EnginePebble
	case hasLevelDB && !hasPebble:
		return KindLegacy, EngineLevelDB
	default:
		return KindUnknown, EngineUnknown
	}
}

// isGoZenonModule accepts the official module path, with or without a Go major
// version suffix. Module paths are compared exactly: a prefix match would accept
// other repositories.
func isGoZenonModule(module string) bool {
	module = strings.TrimSpace(module)
	return module == goZenonModule || reGoZenonMajor.MatchString(module)
}

// DetectBinary inspects a compiled Go executable's embedded build metadata
// without executing it (safe on noexec filesystems). The linked storage engine
// identifies the node, so forks are classified as well.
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
	deps := make([]string, 0, len(info.Deps))
	for _, dep := range info.Deps {
		if dep != nil {
			deps = append(deps, dep.Path)
		}
	}
	return classify(info.Main.Path, deps)
}

// DetectVersionOutput classifies `znnd version` stdout when buildinfo is
// unavailable (for example, test scripts or stripped non-Go wrappers).
func DetectVersionOutput(output string) Kind {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if version, _, ok := strings.Cut(strings.TrimPrefix(lower, "znnd version "), " (commit "); ok && strings.HasPrefix(lower, "znnd version ") {
			if IsCurrentTag(version) {
				return KindGoZenon
			}
			// Not an official release version: treat it as unofficial so its
			// chain data is never carried into go-zenon.
			return KindUnofficial
		}
		if strings.HasPrefix(lower, "git-commit-hash:") || strings.HasPrefix(lower, "commit hash:") {
			return KindLegacy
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
//   - Pebble binary (go-zenon): requires confirmed Pebble data; LevelDB and
//     unrecognized data are rejected.
//   - LevelDB binary (v0.0.x): rejects Pebble data; accepts LevelDB and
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

// SavedDataAllowed reports whether the installed node may open chain data saved
// by another node without that node's binary. Sharing a storage engine is not
// enough: go-zenon data is only for go-zenon. An unidentified installed node
// establishes no conflict, as in DataOnlyAllowed. Mirrored in
// test/bend/model.bend.
func SavedDataAllowed(installed, saved Kind) bool {
	return installed == KindUnknown || (installed == KindGoZenon) == (saved == KindGoZenon)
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

// InstallNeedsResync reports whether installing target over installed requires
// wiping existing chain data and resyncing from genesis. It adds one rule to
// UpgradeNeedsResync: go-zenon never shares chain data with another node, even
// one using the same storage engine. Installing go-zenon over anything else
// (v0.0.x, an unofficial build, or leftover data with no identified node) and
// leaving go-zenon for anything else, including a node that cannot be
// identified, both start from genesis. Upgrades between go-zenon releases,
// including from a release candidate to the final version, keep chain data.
//
// Replacing any other node with an unidentified one imposes no wipe. Mirrored in
// test/bend/model.bend.
func InstallNeedsResync(installed, target Kind, currentEngine Engine, hasChainData bool) bool {
	if !hasChainData || (target == KindUnknown && installed != KindGoZenon) {
		return false
	}
	if (installed == KindGoZenon) != (target == KindGoZenon) {
		return true
	}
	return UpgradeNeedsResync(currentEngine, target.Engine(), hasChainData)
}

// UpgradeAllowed enforces that every node upgrade has a prepared restore point,
// and that any upgrade needing a resync has explicit approval before
// touching live chain data. Modeled directly in LAWS.bend / test/bend/model.bend.
func UpgradeAllowed(needsResync, resyncApproved, restorePointReady bool) bool {
	return restorePointReady && (!needsResync || resyncApproved)
}
