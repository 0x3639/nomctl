package validator

import (
	"debug/buildinfo"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"
)

func TestParseKindAndRepo(t *testing.T) {
	if got, err := ParseKind("go-zenon"); err != nil || got != KindGoZenon || got.Engine() != EngineLevelDB || got.IsBeta() {
		t.Fatalf("go-zenon: %v %v", got, err)
	}
	if got, err := ParseKind("GO-ZENON-V1"); err != nil || got != KindGoZenonV1 || got.Engine() != EnginePebble || !got.IsBeta() {
		t.Fatalf("go-zenon-v1: %v %v", got, err)
	}
	if _, err := ParseKind("unknown"); err == nil {
		t.Fatal("invalid kind accepted")
	}
	cases := map[string]Kind{
		"https://github.com/0x3639/go-zenon-v1.git":     KindGoZenonV1,
		"https://github.com/0x3639/go-zenon-v1/":        KindGoZenonV1,
		"0x3639/go-zenon-v1":                            KindGoZenonV1,
		"https://github.com/zenon-network/go-zenon.git": KindGoZenon,
		"https://github.com/hypercore-one/go-zenon.git": KindGoZenon,
		"zenon-network/go-zenon-releases":               KindGoZenon,
		"https://github.com/example/other-project.git":  KindUnknown,
		"": KindUnknown,
	}
	for repo, want := range cases {
		if got := KindForRepo(repo); got != want {
			t.Errorf("KindForRepo(%q) = %q, want %q", repo, got, want)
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
			name:       "go-zenon-v1 main module",
			info:       &buildinfo.BuildInfo{Main: debug.Module{Path: "github.com/0x3639/go-zenon-v1"}},
			wantKind:   KindGoZenonV1,
			wantEngine: EnginePebble,
		},
		{
			name:       "go-zenon main module",
			info:       &buildinfo.BuildInfo{Main: debug.Module{Path: "github.com/zenon-network/go-zenon"}},
			wantKind:   KindGoZenon,
			wantEngine: EngineLevelDB,
		},
		{
			name: "fork detected via pebble dep",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/alice/my-validator"},
				Deps: []*debug.Module{{Path: "github.com/cockroachdb/pebble/v2"}},
			},
			wantKind:   KindGoZenonV1,
			wantEngine: EnginePebble,
		},
		{
			name: "fork detected via goleveldb dep",
			info: &buildinfo.BuildInfo{
				Main: debug.Module{Path: "github.com/alice/my-legacy-validator"},
				Deps: []*debug.Module{{Path: "github.com/syndtr/goleveldb"}},
			},
			wantKind:   KindGoZenon,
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

	if got := DetectVersionOutput("znnd version v0.1.0-rc1 (commit 17e2411f40d2644fdf11a7d2dc4cdd6b5a6e7fc5)\n"); got != KindGoZenonV1 {
		t.Fatalf("v1 output = %q", got)
	}
	if got := DetectVersionOutput("Version: v0.0.10\nGit-Commit-Hash: abcdef1234\n"); got != KindGoZenon {
		t.Fatalf("legacy output = %q", got)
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
