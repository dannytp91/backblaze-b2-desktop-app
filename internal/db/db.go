package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var (
	// ErrNotConnected is returned by repository operations when PostgreSQL is unavailable.
	ErrNotConnected = errors.New("database not connected")
	// ErrNotFound is returned when a requested row does not exist.
	ErrNotFound = errors.New("record not found")
)

const (
	pingInterval = 15 * time.Second
	pingTimeout  = 5 * time.Second
)

// StatusInfo describes the current PostgreSQL connection state.
type StatusInfo struct {
	Connected bool   `json:"connected"`
	Status    string `json:"status"` // "connected" | "disconnected"
	Error     string `json:"error"`
}

// StatusHandler is invoked whenever the database connection state transitions.
type StatusHandler func(StatusInfo)

// ConnectedHook runs after a pool is installed and migrations succeed.
type ConnectedHook func(context.Context) error

// Store is a thread-safe holder for a pgxpool.Pool supporting degraded startup and live reconnection.
type Store struct {
	mu            sync.RWMutex
	pool          *pgxpool.Pool
	connected     bool
	lastErr       string
	hasEmitted    bool
	monitorCancel context.CancelFunc
	statusHandler StatusHandler
	onConnected   []ConnectedHook
}

// NewStore creates a disconnected Store.
func NewStore(onStatus StatusHandler) *Store {
	return &Store{
		statusHandler: onStatus,
	}
}

// OnConnected registers a hook executed whenever SwapPool successfully installs and migrates a pool.
func (s *Store) OnConnected(hook ConnectedHook) {
	if hook == nil {
		return
	}
	s.mu.Lock()
	s.onConnected = append(s.onConnected, hook)
	s.mu.Unlock()
}

// Connect opens a pgxpool for dsn, verifies connectivity, runs migrations, and installs it.
func (s *Store) Connect(ctx context.Context, dsn string) error {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		s.transition(false, err.Error())
		return fmt.Errorf("create pgx pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		s.transition(false, err.Error())
		return fmt.Errorf("ping postgres: %w", err)
	}
	return s.SwapPool(ctx, pool)
}

// SwapPool runs embedded migrations on pool, installs it atomically, runs OnConnected hooks,
// starts the 15s background Ping monitor, and emits db:status on transition.
func (s *Store) SwapPool(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return ErrNotConnected
	}
	if err := migratePool(ctx, pool); err != nil {
		pool.Close()
		s.transition(false, err.Error())
		return err
	}

	s.mu.Lock()
	oldPool := s.pool
	oldCancel := s.monitorCancel
	monitorCtx, cancel := context.WithCancel(context.Background())
	s.pool = pool
	s.monitorCancel = cancel
	hooks := append([]ConnectedHook(nil), s.onConnected...)
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldPool != nil {
		oldPool.Close()
	}

	for _, hook := range hooks {
		if err := hook(ctx); err != nil {
			slog.Warn("db onConnected hook failed", "error", err)
		}
	}

	s.transition(true, "")
	go s.monitorLoop(monitorCtx, pool)
	return nil
}

// Migrate runs pending embedded SQL migrations against the active pool.
func (s *Store) Migrate(ctx context.Context) error {
	pool, err := s.getPool()
	if err != nil {
		return err
	}
	return migratePool(ctx, pool)
}

// Status returns the current connection status snapshot.
func (s *Store) Status() StatusInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	status := "disconnected"
	if s.connected {
		status = "connected"
	}
	return StatusInfo{
		Connected: s.connected,
		Status:    status,
		Error:     s.lastErr,
	}
}

// Close stops the background ping monitor and closes any active pool.
func (s *Store) Close() {
	s.mu.Lock()
	cancel := s.monitorCancel
	pool := s.pool
	s.monitorCancel = nil
	s.pool = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if pool != nil {
		pool.Close()
	}
	s.transition(false, "")
}

// Accounts returns an AccountRepo backed by this Store.
func (s *Store) Accounts() *AccountRepo {
	return &AccountRepo{store: s}
}

// Transfers returns a TransferRepo backed by this Store.
func (s *Store) Transfers() *TransferRepo {
	return &TransferRepo{store: s}
}

// Search returns a SearchRepo backed by this Store.
func (s *Store) Search() *SearchRepo {
	return &SearchRepo{store: s}
}

func (s *Store) getPool() (*pgxpool.Pool, error) {
	s.mu.RLock()
	pool := s.pool
	s.mu.RUnlock()
	if pool == nil {
		return nil, ErrNotConnected
	}
	return pool, nil
}

