// Package config resolves the application identity and runtime locations.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Application identity. `make init-project` rewrites these values.
const (
	AppName    = "FastBuild"
	Slug       = "fastbuild-desktop"
	Identifier = "dev.fastagi.fastbuild"
	Version    = "0.1.0"
)

const defaultPort = 47615

// Config is the process configuration.
type Config struct {
	DataDir string
	// Port is the loopback port of the local server. Zero picks a free port.
	Port int
}

// Load reads the configuration and creates the data directory.
func Load() (Config, error) {
	cfg := Config{DataDir: os.Getenv("FASTBUILD_DESKTOP_DATA_DIR"), Port: defaultPort}
	if cfg.DataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return Config{}, fmt.Errorf("find the user config directory: %w", err)
		}
		cfg.DataDir = filepath.Join(base, Slug)
	}
	if raw := os.Getenv("FASTBUILD_DESKTOP_PORT"); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 0 || port > 65535 {
			return Config{}, fmt.Errorf("FASTBUILD_DESKTOP_PORT must be between 0 and 65535, got %q", raw)
		}
		cfg.Port = port
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return Config{}, fmt.Errorf("create the data directory: %w", err)
	}
	return cfg, nil
}
