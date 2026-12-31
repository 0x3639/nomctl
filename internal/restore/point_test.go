package restore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0x3639/nomctl/internal/backup"
	"github.com/0x3639/nomctl/internal/config"
	"github.com/0x3639/nomctl/internal/validator"
)

func TestRestorePointRestoresMatchingPairOrRollsBack(t *testing.T) {
	for _, mode := range []string{"success", "binary-install-failure", "start-failure", "bad-binary", "bad-archive", "no-space", "data-only", "data-only-missing-binary", "data-only-bad-archive", "data-only-no-space", "data-only-incomplete"} {
		t.Run(mode, func(t *testing.T) {
			dataOnly := strings.HasPrefix(mode, "data-only")
			success := mode == "success" || mode == "data-only" || mode == "data-only-missing-binary"
			cfg := config.Default()
			cfg.ZnnDir = t.TempDir()
			cfg.BackupDir = t.TempDir()
			cfg.InstallDir = t.TempDir()
			cfg.MinFreeSpaceKB = 0
			// Keep the real-filesystem integration path, but do not fail its
			// setup because unrelated host files exhaust the backup allowance.
			if err := backup.CheckRestoreSpace(cfg, cfg.BackupDir, 1<<20); err != nil {
				t.Skipf("integration test needs backup capacity: %v", err)
			}
			put := func(path, text string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			put(cfg.BinaryPath(), "point binary")
			put(filepath.Join(cfg.ZnnDir, "nom", "state"), "point chain")
			put(filepath.Join(cfg.ZnnDir, "config.json"), "keep config")
			put(filepath.Join(cfg.ZnnDir, "wallet", "key"), "keep wallet")
			s, err := backup.PrepareRestorePoint(cfg, "test point")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Capture(); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Finish(); err != nil {
				t.Fatal(err)
			}
			points, err := backup.ListRestorePoints(cfg)
			if err != nil || len(points) != 1 {
				t.Fatal("missing point", err)
			}
			p := points[0]
			put(cfg.BinaryPath(), "current binary")
			installedBefore, err := os.Stat(cfg.BinaryPath())
			if err != nil {
				t.Fatal(err)
			}
			put(filepath.Join(cfg.ZnnDir, "nom", "state"), "current chain")
			put(filepath.Join(cfg.ZnnDir, "network", "new"), "new network")
			oldStop, oldStart, oldInstall := stopService, startService, installPointBinary
			t.Cleanup(func() { stopService, startService, installPointBinary = oldStop, oldStart, oldInstall })
			stops, starts := 0, 0
			stopService = func(string) error { stops++; return nil }
			startService = func(string) error {
				starts++
				binary, _ := os.ReadFile(cfg.BinaryPath())
				data, _ := os.ReadFile(filepath.Join(cfg.ZnnDir, "nom", "state"))
				wantBinary, wantData := "point binary", "point chain"
				if dataOnly {
					wantBinary = "current binary"
				}
				if mode == "binary-install-failure" {
					wantBinary, wantData = "current binary", "current chain"
				}
				if string(binary) != wantBinary || string(data) != wantData {
					t.Fatalf("restart with mismatched pair: %q / %q", binary, data)
				}
				if mode == "start-failure" {
					return errors.New("start failed")
				}
				return nil
			}
			switch mode {
			case "binary-install-failure":
				installPointBinary = func(string, string) error { return errors.New("install failed") }
			case "bad-binary":
				put(p.BinaryPath(), "tampered")
			case "bad-archive", "data-only-bad-archive":
				put(p.ArchivePath(), "tampered")
			case "no-space", "data-only-no-space":
				cfg.MinFreeSpaceKB = 1 << 62
			case "data-only-missing-binary":
				if err := os.Remove(p.BinaryPath()); err != nil {
					t.Fatal(err)
				}
			case "data-only-incomplete":
				p.Complete = false
				metadata, err := json.Marshal(p)
				if err != nil {
					t.Fatal(err)
				}
				put(filepath.Join(p.Dir, "point.json"), string(metadata))
			}
			if dataOnly {
				installPointBinary = func(string, string) error { t.Fatal("data-only restore attempted to install znnd"); return nil }
				err = RunRestorePointWithOptions(cfg, p.ID, RestorePointOptions{DataOnly: true})
			} else {
				err = RunRestorePoint(cfg, p.ID)
			}
			if (err == nil) != success {
				t.Fatalf("result: %v", err)
			}
			beforeStop := mode == "bad-binary" || strings.Contains(mode, "bad-archive") || strings.Contains(mode, "no-space") || strings.Contains(mode, "incomplete")
			if beforeStop && (stops != 0 || starts != 0) {
				t.Fatal("node touched before verification/space check")
			}
			if !beforeStop && (stops != 1 || starts != 1) {
				t.Fatalf("service sequence: stop=%d start=%d", stops, starts)
			}
			wantBinary, wantData := "current binary", "current chain"
			if mode == "success" || mode == "start-failure" {
				wantBinary, wantData = "point binary", "point chain"
			}
			if dataOnly && success {
				wantData = "point chain"
			}
			binary, _ := os.ReadFile(cfg.BinaryPath())
			data, _ := os.ReadFile(filepath.Join(cfg.ZnnDir, "nom", "state"))
			if string(binary) != wantBinary || string(data) != wantData {
				t.Fatal("wrong pair left on disk")
			}
			if success || mode == "start-failure" {
				if _, err := os.Stat(filepath.Join(cfg.ZnnDir, "network")); !os.IsNotExist(err) {
					t.Fatal("post-point folder retained")
				}
			}
			if mode == "success" || mode == "start-failure" {
				previous, _ := filepath.Glob(filepath.Join(cfg.InstallDir, ".nomctl-before-restore-*"))
				if len(previous) != 1 {
					t.Fatal("previous binary not retained")
				}
				saved, _ := os.ReadFile(previous[0])
				if string(saved) != "current binary" {
					t.Fatal("wrong previous binary")
				}
			}
			if dataOnly {
				installedAfter, err := os.Stat(cfg.BinaryPath())
				if err != nil || !os.SameFile(installedBefore, installedAfter) {
					t.Fatal("installed znnd replaced during data-only restore", err)
				}
				copies, err := filepath.Glob(filepath.Join(cfg.InstallDir, ".nomctl-*"))
				if err != nil || len(copies) != 0 {
					t.Fatal("data-only restore staged a binary", copies, err)
				}
			}
			for path, want := range map[string]string{filepath.Join(cfg.ZnnDir, "config.json"): "keep config", filepath.Join(cfg.ZnnDir, "wallet", "key"): "keep wallet"} {
				got, _ := os.ReadFile(path)
				if string(got) != want {
					t.Fatal("wallet/config changed")
				}
			}
			if _, err := os.Stat(p.Dir); err != nil {
				t.Fatal("restore point consumed during restoration")
			}
		})
	}
}

func TestDataOnlyRestoreRefusesStorageEngineMismatchBeforeStopping(t *testing.T) {
	levelArchive := tgz(t, dir("./"), dir("./nom/"), file("./nom/CURRENT", "cur"), file("./nom/000001.ldb", "x"))
	pebbleArchive := tgz(t, dir("./"), dir("./nom/"), file("./nom/OPTIONS-000001", "opt"), file("./nom/000001.sst", "x"))

	for _, tc := range []struct {
		name      string
		installed validator.Kind
		engine    validator.Engine
		archive   string
		wantErr   bool
	}{
		{"pebble binary rejects leveldb archive", validator.KindGoZenon, validator.EnginePebble, levelArchive, true},
		{"leveldb binary rejects pebble archive", validator.KindLegacy, validator.EngineLevelDB, pebbleArchive, true},
		{"pebble binary accepts pebble archive", validator.KindGoZenon, validator.EnginePebble, pebbleArchive, false},
		{"leveldb binary accepts leveldb archive", validator.KindLegacy, validator.EngineLevelDB, levelArchive, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.ZnnDir = t.TempDir()
			cfg.BackupDir = t.TempDir()
			oldStop, oldStart, oldDetect := stopService, startService, detectInstalledEngine
			t.Cleanup(func() { stopService, startService, detectInstalledEngine = oldStop, oldStart, oldDetect })
			stops := 0
			stopService = func(string) error { stops++; return nil }
			startService = func(string) error { return nil }
			detectInstalledEngine = func(config.Config) (validator.Kind, validator.Engine) {
				return tc.installed, tc.engine
			}
			err := Run(cfg, tc.archive)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Run = %v, wantErr = %v", err, tc.wantErr)
			}
			if tc.wantErr {
				if !strings.Contains(err.Error(), "storage engine mismatch") {
					t.Fatalf("unexpected error: %v", err)
				}
				if stops != 0 {
					t.Fatalf("service stopped despite storage engine mismatch")
				}
			}
		})
	}
}

