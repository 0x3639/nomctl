package nodeupgrade

import (
	"archive/tar"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/doctor"
	"github.com/0x3639/nomctl/internal/health"
	"github.com/0x3639/nomctl/internal/validator"
)

func TestReleaseFetchChecksumAndOptionalGPG(t *testing.T) {
	dir := t.TempDir()
	archivePath := makeArchive(t, dir, &tar.Header{Name: "znnd-linux-amd64", Mode: 0o755, Size: 6})
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	archiveSHA, err := backup.SHA256File(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sumsText := archiveSHA + "  znnd-linux-amd64.tar.gz\n"

	t.Run("unsigned release verifies checksum and API digest", func(t *testing.T) {
		client := NewReleaseClient("")
		client.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/zenon-network/go-zenon/releases/assets/10":
				return response(string(archiveBytes), 200), nil
			case "/repos/zenon-network/go-zenon/releases/assets/11":
				return response(sumsText, 200), nil
			default:
				t.Fatalf("unexpected request: %s", req.URL)
				return nil, nil
			}
		})
		rel := Release{
			Tag:        "v1.0.0-rc1",
			Prerelease: true,
			Assets: []Asset{
				{ID: 10, Name: "znnd-linux-amd64.tar.gz", Digest: "sha256:" + archiveSHA},
				{ID: 11, Name: checksumName},
			},
		}
		bin, err := client.Fetch(context.Background(), rel, t.TempDir(), "linux", "amd64")
		if err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		got, _ := os.ReadFile(bin)
		if string(got) != "xxxxxx" {
			t.Fatalf("binary content = %q", got)
		}
	})

	t.Run("mismatched API digest fails closed", func(t *testing.T) {
		client := NewReleaseClient("")
		client.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/zenon-network/go-zenon/releases/assets/10":
				return response(string(archiveBytes), 200), nil
			case "/repos/zenon-network/go-zenon/releases/assets/11":
				return response(sumsText, 200), nil
			default:
				return response("", 404), nil
			}
		})
		rel := Release{
			Tag: "v1.0.0-rc1",
			Assets: []Asset{
				{ID: 10, Name: "znnd-linux-amd64.tar.gz", Digest: "sha256:" + strings.Repeat("0", 64)},
				{ID: 11, Name: checksumName},
			},
		}
		if _, err := client.Fetch(context.Background(), rel, t.TempDir(), "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "GitHub release metadata") {
			t.Fatalf("expected metadata digest mismatch, got %v", err)
		}
	})

	t.Run("signed release enforces GPG when asc is present", func(t *testing.T) {
		client := NewReleaseClient("")
		// Remove gpg from PATH so we verify SigningIfPresent enters GPG mode and fails closed.
		t.Setenv("PATH", t.TempDir())
		rel := Release{
			Tag: "v1.0.0-rc2",
			Assets: []Asset{
				{ID: 10, Name: "znnd-linux-amd64.tar.gz", Digest: "sha256:" + archiveSHA},
				{ID: 11, Name: checksumName},
				{ID: 12, Name: checksumName + ".asc"},
			},
		}
		if _, err := client.Fetch(context.Background(), rel, t.TempDir(), "linux", "amd64"); err == nil || !strings.Contains(err.Error(), "gpg is required") {
			t.Fatalf("expected gpg enforcement when .asc present, got %v", err)
		}
	})

	t.Run("go-zenon-releases still requires asc signature", func(t *testing.T) {
		client := NewSignedClient("")
		rel := Release{
			Tag: "v0.0.10",
			Assets: []Asset{
				{ID: 10, Name: "znnd-linux-amd64.tar.gz", Digest: "sha256:" + archiveSHA},
				{ID: 11, Name: checksumName},
			},
		}
		if _, err := client.Fetch(context.Background(), rel, t.TempDir(), "linux", "amd64"); err == nil || !strings.Contains(err.Error(), checksumName+".asc") {
			t.Fatalf("expected mandatory .asc error, got %v", err)
		}
	})
}

