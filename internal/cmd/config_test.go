package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TickS != 2 || cfg.K != 10 || cfg.RetentionDays != 7 {
		t.Fatalf("defaults: %+v", cfg)
	}
	if cfg.MaxWindow() != 15*time.Minute || cfg.Tick() != 2*time.Second {
		t.Fatalf("derived: max=%v tick=%v", cfg.MaxWindow(), cfg.Tick())
	}
}

func TestLoadConfigOverlayAndValidation(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"tickS": 1, "windowsS": [30, 120]}`)
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TickS != 1 || cfg.MaxWindow() != 2*time.Minute || cfg.K != 10 {
		t.Fatalf("overlay: %+v", cfg)
	}

	write(`{"tickS": 0.1}`)
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("sub-second tick accepted")
	}
	write(`{"windowsS": [0]}`)
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("zero window accepted")
	}
	write(`{not json`)
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("bad json accepted")
	}
}
