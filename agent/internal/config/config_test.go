package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ToolResultMaxBytes != 2048 || len(cfg.ExcludeGlobs) == 0 || cfg.IncludeThoughts {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestLoadIgnoresRemovedVaultSettingAndFillsDefaults(t *testing.T) {
	home := t.TempDir()
	old := `{"vault":"office","includeThoughts":true,"toolResultMaxBytes":0,"excludeProjects":["github.com/acme/*"]}`
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(home)
	if err != nil {
		t.Fatalf("a config from before the vault was removed must still load: %v", err)
	}
	if !cfg.IncludeThoughts || cfg.ToolResultMaxBytes != 2048 || len(cfg.ExcludeProjects) != 1 {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestLoadRejectsBrokenJSON(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(home); err == nil {
		t.Error("expected an error")
	}
}

func TestSaveRoundTripWithOwnerOnlyPermissions(t *testing.T) {
	home := filepath.Join(t.TempDir(), "lc")
	cfg := Default()
	cfg.LocalOnlyProjects = []string{"github.com/acme/**"}
	if err := Save(home, cfg); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(home, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v", info.Mode().Perm())
	}
	if dir, _ := os.Stat(home); dir.Mode().Perm() != 0o700 {
		t.Errorf("home mode = %v", dir.Mode().Perm())
	}
	got, err := Load(home)
	if err != nil || len(got.LocalOnlyProjects) != 1 || got.LocalOnlyProjects[0] != "github.com/acme/**" {
		t.Errorf("round trip = %+v err = %v", got, err)
	}
}

func TestEnsureDirsCreatesPrivateTree(t *testing.T) {
	home := filepath.Join(t.TempDir(), "lc")
	if err := EnsureDirs(home); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{ArtifactsDir(home), filepath.Join(home, "spool", "incoming"), filepath.Join(home, "bin")} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", dir, info, err)
		}
	}
}

func TestHomeHonoursEnvironment(t *testing.T) {
	t.Setenv("LC_HOME", "/custom/place")
	if got, _ := Home(); got != "/custom/place" {
		t.Errorf("Home() = %q", got)
	}
}

func TestLoadDeviceIsCreatedOnceAndPrivate(t *testing.T) {
	home := filepath.Join(t.TempDir(), "lc")
	first, err := LoadDevice(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ID) < 8 || first.ID[:4] != "dev_" || first.CreatedAt.IsZero() {
		t.Errorf("device = %+v", first)
	}
	info, err := os.Stat(filepath.Join(home, "device.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("device.json: %v %v", info, err)
	}
	again, err := LoadDevice(home)
	if err != nil || again.ID != first.ID {
		t.Errorf("the id must be stable: %+v vs %+v (%v)", again, first, err)
	}
	other, _ := LoadDevice(filepath.Join(t.TempDir(), "lc2"))
	if other.ID == first.ID {
		t.Error("different homes must get different ids")
	}
}

func TestLoadDeviceRejectsCorruptFile(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "device.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDevice(home); err == nil {
		t.Error("a corrupt device file must not silently become a new device")
	}
}

func TestIdleAfterDefault(t *testing.T) {
	if Default().IdleAfterMinutes != 10 {
		t.Errorf("default = %d", Default().IdleAfterMinutes)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"idleAfterMinutes":-5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := Load(home); cfg.IdleAfterMinutes != 10 {
		t.Errorf("invalid value should fall back: %d", cfg.IdleAfterMinutes)
	}
}
