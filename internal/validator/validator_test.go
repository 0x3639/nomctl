package validator

import (
	"debug/buildinfo"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

func TestKindForTagAndGoMod(t *testing.T) {
	for tag, want := range map[string]Kind{
		"v1.0.0-rc1":         KindGoZenon,
		"v1.0.0":             KindGoZenon,
		"v2.3.4":             KindGoZenon,
		"v0.0.10":            KindLegacy,
		"v0.0.10-alphanet":   KindLegacy,
		"v0.1.0-rc2":         KindLegacy,
		"1.0.0":              KindUnknown,
		"v1":                 KindUnknown,
		"v1.0":               KindUnknown,
		"nightly":            KindUnknown,
		"v1.0.0-rc1; reboot": KindUnknown,
		"":                   KindUnknown,
	} {
		if got := KindForTag(tag); got != want {
			t.Errorf("KindForTag(%q) = %q, want %q", tag, got, want)
		}
	}

	// zenon-network/go-zenon uses one module path for both nodes; only the
	// storage dependency differs between its master and main branches.
	for name, tc := range map[string]struct {
		mod  string
		want Kind
	}{
		"official v0.0.x":                        {"module github.com/zenon-network/go-zenon\n\ngo 1.20\n\nrequire (\n\tgithub.com/syndtr/goleveldb v1.0.1-0.20210819022825-2ae1ddf74ef7\n)\n", KindLegacy},
		"official":                               {"module github.com/zenon-network/go-zenon\n\ngo 1.26.0\n\ntoolchain go1.26.12\n\nrequire (\n\tgithub.com/cockroachdb/pebble/v2 v2.1.7\n)\n", KindGoZenon},
		"unofficial":                             {"module github.com/alice/my-validator\n\nrequire github.com/cockroachdb/pebble/v2 v2.1.7 // storage\n", KindUnofficial},
		"commented out":                          {"module example.com/x\n// github.com/cockroachdb/pebble/v2 v2.1.7\n", KindUnknown},
		"both engines":                           {"module example.com/x\nrequire (\n github.com/cockroachdb/pebble/v2 v2.1.7\n github.com/syndtr/goleveldb v1.0.0\n)\n", KindUnknown},
		"empty":                                  {"", KindUnknown},
		"other engine only excluded or replaced": {"module github.com/zenon-network/go-zenon\nrequire github.com/cockroachdb/pebble/v2 v2.1.7\nexclude (\n github.com/syndtr/goleveldb v1.0.0\n)\nexclude github.com/syndtr/goleveldb v1.0.1\nreplace (\n github.com/syndtr/goleveldb => ../x\n)\nretract (\n v1.0.0\n)\n", KindGoZenon},
		"several require blocks":                 {"module github.com/zenon-network/go-zenon\nrequire (\n example.com/a v1.0.0\n)\nrequire (\n github.com/syndtr/goleveldb v1.0.0 // indirect\n)\n", KindLegacy},
	} {
		if got := KindForGoMod([]byte(tc.mod)); got != tc.want {
			t.Errorf("%s: KindForGoMod = %q, want %q", name, got, tc.want)
		}
	}
	for kind, engine := range map[Kind]Engine{KindLegacy: EngineLevelDB, KindGoZenon: EnginePebble, KindUnofficial: EnginePebble, KindUnknown: EngineUnknown} {
		if kind.Engine() != engine || kind.IsPebble() != (engine == EnginePebble) {
			t.Errorf("%s: engine %q, IsPebble %v", kind, kind.Engine(), kind.IsPebble())
		}
	}
}

func TestDetectBuildInfoAndVersionOutput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		info       *buildinfo.BuildInfo
		wantKind   Kind
		wantEngine Engine
	}{
		{
			// Released binaries share the v0.0.x module path and name.
			name: "official release",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/zenon-network/go-zenon"},
				Deps: []*debug.Module{{Path: "github.com/cockroachdb/pebble/v2"}},
			},
			wantKind:   KindGoZenon,
			wantEngine: EnginePebble,
		},
		{
			name: "official v0.0.x",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/zenon-network/go-zenon"},
				Deps: []*debug.Module{{Path: "github.com/syndtr/goleveldb"}},
			},
			wantKind:   KindLegacy,
			wantEngine: EngineLevelDB,
		},
		{
			name: "official module with a Go major version suffix",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/zenon-network/go-zenon/v2"},
				Deps: []*debug.Module{{Path: "github.com/cockroachdb/pebble/v2"}},
			},
			wantKind:   KindGoZenon,
			wantEngine: EnginePebble,
		},
		{
			name: "similar module name is not official",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/zenon-network/go-zenon-next"},
				Deps: []*debug.Module{{Path: "github.com/cockroachdb/pebble/v2"}},
			},
			wantKind:   KindUnofficial,
			wantEngine: EnginePebble,
		},
		{
			name:       "module path alone proves nothing",
			info:       &buildinfo.BuildInfo{Main: debug.Module{Path: "github.com/zenon-network/go-zenon"}},
			wantKind:   KindUnknown,
			wantEngine: EngineUnknown,
		},
		{
			name: "fork detected via pebble dep",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/alice/my-validator"},
				Deps: []*debug.Module{{Path: "github.com/cockroachdb/pebble/v2"}},
			},
			wantKind:   KindUnofficial,
			wantEngine: EnginePebble,
		},
		{
			name: "fork detected via goleveldb dep",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/alice/my-legacy-validator"},
				Deps: []*debug.Module{{Path: "github.com/syndtr/goleveldb"}},
			},
			wantKind:   KindLegacy,
			wantEngine: EngineLevelDB,
		},
		{
			name:       "unrelated binary",
			info:       &buildinfo.BuildInfo{Main: debug.Module{Path: "github.com/0x3639/nomctl"}},
			wantKind:   KindUnknown,
			wantEngine: EngineUnknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotKind, gotEngine := detectBuildInfo(tc.info)
			if gotKind != tc.wantKind || gotEngine != tc.wantEngine {
				t.Fatalf("got (%q, %q), want (%q, %q)", gotKind, gotEngine, tc.wantKind, tc.wantEngine)
			}
		})
	}

	if got := DetectVersionOutput("znnd version v1.0.0-rc1 (commit 4afd4209ddbaa46c6305c7c531cc5d06de05cd3e)\n"); got != KindGoZenon {
		t.Fatalf("release output = %q", got)
	}
	if got := DetectVersionOutput("znnd version v0.1.0-rc1 (commit 17e2411f40d2644fdf11a7d2dc4cdd6b5a6e7fc5)\n"); got != KindUnofficial {
		t.Fatalf("unofficial output = %q", got)
	}
	if got := DetectVersionOutput("Version: v0.0.10\nGit-Commit-Hash: abcdef1234\n"); got != KindLegacy {
		t.Fatalf("legacy output = %q", got)
	}
	for kind, want := range map[Kind]string{
		KindGoZenon: "go-zenon", KindLegacy: "go-zenon v0.0.x", KindUnofficial: "unofficial build", KindUnknown: "unknown",
		// Restore points keep whatever an older nomctl recorded.
		"some-older-identifier": "unofficial build",
	} {
		if kind.String() != want {
			t.Errorf("Kind(%q) = %q, want %q", string(kind), kind, want)
		}
	}
	if got := DetectVersionOutput("unrelated text"); got != KindUnknown {
		t.Fatalf("unrelated = %q", got)
	}
}

