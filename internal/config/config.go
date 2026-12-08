package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	EnvDatabaseURL              = "B2DESKTOP_DATABASE_URL"
	DefaultDatabaseURL          = "postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable"
	DefaultMaxConcurrent        = 2
	MinMaxConcurrentTransfers   = 1
	MaxMaxConcurrentTransfers   = 5
	configDirName               = "b2desktop"
	configFileName              = "config.json"
	configDirMode               = 0o700
	configFileMode              = 0o600
)

// Config holds non-secret app settings and optional local PostgreSQL DSN.
type Config struct {
	DatabaseURL            string `json:"database_url"`
	MaxConcurrentTransfers int    `json:"max_concurrent_transfers"`
}

// DefaultPath returns the OS user config path for b2desktop/config.json.
func DefaultPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(base, configDirName, configFileName), nil
}

// Load reads configuration from the default config.json path and applies env/defaults.
func Load() (Config, error) {
	path, err := DefaultPath()
	if err != nil {
		return Config{}, err
	}
	return LoadFrom(path)
}

// LoadFrom reads configuration from path, applying env precedence and defaults.
func LoadFrom(path string) (Config, error) {
	cfg := Config{
		DatabaseURL:            DefaultDatabaseURL,
		MaxConcurrentTransfers: DefaultMaxConcurrent,
	}

	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	if err == nil && len(strings.TrimSpace(string(data))) > 0 {
		var fileCfg Config
		if err := json.Unmarshal(data, &fileCfg); err != nil {
			return Config{}, fmt.Errorf("parse config %s: %w", path, err)
		}
		if dsn := strings.TrimSpace(fileCfg.DatabaseURL); dsn != "" {
			cfg.DatabaseURL = dsn
		}
		if fileCfg.MaxConcurrentTransfers != 0 {
			cfg.MaxConcurrentTransfers = fileCfg.MaxConcurrentTransfers
		}
	}

	if envDSN := strings.TrimSpace(os.Getenv(EnvDatabaseURL)); envDSN != "" {
		cfg.DatabaseURL = envDSN
	}

	cfg.MaxConcurrentTransfers = clampMaxConcurrent(cfg.MaxConcurrentTransfers)
	return cfg, nil
}

// Save writes cfg to the default config.json path with 0600 permissions.
func Save(cfg Config) error {
	path, err := DefaultPath()
	if err != nil {
		return err
	}
	return SaveTo(path, cfg)
}

// SaveTo writes cfg to path with 0600 file permissions (creating parent dirs with 0700).
func SaveTo(path string, cfg Config) error {
	cfg.DatabaseURL = strings.TrimSpace(cfg.DatabaseURL)
	if cfg.DatabaseURL == "" {
		cfg.DatabaseURL = DefaultDatabaseURL
	}
	cfg.MaxConcurrentTransfers = clampMaxConcurrent(cfg.MaxConcurrentTransfers)

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, configDirMode); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	// Write atomically in the same directory so partial writes cannot corrupt config.json.
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(configFileMode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace config %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func clampMaxConcurrent(v int) int {
	if v == 0 {
		return DefaultMaxConcurrent
	}
	if v < MinMaxConcurrentTransfers {
		return MinMaxConcurrentTransfers
	}
	if v > MaxMaxConcurrentTransfers {
		return MaxMaxConcurrentTransfers
	}
	return v
}