func (s *Store) noteQueryError(err error) {
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		return
	}
	// PostgreSQL server errors (constraint violations, etc.) mean the connection is alive.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return
	}
	pool, poolErr := s.getPool()
	if poolErr != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if pingErr := pool.Ping(ctx); pingErr != nil {
		s.transition(false, pingErr.Error())
	}
}

func (s *Store) monitorLoop(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
			err := pool.Ping(pingCtx)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				s.transition(false, err.Error())
			} else {
				s.transition(true, "")
			}
		}
	}
}

func (s *Store) transition(connected bool, errMsg string) {
	s.mu.Lock()
	changed := !s.hasEmitted || s.connected != connected
	s.connected = connected
	s.lastErr = errMsg
	s.hasEmitted = true
	handler := s.statusHandler
	s.mu.Unlock()

	if !changed || handler == nil {
		return
	}
	status := "disconnected"
	if connected {
		status = "connected"
	}
	handler(StatusInfo{
		Connected: connected,
		Status:    status,
		Error:     errMsg,
	})
}

type migrationFile struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]migrationFile, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	var files []migrationFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			return nil, fmt.Errorf("invalid migration filename %q: missing version prefix", entry.Name())
		}
		ver, err := strconv.Atoi(prefix)
		if err != nil {
			return nil, fmt.Errorf("invalid migration version in %q: %w", entry.Name(), err)
		}
		raw, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", entry.Name(), err)
		}
		files = append(files, migrationFile{
			version: ver,
			name:    entry.Name(),
			sql:     string(raw),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].version < files[j].version })
	return files, nil
}

func migratePool(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`)
	if err != nil {
		return fmt.Errorf("bootstrap schema_migrations: %w", err)
	}

	files, err := loadMigrations()
	if err != nil {
		return err
	}

	rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("query applied migrations: %w", err)
	}
	applied := make(map[int]bool)
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return fmt.Errorf("scan migration version: %w", err)
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate applied migrations: %w", err)
	}
	rows.Close()

	for _, mf := range files {
		if applied[mf.version] {
			continue
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", mf.name, err)
		}
		if _, err := tx.Exec(ctx, mf.sql); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply migration %s: %w", mf.name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, mf.version); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record migration %s: %w", mf.name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %s: %w", mf.name, err)
		}
	}
	return nil
}

// Account represents a non-secret B2 account record in PostgreSQL.
type Account struct {
	ID            uuid.UUID
	Label         string
	KeyIDHint     string
	DefaultBucket string
	IsRestricted  bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// AccountRepo provides CRUD operations for the accounts table.
type AccountRepo struct {
	store *Store
}

func (r *AccountRepo) List(ctx context.Context) ([]Account, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT id, label, key_id_hint, COALESCE(default_bucket, ''), is_restricted, created_at, updated_at
		FROM accounts
		ORDER BY created_at ASC
	`)
	if err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	defer rows.Close()

	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Label, &a.KeyIDHint, &a.DefaultBucket, &a.IsRestricted, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	return out, nil
}

func (r *AccountRepo) Get(ctx context.Context, id uuid.UUID) (Account, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return Account{}, err
	}
	var a Account
	err = pool.QueryRow(ctx, `
		SELECT id, label, key_id_hint, COALESCE(default_bucket, ''), is_restricted, created_at, updated_at
		FROM accounts
		WHERE id = $1
	`, id).Scan(&a.ID, &a.Label, &a.KeyIDHint, &a.DefaultBucket, &a.IsRestricted, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		r.store.noteQueryError(err)
		return Account{}, err
	}
	return a, nil
}