// Both nodes use Pebble here, so only the node that wrote the data tells them
// apart. The refusal must come before the service is stopped.
func TestDataOnlyRestorePointRefusesAnotherNodesData(t *testing.T) {
	for _, tc := range []struct {
		name      string
		installed validator.Kind
		saved     validator.Kind
		wantErr   bool
	}{
		{"unofficial data on go-zenon", validator.KindGoZenon, validator.KindUnofficial, true},
		{"kind recorded by an older nomctl", validator.KindGoZenon, "some-older-identifier", true},
		{"go-zenon data on an unofficial build", validator.KindUnofficial, validator.KindGoZenon, true},
		{"go-zenon data on go-zenon", validator.KindGoZenon, validator.KindGoZenon, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.ZnnDir, cfg.BackupDir, cfg.MinFreeSpaceKB = t.TempDir(), t.TempDir(), 0
			archive := tgz(t, dir("./"), dir("./nom/"), file("./nom/OPTIONS-000001", "opt"), file("./nom/000001.sst", "x"))
			id := cfg.ServiceName + "_point_20260101-000000-000000001"
			point := filepath.Join(backup.RestorePointsDir(cfg), id)
			if err := os.MkdirAll(point, 0o700); err != nil {
				t.Fatal(err)
			}
			p := backup.RestorePoint{ID: id, Service: cfg.ServiceName, Dir: point, CreatedAt: time.Now(), Complete: true, BinaryValidator: tc.saved, StorageEngine: validator.EnginePebble}
			metadata, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(point, "point.json"), metadata, 0o600); err != nil {
				t.Fatal(err)
			}
			sum, err := backup.SHA256File(archive)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(archive, p.ArchivePath()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(backup.HashPath(p.ArchivePath()), []byte(sum+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			oldStop, oldStart, oldDetect := stopService, startService, detectInstalledEngine
			t.Cleanup(func() { stopService, startService, detectInstalledEngine = oldStop, oldStart, oldDetect })
			stops := 0
			stopService = func(string) error { stops++; return nil }
			startService = func(string) error { return nil }
			detectInstalledEngine = func(config.Config) (validator.Kind, validator.Engine) {
				return tc.installed, validator.EnginePebble
			}
			err = RunRestorePointWithOptions(cfg, id, RestorePointOptions{DataOnly: true})
			if (err != nil) != tc.wantErr {
				t.Fatalf("restore = %v, wantErr = %v", err, tc.wantErr)
			}
			if tc.wantErr && (stops != 0 || !strings.Contains(err.Error(), "saved from another node")) {
				t.Fatalf("stops = %d, err = %v", stops, err)
			}
			if tc.wantErr {
				if err := PointWithHealth(cfg, id, RestorePointOptions{DataOnly: true}); err == nil || stops != 0 || !strings.Contains(err.Error(), "saved from another node") {
					t.Fatalf("with health: stops = %d, err = %v", stops, err)
				}
			}
		})
	}
}