func TestUpgradeEngineSwitchRequiresResyncBeforeStopping(t *testing.T) {
	cfg, binary, events := fixture(t)
	put(t, filepath.Join(cfg.ZnnDir, "nom", "CURRENT"), "MANIFEST-000001")
	put(t, filepath.Join(cfg.ZnnDir, "cache", "CURRENT"), "MANIFEST-000001")

	err := installPreparedWithOptions(cfg, binary, "v1.0.0-rc1", validator.KindGoZenon, Options{AllowResync: false})
	if !errors.Is(err, ErrResyncRequired) {
		t.Fatalf("expected ErrResyncRequired, got %v", err)
	}
	if _, statErr := os.Stat(events); !os.IsNotExist(statErr) {
		t.Fatal("service was touched even though resync was not approved")
	}
	if _, statErr := os.Stat(filepath.Join(cfg.ZnnDir, "nom", "CURRENT")); statErr != nil {
		t.Fatal("chain data was modified despite ErrResyncRequired")
	}
}

func TestUpgradeEngineSwitchWipesChainAndPreservesWalletAndRestorePoint(t *testing.T) {
	cfg, binary, events := fixture(t)
	put(t, filepath.Join(cfg.ZnnDir, "nom", "CURRENT"), "MANIFEST-000001")
	put(t, filepath.Join(cfg.ZnnDir, "cache", "CURRENT"), "MANIFEST-000001")
	put(t, filepath.Join(cfg.ZnnDir, "consensus", "000001.ldb"), "cs")
	put(t, filepath.Join(cfg.ZnnDir, "network", "000001.ldb"), "net")

	// Update systemctl stub so it doesn't recreate nom/state on start; we want to assert wipe happened.
	commands := filepath.Dir(events) + "/commands"
	stub(t, commands, "systemctl", `
case "$1" in
 status) exit 0 ;;
 show) printf 'LoadState=loaded\nActiveState=%s\n' "$(cat "$TEST_STATE")" ;;
 is-active) [ "$(cat "$TEST_STATE")" = active ] && exit 0; exit 3 ;;
 stop)
  echo stop >> "$TEST_EVENTS"
  echo inactive > "$TEST_STATE" ;;
 start)
  echo "start:$(cat "$TEST_BINARY")" >> "$TEST_EVENTS"
  [ ! -e "$TEST_DATA/nom" ] || { echo "nom-not-wiped" >> "$TEST_EVENTS"; exit 9; }
  [ ! -e "$TEST_DATA/cache" ] || { echo "cache-not-wiped" >> "$TEST_EVENTS"; exit 9; }
  echo active > "$TEST_STATE" ;;
 *) exit 1 ;;
esac
`)

	var observedWindow time.Duration
	checkHealth = func(_ context.Context, _ config.Config, _ doctor.NodeObservation, _ string, window time.Duration) (health.Report, error) {
		observedWindow = window
		return health.Report{Outcome: "syncing"}, nil
	}

	if err := installPreparedWithOptions(cfg, binary, "v1.0.0-rc1", validator.KindGoZenon, Options{AllowResync: true}); err != nil {
		t.Fatalf("engine switch upgrade failed: %v", err)
	}
	if observedWindow != ResyncHealthWindow {
		t.Fatalf("health window = %s, want %s", observedWindow, ResyncHealthWindow)
	}
	// Wallet and config.json MUST survive the resync wipe.
	if data, err := os.ReadFile(filepath.Join(cfg.ZnnDir, "wallet", "secret")); err != nil || string(data) != "wallet-secret" {
		t.Fatalf("wallet lost during resync switch: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(cfg.ZnnDir, "config.json")); err != nil || string(data) != "config-secret" {
		t.Fatalf("config.json lost during resync switch: %q %v", data, err)
	}
	// Old chain directories must be gone.
	for _, wiped := range []string{"nom", "cache", "consensus", "network"} {
		if _, err := os.Stat(filepath.Join(cfg.ZnnDir, wiped)); !os.IsNotExist(err) {
			t.Errorf("%s was not wiped", wiped)
		}
	}
	// Pre-upgrade restore point must be complete and record goleveldb engine.
	points, err := backup.ListRestorePoints(cfg)
	if err != nil || len(points) != 1 || !points[0].Complete {
		t.Fatalf("restore point missing or incomplete: %+v %v", points, err)
	}
	if points[0].StorageEngine != validator.EngineLevelDB {
		t.Fatalf("restore point engine = %q, want goleveldb", points[0].StorageEngine)
	}
}

// installedAs makes the fixture's plain-text installed binary look like kind.
func installedAs(t *testing.T, kind validator.Kind) {
	t.Helper()
	old := detectInstalledBinary
	t.Cleanup(func() { detectInstalledBinary = old })
	detectInstalledBinary = func(string) (validator.Kind, validator.Engine) { return kind, kind.Engine() }
}

func TestUpgradeBetweenReleasesPreservesChainDataWithoutResync(t *testing.T) {
	cfg, binary, _ := fixture(t)
	installedAs(t, validator.KindGoZenon)
	put(t, filepath.Join(cfg.ZnnDir, "nom", "OPTIONS-000001"), "pebble")
	put(t, filepath.Join(cfg.ZnnDir, "cache", "OPTIONS-000001"), "pebble")

	var observedWindow time.Duration
	checkHealth = func(_ context.Context, _ config.Config, _ doctor.NodeObservation, _ string, window time.Duration) (health.Report, error) {
		observedWindow = window
		return health.Report{Outcome: "healthy"}, nil
	}

	// AllowResync=true must not wipe either: approval is not a request.
	for _, allow := range []bool{false, true} {
		if err := installPreparedWithOptions(cfg, binary, "v1.0.0", validator.KindGoZenon, Options{AllowResync: allow}); err != nil {
			t.Fatalf("release upgrade failed: %v", err)
		}
		if observedWindow != health.DefaultWindow {
			t.Fatalf("health window = %s, want %s", observedWindow, health.DefaultWindow)
		}
		if _, err := os.Stat(filepath.Join(cfg.ZnnDir, "nom", "OPTIONS-000001")); err != nil {
			t.Fatal("chain data was unexpectedly wiped")
		}
	}
}

func TestUpgradeFromUnofficialBuildForcesResync(t *testing.T) {
	cfg, binary, events := fixture(t)
	installedAs(t, validator.KindUnofficial)
	marker := filepath.Join(cfg.ZnnDir, "nom", "OPTIONS-000001")
	put(t, marker, "pebble")

	if plan := PlanUpgrade(cfg, validator.KindGoZenon); !plan.NeedsResync {
		t.Fatal("plan hides the forced resync")
	}
	err := installPreparedWithOptions(cfg, binary, "v1.0.0-rc1", validator.KindGoZenon, Options{})
	if !errors.Is(err, ErrResyncRequired) {
		t.Fatalf("expected ErrResyncRequired, got %v", err)
	}
	if _, statErr := os.Stat(events); !os.IsNotExist(statErr) {
		t.Fatal("service was touched without resync approval")
	}
	if err := installPreparedWithOptions(cfg, binary, "v1.0.0-rc1", validator.KindGoZenon, Options{AllowResync: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unofficial chain data was kept")
	}
	if got, err := os.ReadFile(filepath.Join(cfg.ZnnDir, "wallet", "secret")); err != nil || string(got) != "wallet-secret" {
		t.Fatalf("wallet lost: %q %v", got, err)
	}
}

func TestReleaseClientSkipsLegacyReleases(t *testing.T) {
	client := NewReleaseClient("")
	client.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/repos/zenon-network/go-zenon/releases" {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		return response(`[
{"tag_name":"v0.0.11-alphanet","published_at":"2027-02-01T00:00:00Z"},
{"tag_name":"v1.0.0-rc1","prerelease":true,"published_at":"2026-12-30T00:00:00Z"}]`, 200), nil
	})
	releases, err := client.List(context.Background())
	if err != nil || len(releases) != 1 || releases[0].Tag != "v1.0.0-rc1" {
		t.Fatalf("releases = %+v %v", releases, err)
	}
	if _, err := SelectIn(releases, "v0.0.11-alphanet", client.Repository()); err == nil {
		t.Fatal("v0.0.x release selectable as a go-zenon release")
	}
	// A go-zenon release in the signed repository is still recognized as one.
	if kind := NewSignedClient("").KindFor(Release{Tag: "v1.0.0"}); kind != validator.KindGoZenon {
		t.Fatalf("signed go-zenon release = %s", kind)
	}
	if kind := NewSignedClient("").KindFor(Release{Tag: "v0.0.10"}); kind != validator.KindLegacy {
		t.Fatalf("signed v0.0.x release = %s", kind)
	}
}

func TestDefaultReleaseOnlyForFreshServers(t *testing.T) {
	oldExists := serviceExistsFn
	t.Cleanup(func() { serviceExistsFn = oldExists })
	const (
		legacy    = `{"tag_name":"v0.0.11-alphanet","published_at":"2027-03-01T00:00:00Z"}`
		candidate = `{"tag_name":"v1.0.0-rc1","prerelease":true,"published_at":"2026-12-31T00:00:00Z"}`
		final     = `{"tag_name":"v1.0.0","published_at":"2027-01-15T00:00:00Z"}`
		next      = `{"tag_name":"v1.1.0-rc1","prerelease":true,"published_at":"2027-02-01T00:00:00Z"}`
	)
	for _, tc := range []struct {
		name         string
		releases     string
		sourceChosen bool
		binary       bool
		service      bool
		want         string
		wantRequests int
	}{
		{"only a release candidate", "[" + legacy + "," + candidate + "]", false, false, false, "", 1},
		{"candidate missing the prerelease flag", `[{"tag_name":"v1.0.0-rc2"}]`, false, false, false, "", 1},
		{"final tag still marked as a prerelease", `[{"tag_name":"v1.0.0","prerelease":true}]`, false, false, false, "", 1},
		{"draft of the final release", `[{"tag_name":"v1.0.0","draft":true}]`, false, false, false, "", 1},
		{"no go-zenon release at all", "[" + legacy + "]", false, false, false, "", 1},
		{"final release", "[" + legacy + "," + candidate + "," + final + "]", false, false, false, "v1.0.0", 1},
		{"next candidate does not replace the final release", "[" + next + "," + final + "," + candidate + "]", false, false, false, "v1.0.0", 1},
		{"chosen source", "[" + final + "]", true, false, false, "", 0},
		{"installed binary", "[" + final + "]", false, true, false, "", 0},
		{"installed service", "[" + final + "]", false, false, true, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.InstallDir = t.TempDir()
			if tc.binary {
				put(t, cfg.BinaryPath(), "installed")
			}
			serviceExistsFn = func(string) (bool, error) { return tc.service, nil }
			requests := 0
			client := NewReleaseClient("")
			client.http.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
				requests++
				return response(tc.releases, 200), nil
			})
			release, ok, err := DefaultRelease(context.Background(), cfg, client, tc.sourceChosen)
			if err != nil || release.Tag != tc.want || ok != (tc.want != "") || requests != tc.wantRequests {
				t.Fatalf("release = %q, ok = %v, err = %v, requests = %d", release.Tag, ok, err, requests)
			}
		})
	}

	t.Run("failed lookup never falls back to v0.0.x", func(t *testing.T) {
		cfg := config.Default()
		cfg.InstallDir = t.TempDir()
		serviceExistsFn = func(string) (bool, error) { return false, nil }
		client := NewReleaseClient("")
		client.http.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return response("", 403), nil })
		if _, ok, err := DefaultRelease(context.Background(), cfg, client, false); err == nil || ok {
			t.Fatalf("ok = %v, err = %v", ok, err)
		}
	})
}

func TestDeployReleaseFreshAndGuards(t *testing.T) {
	oldGOOS, oldGOARCH := hostGOOS, hostGOARCH
	oldCreate, oldStart, oldExists := createNodeService, startNodeService, serviceExistsFn
	t.Cleanup(func() {
		hostGOOS, hostGOARCH = oldGOOS, oldGOARCH
		createNodeService, startNodeService, serviceExistsFn = oldCreate, oldStart, oldExists
	})
	hostGOOS, hostGOARCH = "linux", "amd64"

	dir := t.TempDir()
	archivePath := makeArchive(t, dir, &tar.Header{Name: "znnd-linux-amd64", Mode: 0o755, Size: 5})
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	archiveSHA, err := backup.SHA256File(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sumsText := archiveSHA + "  znnd-linux-amd64.tar.gz\n"
	rel := Release{
		Tag:        "v1.0.0-rc1",
		Prerelease: true,
		Assets: []Asset{
			{ID: 1, Name: "znnd-linux-amd64.tar.gz", Digest: "sha256:" + archiveSHA},
			{ID: 2, Name: checksumName},
		},
	}
	makeClient := func(t *testing.T) *Client {
		t.Helper()
		c := NewReleaseClient("")
		c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/zenon-network/go-zenon/releases/assets/1":
				return response(string(archiveBytes), 200), nil
			case "/repos/zenon-network/go-zenon/releases/assets/2":
				return response(sumsText, 200), nil
			default:
				return response("", 404), nil
			}
		})
		return c
	}

	t.Run("fresh install succeeds", func(t *testing.T) {
		root := t.TempDir()
		cfg := config.Default()
		cfg.InstallDir = filepath.Join(root, "bin")
		cfg.ZnnDir = filepath.Join(root, "znn")
		serviceExistsFn = func(string) (bool, error) { return false, nil }
		created, started := false, false
		createNodeService = func(config.Config) error { created = true; return nil }
		startNodeService = func(string) error { started = true; return nil }

		if err := DeployRelease(context.Background(), cfg, makeClient(t), rel, DeployOptions{}); err != nil {
			t.Fatalf("DeployRelease failed: %v", err)
		}
		if !created || !started {
			t.Fatalf("service not configured/started: created=%v started=%v", created, started)
		}
		got, err := os.ReadFile(cfg.BinaryPath())
		if err != nil || string(got) != "xxxxx" {
			t.Fatalf("installed binary = %q %v", got, err)
		}
	})

	t.Run("refuses existing installed node before downloading", func(t *testing.T) {
		root := t.TempDir()
		cfg := config.Default()
		cfg.InstallDir = filepath.Join(root, "bin")
		cfg.ZnnDir = filepath.Join(root, "znn")
		put(t, cfg.BinaryPath(), "existing")
		serviceExistsFn = func(string) (bool, error) { return true, nil }
		c := makeClient(t)
		c.http.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("download ran despite existing installation")
			return nil, nil
		})
		err := DeployRelease(context.Background(), cfg, c, rel, DeployOptions{})
		if !errors.Is(err, ErrAlreadyInstalled) {
			t.Fatalf("expected ErrAlreadyInstalled, got %v", err)
		}
	})

	t.Run("leftover pebble data is not trusted either", func(t *testing.T) {
		root := t.TempDir()
		cfg := config.Default()
		cfg.InstallDir = filepath.Join(root, "bin")
		cfg.ZnnDir = filepath.Join(root, "znn")
		put(t, filepath.Join(cfg.ZnnDir, "nom", "OPTIONS-000001"), "unknown origin")
		serviceExistsFn = func(string) (bool, error) { return false, nil }
		if err := DeployRelease(context.Background(), cfg, makeClient(t), rel, DeployOptions{}); !errors.Is(err, ErrResyncRequired) {
			t.Fatalf("expected ErrResyncRequired, got %v", err)
		}
		if _, err := os.Stat(cfg.BinaryPath()); !os.IsNotExist(err) {
			t.Fatal("node installed over leftover data")
		}
	})

	t.Run("leftover incompatible data requires AllowResync", func(t *testing.T) {
		root := t.TempDir()
		cfg := config.Default()
		cfg.InstallDir = filepath.Join(root, "bin")
		cfg.ZnnDir = filepath.Join(root, "znn")
		put(t, filepath.Join(cfg.ZnnDir, "nom", "CURRENT"), "legacy")
		put(t, filepath.Join(cfg.ZnnDir, "wallet", "producer"), "keep")
		serviceExistsFn = func(string) (bool, error) { return false, nil }
		createNodeService = func(config.Config) error { return nil }
		startNodeService = func(string) error { return nil }

		if err := DeployRelease(context.Background(), cfg, makeClient(t), rel, DeployOptions{AllowResync: false}); !errors.Is(err, ErrResyncRequired) {
			t.Fatalf("expected ErrResyncRequired, got %v", err)
		}
		if err := DeployRelease(context.Background(), cfg, makeClient(t), rel, DeployOptions{AllowResync: true}); err != nil {
			t.Fatalf("DeployRelease with AllowResync failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(cfg.ZnnDir, "nom")); !os.IsNotExist(err) {
			t.Fatal("leftover incompatible nom dir was not wiped")
		}
		if data, err := os.ReadFile(filepath.Join(cfg.ZnnDir, "wallet", "producer")); err != nil || string(data) != "keep" {
			t.Fatalf("wallet lost: %q %v", data, err)
		}
	})
}

func TestLeavingGoZenonForcesResync(t *testing.T) {
	for _, target := range []validator.Kind{validator.KindLegacy, validator.KindUnofficial, validator.KindUnknown} {
		cfg, binary, events := fixture(t)
		installedAs(t, validator.KindGoZenon)
		marker := filepath.Join(cfg.ZnnDir, "nom", "OPTIONS-000001")
		put(t, marker, "pebble")
		if err := installPreparedWithOptions(cfg, binary, "next", target, Options{}); !errors.Is(err, ErrResyncRequired) {
			t.Fatalf("%s: expected ErrResyncRequired, got %v", target, err)
		}
		if _, err := os.Stat(events); !os.IsNotExist(err) {
			t.Fatalf("%s: service was touched without resync approval", target)
		}
		if err := installPreparedWithOptions(cfg, binary, "next", target, Options{AllowResync: true}); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("%s: go-zenon chain data was kept", target)
		}
	}
}

// A node that writes its first chain data while the upgrade prepares must not
// hand that data to go-zenon.
func TestChainDataWrittenBeforeTheStopStillForcesResync(t *testing.T) {
	for _, approved := range []bool{false, true} {
		cfg, binary, events := fixture(t)
		installedAs(t, validator.KindLegacy)
		if err := os.RemoveAll(filepath.Join(cfg.ZnnDir, "nom")); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(cfg.ZnnDir, "nom", "CURRENT")
		observeHealth = func(context.Context, config.Config) doctor.NodeObservation {
			put(t, marker, "MANIFEST-000001")
			return doctor.NodeObservation{}
		}
		err := installPreparedWithOptions(cfg, binary, "v1.0.0", validator.KindGoZenon, Options{AllowResync: approved})
		_, markerErr := os.Stat(marker)
		installed, readErr := os.ReadFile(cfg.BinaryPath())
		if readErr != nil {
			t.Fatal(readErr)
		}
		if approved {
			if err != nil || !os.IsNotExist(markerErr) || string(installed) != "new" {
				t.Fatalf("approved: err = %v, marker = %v, binary = %q", err, markerErr, installed)
			}
			continue
		}
		if !errors.Is(err, ErrResyncRequired) || markerErr != nil || string(installed) != "old" {
			t.Fatalf("not approved: err = %v, marker = %v, binary = %q", err, markerErr, installed)
		}
		if got, _ := os.ReadFile(events); !strings.HasSuffix(strings.TrimSpace(string(got)), "start:old") {
			t.Fatalf("the original node was not started again: %q", got)
		}
	}
}

// The built or downloaded binary decides, whatever the release or source claimed.
func TestCandidateBinaryOverridesTheExpectedKind(t *testing.T) {
	cfg, binary, events := fixture(t)
	installedAs(t, validator.KindLegacy)
	put(t, filepath.Join(cfg.ZnnDir, "nom", "CURRENT"), "MANIFEST-000001")
	old := detectCandidateBinary
	t.Cleanup(func() { detectCandidateBinary = old })
	detectCandidateBinary = func(string) (validator.Kind, validator.Engine) {
		return validator.KindGoZenon, validator.EnginePebble
	}
	if err := installPreparedWithOptions(cfg, binary, "v0.0.10", validator.KindLegacy, Options{}); !errors.Is(err, ErrResyncRequired) {
		t.Fatalf("expected ErrResyncRequired, got %v", err)
	}
	if _, err := os.Stat(events); !os.IsNotExist(err) {
		t.Fatal("service was touched without resync approval")
	}
}

func TestUninspectedSourceAnnouncesNoResync(t *testing.T) {
	cfg, _, _ := fixture(t)
	installedAs(t, validator.KindGoZenon)
	put(t, filepath.Join(cfg.ZnnDir, "nom", "OPTIONS-000001"), "pebble")
	if plan := PlanSourceUpgrade(context.Background(), cfg, filepath.Join(t.TempDir(), "missing.git"), "main"); plan.NeedsResync {
		t.Fatal("an unreachable repository must not be reported as needing a resync")
	}
}
