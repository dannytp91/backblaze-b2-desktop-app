package b2svc

import (
	"path/filepath"
	"sync"
	"testing"

	"b2desktop/internal/config"
	"b2desktop/internal/db"
)

func TestDbService_FailedConnectPreservesConfigAndEmitsDisconnected(t *testing.T) {
	t.Setenv(config.EnvDatabaseURL, "")
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	originalDSN := "postgres://orig:pass@localhost:5432/orig?sslmode=disable"
	if err := config.SaveTo(cfgPath, config.Config{
		DatabaseURL:            originalDSN,
		MaxConcurrentTransfers: 4,
	}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	var mu sync.Mutex
	var events []db.StatusInfo
	store := db.NewStore(func(st db.StatusInfo) {
		mu.Lock()
		events = append(events, st)
		mu.Unlock()
	})
	svc := NewDbService(store, cfgPath)

	badDSN := "postgres://bad:bad@127.0.0.1:1/nope?sslmode=disable&connect_timeout=1"
	if err := svc.TestConnection(badDSN); err == nil {
		t.Fatal("expected TestConnection to fail on unreachable port")
	}
	if err := svc.ConnectAndSave(badDSN); err == nil {
		t.Fatal("expected ConnectAndSave to fail on unreachable port")
	}

	// Existing config.json must remain untouched.
	gotCfg, err := config.LoadFrom(cfgPath)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if gotCfg.DatabaseURL != originalDSN || gotCfg.MaxConcurrentTransfers != 4 {
		t.Fatalf("config mutated on failure: got %+v", gotCfg)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 || events[len(events)-1].Status != "disconnected" {
		t.Fatalf("expected disconnected status event, got %+v", events)
	}
	if st := svc.Status(); st.Connected || st.Status != "disconnected" {
		t.Fatalf("Status() = %+v, want disconnected", st)
	}
}
