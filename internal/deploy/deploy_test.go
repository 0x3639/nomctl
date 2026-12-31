package deploy

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/validator"
)

func TestParseBranches(t *testing.T) {
	out := "abc\trefs/heads/zeta\ndef\trefs/heads/master\nghi\trefs/heads/alpha\n\n"
	got := ParseBranches(out)
	want := []string{"master", "alpha", "zeta"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseBranches = %v, want %v", got, want)
	}
	if got := ParseBranches(""); len(got) != 0 {
		t.Errorf("empty input should yield no branches, got %v", got)
	}
}

func TestParseGoVersion(t *testing.T) {
	if v := ParseGoVersion("go version go1.23.0 linux/amd64"); v != "go1.23.0" {
		t.Errorf("got %q", v)
	}
	if v := ParseGoVersion("garbage"); v != "" {
		t.Errorf("got %q", v)
	}
}

func TestUnitFile(t *testing.T) {
	cfg := config.Default()
	unit := UnitFile(cfg)
	for _, want := range []string{
		"Description=znnd service",
		`ExecStart=:"/usr/local/bin/znnd" --data "/root/.znn"`,
		"KillMode=control-group",
		"LimitNOFILE=32768",
		"SuccessExitStatus=SIGKILL 9",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "pkill") {
		t.Error("the unit must not kill every znnd on the host")
	}
}

func TestUnitFileQuotesConfiguredPaths(t *testing.T) {
	cfg := config.Default()
	cfg.InstallDir = `/opt/node binary/%i/$NODE`
	cfg.ZnnDir = "/srv/node data/\"quoted\"/back\\slash/%n/$DATA\nnext"
	want := `ExecStart=:"/opt/node binary/%%i/$NODE/znnd" --data "/srv/node data/\"quoted\"/back\\slash/%%n/$DATA\nnext"`
	var got string
	for _, line := range strings.Split(UnitFile(cfg), "\n") {
		if strings.HasPrefix(line, "ExecStart=:") {
			got = line
		}
	}
	if got != want {
		t.Errorf("ExecStart = %q; want %q", got, want)
	}
}

