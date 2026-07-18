package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tripab/hh/internal/protocol"
)

// AppConfig is the daemon configuration, read from <data-dir>/config.json
// (PLAN §7 polish). Missing file or fields fall back to defaults.
type AppConfig struct {
	WindowsS      []int   `json:"windowsS"`
	TickS         float64 `json:"tickS"`
	K             int     `json:"k"`
	RetentionDays int     `json:"retentionDays"`
}

func defaultConfig() AppConfig {
	return AppConfig{
		WindowsS:      []int{60, 300, 900},
		TickS:         2,
		K:             10,
		RetentionDays: 7,
	}
}

// DefaultDataDir is ~/Library/Application Support/hh on macOS; elsewhere
// (dev environments) ~/.local/share/hh.
func DefaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "hh")
	}
	return filepath.Join(home, ".local", "share", "hh")
}

// LoadConfig reads <dataDir>/config.json, applying defaults for anything
// unset and validating the result.
func LoadConfig(dataDir string) (AppConfig, error) {
	cfg := defaultConfig()
	b, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	// Overlay: only fields present in the file replace defaults.
	var file AppConfig
	if err := json.Unmarshal(b, &file); err != nil {
		return cfg, fmt.Errorf("config.json: %w", err)
	}
	if len(file.WindowsS) > 0 {
		cfg.WindowsS = file.WindowsS
	}
	if file.TickS > 0 {
		cfg.TickS = file.TickS
	}
	if file.K > 0 {
		cfg.K = file.K
	}
	if file.RetentionDays > 0 {
		cfg.RetentionDays = file.RetentionDays
	}
	if cfg.TickS < 1 || cfg.TickS > 5 {
		return cfg, fmt.Errorf("config.json: tickS %v out of range [1,5]", cfg.TickS)
	}
	for _, w := range cfg.WindowsS {
		if w <= 0 {
			return cfg, fmt.Errorf("config.json: windowsS entry %d must be positive", w)
		}
	}
	return cfg, nil
}

func (c AppConfig) Tick() time.Duration { return time.Duration(c.TickS * float64(time.Second)) }

func (c AppConfig) MaxWindow() time.Duration {
	m := 0
	for _, w := range c.WindowsS {
		if w > m {
			m = w
		}
	}
	return time.Duration(m) * time.Second
}

func (c AppConfig) Protocol() protocol.Config {
	return protocol.Config{WindowsS: c.WindowsS, TickS: c.TickS, K: c.K}
}

// SocketPath returns the daemon socket location within dataDir.
func SocketPath(dataDir string) string { return filepath.Join(dataDir, "hh.sock") }
