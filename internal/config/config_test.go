package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadFrom_MissingFileDefaults(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	path := filepath.Join(t.TempDir(), "b2desktop", "config.json")

	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom returned error: %v", err)
	}
	if cfg.DatabaseURL != DefaultDatabaseURL {
		t.Fatalf("DatabaseURL = %q, want %q", cfg.DatabaseURL, DefaultDatabaseURL)
	}
	if cfg.MaxConcurrentTransfers != DefaultMaxConcurrent {
		t.Fatalf("MaxConcurrentTransfers = %d, want %d", cfg.MaxConcurrentTransfers, DefaultMaxConcurrent)
	}
}

func TestLoadFrom_Precedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	fileDSN := "postgres://fileuser:pass@db.internal:5432/b2?sslmode=require"
	if err := SaveTo(path, Config{DatabaseURL: fileDSN, MaxConcurrentTransfers: 4}); err != nil {
		t.Fatalf("SaveTo returned error: %v", err)
	}

	// File overrides default when env is unset.
	t.Setenv(EnvDatabaseURL, "")
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom returned error: %v", err)
	}
	if cfg.DatabaseURL != fileDSN {
		t.Fatalf("DatabaseURL = %q, want %q", cfg.DatabaseURL, fileDSN)
	}
	if cfg.MaxConcurrentTransfers != 4 {
		t.Fatalf("MaxConcurrentTransfers = %d, want 4", cfg.MaxConcurrentTransfers)
	}

	// Env var overrides config file.
	envDSN := "postgres://envuser:pass@localhost:5433/b2?sslmode=disable"
	t.Setenv(EnvDatabaseURL, envDSN)
	cfg, err = LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom returned error: %v", err)
	}
	if cfg.DatabaseURL != envDSN {
		t.Fatalf("DatabaseURL = %q, want %q", cfg.DatabaseURL, envDSN)
	}
}

func TestLoadFrom_ClampsConcurrency(t *testing.T) {
	t.Setenv(EnvDatabaseURL, "")
	tests := []struct {
		name string
		raw  string
		want int
	}{
		{"zero defaults to 2", `{"max_concurrent_transfers": 0}`, DefaultMaxConcurrent},
		{"negative clamps to 1", `{"max_concurrent_transfers": -3}`, MinMaxConcurrentTransfers},
		{"above max clamps to 5", `{"max_concurrent_transfers": 99}`, MaxMaxConcurrentTransfers},
		{"within range preserved", `{"max_concurrent_transfers": 3}`, 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			cfg, err := LoadFrom(path)
			if err != nil {
				t.Fatalf("LoadFrom returned error: %v", err)
			}
			if cfg.MaxConcurrentTransfers != tc.want {
				t.Fatalf("MaxConcurrentTransfers = %d, want %d", cfg.MaxConcurrentTransfers, tc.want)
			}
		})
	}
}

func TestSaveTo_Permissions0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	if err := SaveTo(path, Config{
		DatabaseURL:            "postgres://u:p@localhost:5432/db?sslmode=disable",
		MaxConcurrentTransfers: 10, // should clamp to 5
	}); err != nil {
		t.Fatalf("SaveTo returned error: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat returned error: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("file perm = %o, want 0600", perm)
		}
	}

	t.Setenv(EnvDatabaseURL, "")
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom returned error: %v", err)
	}
	if cfg.MaxConcurrentTransfers != MaxMaxConcurrentTransfers {
		t.Fatalf("saved MaxConcurrentTransfers = %d, want %d", cfg.MaxConcurrentTransfers, MaxMaxConcurrentTransfers)
	}
}
