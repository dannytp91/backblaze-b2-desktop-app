package b2svc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"b2desktop/internal/config"
	"b2desktop/internal/db"

	"github.com/jackc/pgx/v5/pgxpool"
)

const dbConnectTimeout = 10 * time.Second

// DbStatusDTO is exposed to the frontend and matches the db:status event payload.
type DbStatusDTO struct {
	Connected bool   `json:"connected"`
	Status    string `json:"status"`
	Error     string `json:"error"`
}

// DbService manages PostgreSQL connection status, testing, and live setup/reconnection.
type DbService struct {
	store      *db.Store
	configPath string
}

// NewDbService creates a DbService. If configPath is empty, config.DefaultPath() is used.
func NewDbService(store *db.Store, configPath string) *DbService {
	return &DbService{
		store:      store,
		configPath: configPath,
	}
}

// Status returns the current PostgreSQL connection state.
func (s *DbService) Status() DbStatusDTO {
	st := s.store.Status()
	return DbStatusDTO{
		Connected: st.Connected,
		Status:    st.Status,
		Error:     st.Error,
	}
}

// CurrentDSN returns the currently configured PostgreSQL DSN (for pre-filling DbSetupView).
func (s *DbService) CurrentDSN() string {
	cfg, err := s.loadConfig()
	if err != nil {
		return config.DefaultDatabaseURL
	}
	return cfg.DatabaseURL
}

// TestConnection validates connectivity to dsn without altering active pool or config.json.
func (s *DbService) TestConnection(dsn string) error {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return errors.New("database URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbConnectTimeout)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("invalid database URL: %w", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("failed to connect to PostgreSQL: %w", err)
	}
	return nil
}

// ConnectAndSave connects to dsn, runs migrations and OnConnected hooks, emits db:status,
// and persists dsn to config.json (0600) only if connection succeeds.
func (s *DbService) ConnectAndSave(dsn string) error {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return errors.New("database URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), dbConnectTimeout)
	defer cancel()

	if err := s.store.Connect(ctx, dsn); err != nil {
		return err
	}

	cfg, err := s.loadConfig()
	if err != nil {
		cfg = config.Config{MaxConcurrentTransfers: config.DefaultMaxConcurrent}
	}
	cfg.DatabaseURL = dsn
	if err := s.saveConfig(cfg); err != nil {
		return fmt.Errorf("connected to database, but failed to save config: %w", err)
	}
	return nil
}

func (s *DbService) loadConfig() (config.Config, error) {
	if s.configPath != "" {
		return config.LoadFrom(s.configPath)
	}
	return config.Load()
}

func (s *DbService) saveConfig(cfg config.Config) error {
	if s.configPath != "" {
		return config.SaveTo(s.configPath, cfg)
	}
	return config.Save(cfg)
}
