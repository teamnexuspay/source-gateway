// SPDX-License-Identifier: Apache-2.0

package operationalstore

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store holds only operational data outside the Fabric ledger.
type Store interface {
	Ping(context.Context) error
	Get(context.Context, string, string, bool) ([]byte, bool, error)
	Put(context.Context, string, string, bool, []byte) error
	Delete(context.Context, string, string, bool) error
	LoadCheckpoint(context.Context, string) (uint64, string, error)
	SaveCheckpoint(context.Context, string, uint64, string) error
	Close()
}

// Open selects memory for local/mock and YSQL for demo/prod.
func Open(ctx context.Context, profile string) (Store, error) {
	switch profile {
	case "local", "mock":
		return NewMemory(), nil
	case "demo", "prod":
		return openYSQL(ctx)
	default:
		return nil, fmt.Errorf("unsupported NEXUSPAY_PROFILE %q", profile)
	}
}

func openYSQL(ctx context.Context) (Store, error) {
	dsn := os.Getenv("DB_URL")
	user := os.Getenv("DB_USERNAME")
	password := os.Getenv("DB_PASSWORD")
	if dsn == "" || user == "" || password == "" {
		return nil, errors.New("DB_URL, DB_USERNAME and DB_PASSWORD are required for demo and prod")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse DB_URL: %w", err)
	}
	cfg.ConnConfig.User = user
	cfg.ConnConfig.Password = password
	cfg.MaxConnLifetime = 30 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect to YSQL: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping YSQL: %w", err)
	}
	s := &ysqlStore{pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

type memoryStore struct {
	mu   sync.RWMutex
	data map[string][]byte
}

func NewMemory() Store { return &memoryStore{data: make(map[string][]byte)} }

func (m *memoryStore) Ping(context.Context) error { return nil }
func (m *memoryStore) Close()                     {}

func scopedKey(kind, key string, demo bool) string {
	mode := "live"
	if demo {
		mode = "demo"
	}
	return mode + "\x00" + kind + "\x00" + key
}

func (m *memoryStore) Get(_ context.Context, kind, key string, demo bool) ([]byte, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, ok := m.data[scopedKey(kind, key, demo)]
	return append([]byte(nil), value...), ok, nil
}

func (m *memoryStore) Put(_ context.Context, kind, key string, demo bool, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[scopedKey(kind, key, demo)] = append([]byte(nil), value...)
	return nil
}

func (m *memoryStore) Delete(_ context.Context, kind, key string, demo bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, scopedKey(kind, key, demo))
	return nil
}

type checkpoint struct {
	BlockNumber   uint64 `json:"blockNumber"`
	TransactionID string `json:"transactionId"`
}

func (m *memoryStore) LoadCheckpoint(_ context.Context, name string) (uint64, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	data, ok := m.data[scopedKey("checkpoint", name, false)]
	if !ok {
		return 0, "", nil
	}
	var value checkpoint
	if err := json.Unmarshal(data, &value); err != nil {
		return 0, "", err
	}
	return value.BlockNumber, value.TransactionID, nil
}

func (m *memoryStore) SaveCheckpoint(_ context.Context, name string, block uint64, txID string) error {
	value, err := json.Marshal(checkpoint{BlockNumber: block, TransactionID: txID})
	if err != nil {
		return err
	}
	return m.Put(context.Background(), "checkpoint", name, false, value)
}

type ysqlStore struct{ pool *pgxpool.Pool }

func (s *ysqlStore) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }
func (s *ysqlStore) Close()                         { s.pool.Close() }

func (s *ysqlStore) migrate(ctx context.Context) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin YSQL migrations: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS nexuspay_schema_migrations (
		version BIGINT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("create migration table: %w", err)
	}
	var applied bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM nexuspay_schema_migrations WHERE version = 1)").Scan(&applied); err != nil {
		return fmt.Errorf("read migration version: %w", err)
	}
	if !applied {
		sql, err := migrations.ReadFile("migrations/001_operational_state.sql")
		if err != nil {
			return fmt.Errorf("read YSQL migration: %w", err)
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			return fmt.Errorf("apply YSQL migration: %w", err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO nexuspay_schema_migrations (version) VALUES (1) ON CONFLICT (version) DO NOTHING"); err != nil {
			return fmt.Errorf("record YSQL migration: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit YSQL migration: %w", err)
	}
	return nil
}

func (s *ysqlStore) Get(ctx context.Context, kind, key string, demo bool) ([]byte, bool, error) {
	var value []byte
	err := s.pool.QueryRow(ctx, `SELECT payload FROM nexuspay_operational_state
		WHERE kind = $1 AND state_key = $2 AND demo = $3`, kind, key, demo).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (s *ysqlStore) Put(ctx context.Context, kind, key string, demo bool, value []byte) error {
	if strings.TrimSpace(kind) == "" || strings.TrimSpace(key) == "" {
		return errors.New("kind and key must not be empty")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO nexuspay_operational_state (kind, state_key, demo, payload)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind, state_key, demo) DO UPDATE SET payload = EXCLUDED.payload, updated_at = now()`,
		kind, key, demo, value)
	return err
}

func (s *ysqlStore) Delete(ctx context.Context, kind, key string, demo bool) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM nexuspay_operational_state
		WHERE kind = $1 AND state_key = $2 AND demo = $3`, kind, key, demo)
	return err
}

func (s *ysqlStore) LoadCheckpoint(ctx context.Context, name string) (uint64, string, error) {
	data, found, err := s.Get(ctx, "checkpoint", name, false)
	if err != nil || !found {
		return 0, "", err
	}
	var value checkpoint
	if err := json.Unmarshal(data, &value); err != nil {
		return 0, "", fmt.Errorf("decode event checkpoint %q: %w", name, err)
	}
	return value.BlockNumber, value.TransactionID, nil
}

func (s *ysqlStore) SaveCheckpoint(ctx context.Context, name string, block uint64, txID string) error {
	value, err := json.Marshal(checkpoint{BlockNumber: block, TransactionID: txID})
	if err != nil {
		return err
	}
	return s.Put(ctx, "checkpoint", name, false, value)
}