func TestDetectDataDirAndArchiveEntries(t *testing.T) {
	empty := t.TempDir()
	if eng, has := DetectDataDir(empty); eng != EngineUnknown || has {
		t.Fatalf("empty dir: (%q, %v)", eng, has)
	}

	pebbleDir := t.TempDir()
	for _, rel := range []string{"nom/OPTIONS-000001", "nom/000005.sst", "cache/OPTIONS-000001", "network/libp2p-peerstore/OPTIONS-000001"} {
		p := filepath.Join(pebbleDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if eng, has := DetectDataDir(pebbleDir); eng != EnginePebble || !has {
		t.Fatalf("pebble dir: (%q, %v)", eng, has)
	}

	levelDir := t.TempDir()
	for _, rel := range []string{"nom/CURRENT", "nom/000005.ldb", "consensus/CURRENT"} {
		p := filepath.Join(levelDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if eng, has := DetectDataDir(levelDir); eng != EngineLevelDB || !has {
		t.Fatalf("leveldb dir: (%q, %v)", eng, has)
	}

	// Mixed markers fail closed as EngineUnknown with hasChainData=true.
	mixedDir := t.TempDir()
	for _, rel := range []string{"nom/OPTIONS-000001", "cache/CURRENT"} {
		p := filepath.Join(mixedDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if eng, has := DetectDataDir(mixedDir); eng != EngineUnknown || !has {
		t.Fatalf("mixed dir: (%q, %v)", eng, has)
	}

	// Bootstrap zip layout detection.
	if got := DetectArchiveEntries([]string{"backup/nom.bak/CURRENT", "backup/consensus.bak/000002.ldb"}); got != EngineLevelDB {
		t.Fatalf("bootstrap leveldb = %q", got)
	}
	if got := DetectArchiveEntries([]string{"backup/nom.bak/OPTIONS-000001", "backup/nom.bak/000010.sst"}); got != EnginePebble {
		t.Fatalf("bootstrap pebble = %q", got)
	}
	if got := DetectArchiveEntries([]string{"./nom/state"}); got != EngineUnknown {
		t.Fatalf("synthetic = %q", got)
	}
}

func TestStorageCompatibilityAndResyncPolicy(t *testing.T) {
	if !DataCompatible(EngineLevelDB, EngineLevelDB) || !DataCompatible(EnginePebble, EnginePebble) {
		t.Fatal("matching known engines must be compatible")
	}
	for _, pair := range [][2]Engine{
		{EngineLevelDB, EnginePebble},
		{EnginePebble, EngineLevelDB},
		{EngineUnknown, EngineLevelDB},
		{EngineLevelDB, EngineUnknown},
		{EngineUnknown, EnginePebble},
		{EnginePebble, EngineUnknown},
		{EngineUnknown, EngineUnknown},
	} {
		if DataCompatible(pair[0], pair[1]) {
			t.Fatalf("DataCompatible(%q, %q) = true, want false", pair[0], pair[1])
		}
	}

	// Data-only restore/bootstrap policy.
	if DataOnlyAllowed(EnginePebble, EngineLevelDB) || DataOnlyAllowed(EnginePebble, EngineUnknown) {
		t.Fatal("pebble binary must reject non-pebble data-only restore")
	}
	if !DataOnlyAllowed(EnginePebble, EnginePebble) {
		t.Fatal("pebble binary must accept pebble data")
	}
	if DataOnlyAllowed(EngineLevelDB, EnginePebble) {
		t.Fatal("leveldb binary must reject pebble data")
	}
	if !DataOnlyAllowed(EngineLevelDB, EngineLevelDB) || !DataOnlyAllowed(EngineLevelDB, EngineUnknown) {
		t.Fatal("leveldb binary must accept leveldb and legacy data")
	}

	// Upgrade resync policy.
	if UpgradeNeedsResync(EngineLevelDB, EnginePebble, false) {
		t.Fatal("empty data dir should not require resync")
	}
	if !UpgradeNeedsResync(EngineLevelDB, EnginePebble, true) {
		t.Fatal("leveldb -> pebble must require resync")
	}
	if !UpgradeNeedsResync(EngineUnknown, EnginePebble, true) {
		t.Fatal("unknown data -> pebble must require resync")
	}
	if UpgradeNeedsResync(EnginePebble, EnginePebble, true) {
		t.Fatal("pebble -> pebble must not require resync")
	}
	if !UpgradeNeedsResync(EnginePebble, EngineLevelDB, true) {
		t.Fatal("pebble -> leveldb must require resync")
	}
	if UpgradeNeedsResync(EngineLevelDB, EngineLevelDB, true) {
		t.Fatal("leveldb -> leveldb must not require resync")
	}

	// Upgrade gate.
	if UpgradeAllowed(true, false, true) {
		t.Fatal("engine switch without resync approval must be refused")
	}
	if UpgradeAllowed(false, false, false) || UpgradeAllowed(true, true, false) {
		t.Fatal("upgrade without restore point must be refused")
	}
	if !UpgradeAllowed(false, false, true) || !UpgradeAllowed(true, true, true) {
		t.Fatal("valid upgrades must be permitted")
	}
}

func TestInstallingOverOtherNodesStartsFromGenesis(t *testing.T) {
	engines := []Engine{EngineLevelDB, EnginePebble, EngineUnknown}
	for _, engine := range engines {
		for _, installed := range []Kind{KindLegacy, KindUnofficial, KindUnknown} {
			if !InstallNeedsResync(installed, KindGoZenon, engine, true) {
				t.Errorf("%s with %s data -> go-zenon kept chain data", installed, engine)
			}
			if InstallNeedsResync(installed, KindGoZenon, engine, false) {
				t.Errorf("%s -> go-zenon wants to wipe an empty data directory", installed)
			}
		}
		for _, target := range []Kind{KindLegacy, KindUnofficial, KindUnknown} {
			if !InstallNeedsResync(KindGoZenon, target, engine, true) {
				t.Errorf("go-zenon with %s data -> %s kept chain data", engine, target)
			}
		}
	}
	for _, tc := range []struct {
		installed, target Kind
		engine            Engine
		want              bool
	}{
		{KindGoZenon, KindGoZenon, EnginePebble, false},
		{KindGoZenon, KindGoZenon, EngineLevelDB, true},
		{KindLegacy, KindLegacy, EngineLevelDB, false},
		{KindLegacy, KindLegacy, EnginePebble, true},
		{KindUnofficial, KindUnofficial, EnginePebble, false},
		{KindUnknown, KindLegacy, EngineUnknown, false},
		{KindLegacy, KindUnknown, EngineLevelDB, false},
	} {
		if got := InstallNeedsResync(tc.installed, tc.target, tc.engine, true); got != tc.want {
			t.Errorf("InstallNeedsResync(%s, %s, %s) = %v, want %v", tc.installed, tc.target, tc.engine, got, tc.want)
		}
	}
}

func TestSavedDataStaysWithItsNode(t *testing.T) {
	for _, tc := range []struct {
		installed, saved Kind
		want             bool
	}{
		{KindGoZenon, KindGoZenon, true},
		{KindGoZenon, KindLegacy, false},
		{KindGoZenon, KindUnofficial, false},
		{KindGoZenon, KindUnknown, false},
		{KindGoZenon, "some-older-identifier", false},
		{KindUnofficial, KindGoZenon, false},
		{KindLegacy, KindGoZenon, false},
		{KindLegacy, KindLegacy, true},
		{KindLegacy, KindUnknown, true},
		{KindUnknown, KindGoZenon, true},
	} {
		if got := SavedDataAllowed(tc.installed, tc.saved); got != tc.want {
			t.Errorf("SavedDataAllowed(%s, %q) = %v, want %v", tc.installed, string(tc.saved), got, tc.want)
		}
	}
}

func TestFinalRelease(t *testing.T) {
	for _, tc := range []struct {
		tag        string
		prerelease bool
		want       bool
	}{
		{"v1.0.0", false, true},
		{"v1.2.3", false, true},
		{"v1.0.0", true, false},
		{"v1.0.0-rc1", true, false},
		{"v1.0.0-rc1", false, false},
		{"v0.0.10-alphanet", false, false},
		{"v0.0.11", false, false},
		{"nightly", false, false},
		{"", false, false},
	} {
		if got := FinalRelease(tc.tag, tc.prerelease); got != tc.want {
			t.Errorf("FinalRelease(%q, %v) = %v, want %v", tc.tag, tc.prerelease, got, tc.want)
		}
	}
}