func TestCloneAndBuildKeepsServiceRunningUntilBuildSucceeds(t *testing.T) {
	for _, phase := range []string{"clone", "build", "stop", "success"} {
		t.Run(phase, func(t *testing.T) {
			cfg := config.Default()
			root := t.TempDir()
			cfg.WorkDir = filepath.Join(root, "work")
			cfg.InstallDir = filepath.Join(root, "bin")
			toolsDir := filepath.Join(root, "tools")
			for _, dir := range []string{cfg.WorkDir, cfg.InstallDir, toolsDir, filepath.Dir(cfg.GoBinary())} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(cfg.BinaryPath(), []byte("original"), 0o755); err != nil {
				t.Fatal(err)
			}
			calls := filepath.Join(root, "calls")
			t.Setenv("CALLS", calls)
			t.Setenv("FAIL_PHASE", phase)
			t.Setenv("STOPPED", filepath.Join(root, "stopped"))
			scripts := map[string]string{
				filepath.Join(toolsDir, "git"): `#!/bin/sh
if [ "$1" = -C ]; then
  printf '1111111111111111111111111111111111111111\n'
  exit 0
fi
printf 'clone\n' >> "$CALLS"
if [ "$FAIL_PHASE" = clone ]; then exit 1; fi
mkdir -p "$7/build"
`,
				cfg.GoBinary(): `#!/bin/sh
printf 'build\n' >> "$CALLS"
if [ "$FAIL_PHASE" = build ]; then exit 1; fi
printf 'replacement' > "$3"
`,
				filepath.Join(toolsDir, "systemctl"): `#!/bin/sh
case "$1" in
  show)
    printf 'LoadState=loaded\n'
    if [ -f "$STOPPED" ]; then printf 'ActiveState=inactive\n'; else printf 'ActiveState=active\n'; fi
    ;;
  stop)
    printf 'stop\n' >> "$CALLS"
    if [ "$FAIL_PHASE" = stop ]; then exit 1; fi
    : > "$STOPPED"
    ;;
  *) exit 1 ;;
esac
`,
			}
			for path, body := range scripts {
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", toolsDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			err := CloneAndBuild(cfg, "https://example.invalid/node.git", "main")
			if (err != nil) != (phase != "success") {
				t.Fatalf("phase %s: %v", phase, err)
			}
			got, readErr := os.ReadFile(cfg.BinaryPath())
			if readErr != nil {
				t.Fatal(readErr)
			}
			wantBinary := "original"
			if phase == "success" {
				wantBinary = "replacement"
			}
			if string(got) != wantBinary {
				t.Errorf("installed binary = %q; want %q", got, wantBinary)
			}
			gotCalls, readErr := os.ReadFile(calls)
			if readErr != nil {
				t.Fatal(readErr)
			}
			wantCalls := "clone\n"
			if phase != "clone" {
				wantCalls += "build\n"
			}
			if phase == "stop" || phase == "success" {
				wantCalls += "stop\n"
			}
			if string(gotCalls) != wantCalls {
				t.Errorf("calls = %q; want %q", gotCalls, wantCalls)
			}
		})
	}
}

func TestSourceDefaultsAndEngineGuard(t *testing.T) {
	cfg := config.Default()
	if got := GoVersionForKind(cfg, validator.KindGoZenon); got != config.DefaultPebbleGoVersion {
		t.Fatalf("GoVersionForKind(go-zenon) = %q, want %q", got, config.DefaultPebbleGoVersion)
	}
	if got := GoVersionForKind(cfg, validator.KindLegacy); got != config.DefaultGoVersion {
		t.Fatalf("GoVersionForKind(v0.0.x) = %q, want %q", got, config.DefaultGoVersion)
	}
	custom := cfg
	custom.GoVersion = "1.26.2"
	if got := GoVersionForKind(custom, validator.KindGoZenon); got != "1.26.2" {
		t.Fatalf("explicit GoVersion overridden: %q", got)
	}
	branches := ParseBranches("abc\trefs/heads/zeta\ndef\trefs/heads/main\nghi\trefs/heads/alpha\n")
	if !reflect.DeepEqual(branches, []string{"main", "alpha", "zeta"}) {
		t.Fatalf("ParseBranches(main) = %v", branches)
	}

	root := t.TempDir()
	cfg.ZnnDir = filepath.Join(root, "znn")
	cfg.WorkDir = filepath.Join(root, "work")
	cfg.InstallDir = filepath.Join(root, "bin")
	calls := filepath.Join(root, "calls")
	tools := filepath.Join(root, "tools")
	t.Setenv("CALLS", calls)
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	// The official repository, whose name and module path match v0.0.x.
	const goMod = "module github.com/zenon-network/go-zenon\nrequire github.com/cockroachdb/pebble/v2 v2.1.7\n"
	write(filepath.Join(root, "go.mod"), goMod, 0o644)
	t.Setenv("GO_MOD", filepath.Join(root, "go.mod"))
	write(filepath.Join(tools, "git"), `#!/bin/sh
case "$1$3" in
  -Cshow) cat "$GO_MOD" ;;
  -Crev-parse) echo 1111111111111111111111111111111111111111 ;;
  clone*) for last; do :; done
    [ "$2" = --quiet ] || { mkdir -p "$last/build"; cp "$GO_MOD" "$last/go.mod"; } ;;
  *) exit 1 ;;
esac
`, 0o755)
	write(filepath.Join(tools, "systemctl"), "#!/bin/sh\necho \"systemctl $1\" >> \"$CALLS\"\nexit 1\n", 0o755)
	for _, tool := range []string{"make", "gcc"} {
		write(filepath.Join(tools, tool), "#!/bin/sh\n", 0o755)
	}
	write(cfg.GoBinary(), `#!/bin/sh
echo "go CGO_ENABLED=$CGO_ENABLED" >> "$CALLS"
while [ "$1" != -o ]; do shift; done
echo replacement > "$2"
`, 0o755)
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))

	if kind, err := SourceKind(context.Background(), OfficialRepoURL, "main"); err != nil || kind != validator.KindGoZenon {
		t.Fatalf("SourceKind = %s %v", kind, err)
	}

	write(filepath.Join(cfg.ZnnDir, "nom", "CURRENT"), "MANIFEST", 0o600)
	// No node installed: the chain directories have to be moved first.
	if err := Run(cfg, OfficialRepoURL, "main"); err == nil || !strings.Contains(err.Error(), "leftover chain data") {
		t.Fatalf("leftover data not refused: %v", err)
	}
	// A node is installed: it needs an upgrade with a restore point.
	write(cfg.BinaryPath(), "original", 0o755)
	if err := Run(cfg, OfficialRepoURL, "main"); err == nil || !strings.Contains(err.Error(), "upgrade-node --repo "+OfficialRepoURL+" --branch main --resync") {
		t.Fatalf("chain data not protected: %v", err)
	}
	if got, err := os.ReadFile(calls); err == nil {
		t.Fatalf("host changed before refusal: %s", got)
	}
	// The built source is checked again before the service is stopped.
	if err := CloneAndBuild(cfg, OfficialRepoURL, "main"); err == nil || !strings.Contains(err.Error(), "cannot be used by go-zenon") {
		t.Fatalf("built node accepted over v0.0.x data: %v", err)
	}
	if got, _ := os.ReadFile(calls); string(got) != "go CGO_ENABLED=0\n" {
		t.Fatalf("calls = %q", got)
	}
	if got, _ := os.ReadFile(cfg.BinaryPath()); string(got) != "original" {
		t.Fatalf("installed binary replaced: %q", got)
	}
}