func (r *AccountRepo) Insert(ctx context.Context, a Account) (Account, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return Account{}, err
	}
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	var bucket *string
	if a.DefaultBucket != "" {
		b := a.DefaultBucket
		bucket = &b
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO accounts (id, label, key_id_hint, default_bucket, is_restricted)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, label, key_id_hint, COALESCE(default_bucket, ''), is_restricted, created_at, updated_at
	`, a.ID, a.Label, a.KeyIDHint, bucket, a.IsRestricted).Scan(
		&a.ID, &a.Label, &a.KeyIDHint, &a.DefaultBucket, &a.IsRestricted, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		r.store.noteQueryError(err)
		return Account{}, err
	}
	return a, nil
}

func (r *AccountRepo) Update(ctx context.Context, a Account) (Account, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return Account{}, err
	}
	var bucket *string
	if a.DefaultBucket != "" {
		b := a.DefaultBucket
		bucket = &b
	}
	err = pool.QueryRow(ctx, `
		UPDATE accounts
		SET label = $2, key_id_hint = $3, default_bucket = $4, is_restricted = $5, updated_at = NOW()
		WHERE id = $1
		RETURNING id, label, key_id_hint, COALESCE(default_bucket, ''), is_restricted, created_at, updated_at
	`, a.ID, a.Label, a.KeyIDHint, bucket, a.IsRestricted).Scan(
		&a.ID, &a.Label, &a.KeyIDHint, &a.DefaultBucket, &a.IsRestricted, &a.CreatedAt, &a.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		r.store.noteQueryError(err)
		return Account{}, err
	}
	return a, nil
}

func (r *AccountRepo) Delete(ctx context.Context, id uuid.UUID) error {
	pool, err := r.store.getPool()
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, id)
	if err != nil {
		r.store.noteQueryError(err)
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Transfer represents a persisted upload or download record.
type Transfer struct {
	ID               uuid.UUID
	AccountID        uuid.UUID
	Direction        string
	BucketName       string
	ObjectKey        string
	LocalPath        string
	SizeBytes        int64
	BytesTransferred int64
	Status           string
	ErrorMessage     string
	StartedAt        time.Time
	FinishedAt       *time.Time
}

// TransferRepo provides persistence operations for the transfers table.
type TransferRepo struct {
	store *Store
}

func (r *TransferRepo) Insert(ctx context.Context, t Transfer) (Transfer, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return Transfer{}, err
	}
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	if t.Status == "" {
		t.Status = "pending"
	}
	var errMsg *string
	if t.ErrorMessage != "" {
		m := t.ErrorMessage
		errMsg = &m
	}
	err = pool.QueryRow(ctx, `
		INSERT INTO transfers (
			id, account_id, direction, bucket_name, object_key, local_path,
			size_bytes, bytes_transferred, status, error_message, finished_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING id, account_id, direction, bucket_name, object_key, local_path,
			size_bytes, bytes_transferred, status, COALESCE(error_message, ''), started_at, finished_at
	`, t.ID, t.AccountID, t.Direction, t.BucketName, t.ObjectKey, t.LocalPath,
		t.SizeBytes, t.BytesTransferred, t.Status, errMsg, t.FinishedAt,
	).Scan(
		&t.ID, &t.AccountID, &t.Direction, &t.BucketName, &t.ObjectKey, &t.LocalPath,
		&t.SizeBytes, &t.BytesTransferred, &t.Status, &t.ErrorMessage, &t.StartedAt, &t.FinishedAt,
	)
	if err != nil {
		r.store.noteQueryError(err)
		return Transfer{}, err
	}
	return t, nil
}

func (r *TransferRepo) MarkTerminal(ctx context.Context, id uuid.UUID, status string, bytesTransferred int64, errMsg string) error {
	pool, err := r.store.getPool()
	if err != nil {
		return err
	}
	var msgPtr *string
	if errMsg != "" {
		msgPtr = &errMsg
	}
	tag, err := pool.Exec(ctx, `
		UPDATE transfers
		SET status = $2, bytes_transferred = $3, error_message = $4, finished_at = NOW()
		WHERE id = $1
	`, id, status, bytesTransferred, msgPtr)
	if err != nil {
		r.store.noteQueryError(err)
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkStaleFailed transitions any pending or active transfers to failed with the given reason.
func (r *TransferRepo) MarkStaleFailed(ctx context.Context, reason string) (int64, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return 0, err
	}
	if reason == "" {
		reason = "interrupted by application shutdown"
	}
	tag, err := pool.Exec(ctx, `
		UPDATE transfers
		SET status = 'failed', error_message = $1, finished_at = NOW()
		WHERE status IN ('pending', 'active')
	`, reason)
	if err != nil {
		r.store.noteQueryError(err)
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (r *TransferRepo) ListByAccount(ctx context.Context, accountID uuid.UUID, limit int) ([]Transfer, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := pool.Query(ctx, `
		SELECT id, account_id, direction, bucket_name, object_key, local_path,
			size_bytes, bytes_transferred, status, COALESCE(error_message, ''), started_at, finished_at
		FROM transfers
		WHERE account_id = $1
		ORDER BY started_at DESC
		LIMIT $2
	`, accountID, limit)
	if err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	defer rows.Close()

	var out []Transfer
	for rows.Next() {
		var t Transfer
		if err := rows.Scan(
			&t.ID, &t.AccountID, &t.Direction, &t.BucketName, &t.ObjectKey, &t.LocalPath,
			&t.SizeBytes, &t.BytesTransferred, &t.Status, &t.ErrorMessage, &t.StartedAt, &t.FinishedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	return out, nil
}
