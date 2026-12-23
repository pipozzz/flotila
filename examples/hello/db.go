package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// migrations run in order, each once; append, never edit one that shipped.
var migrations = []string{
	`CREATE TABLE messages (
		id           bigserial PRIMARY KEY,
		name         text NOT NULL,
		body         text NOT NULL,
		created_at   timestamptz NOT NULL DEFAULT now(),
		version      text NOT NULL DEFAULT '',
		instance     text NOT NULL DEFAULT '',
		processed_at timestamptz,
		processed_by text,
		reply        text
	)`,
	`CREATE INDEX messages_created_at ON messages (created_at)`,
}

type message struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Body        string     `json:"body"`
	CreatedAt   time.Time  `json:"created_at"`
	Version     string     `json:"version"`
	Instance    string     `json:"instance"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
	ProcessedBy *string    `json:"processed_by,omitempty"`
	Reply       *string    `json:"reply,omitempty"`
}

func openDB(ctx context.Context, url string) (*pgxpool.Pool, error) {
	if url == "" {
		return nil, errors.New("DATABASE_URL is empty: link a postgres database to the app")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	cfg.MaxConns = 8
	return pgxpool.NewWithConfig(ctx, cfg)
}

// runMigrate is the release command: flotila runs it once per new image,
// before the new version starts.
func runMigrate(ctx context.Context, cfg config) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	db, err := openDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	var ran int
	for try := 0; ; try++ { // the database may still be starting on a first deploy
		if ran, err = migrate(ctx, db); err == nil || try == 20 || ctx.Err() != nil {
			break
		}
		slog.Warn("migrate: database not ready, retrying", "err", err)
		time.Sleep(3 * time.Second)
	}
	if err != nil {
		return err
	}
	slog.Info("migrate: done", "applied", ran, "schema", len(migrations))
	return nil
}

func migrate(ctx context.Context, db *pgxpool.Pool) (int, error) {
	conn, err := db.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	// One migrator at a time, even if two releases overlap.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(424242)`); err != nil {
		return 0, err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(424242)`)
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return 0, err
	}
	var have int
	if err := conn.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&have); err != nil {
		return 0, err
	}
	ran := 0
	for i := have; i < len(migrations); i++ {
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, migrations[i]); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, i+1)
			return err
		})
		if err != nil {
			return ran, fmt.Errorf("migration %d: %w", i+1, err)
		}
		slog.Info("migrate: applied", "migration", i+1)
		ran++
	}
	return ran, nil
}

func insertMessage(ctx context.Context, db *pgxpool.Pool, cfg config, name, body string) (int64, error) {
	var id int64
	err := db.QueryRow(ctx, `INSERT INTO messages (name, body, version, instance) VALUES ($1, $2, $3, $4) RETURNING id`,
		name, body, cfg.Version, cfg.Instance).Scan(&id)
	return id, err
}

func listMessages(ctx context.Context, db *pgxpool.Pool, limit int) ([]message, int64, error) {
	rows, err := db.Query(ctx, `SELECT id, name, body, created_at, version, instance, processed_at, processed_by, reply
		FROM messages ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, 0, err
	}
	var out []message
	for rows.Next() {
		var m message
		if err := rows.Scan(&m.ID, &m.Name, &m.Body, &m.CreatedAt, &m.Version, &m.Instance, &m.ProcessedAt, &m.ProcessedBy, &m.Reply); err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total int64
	err = db.QueryRow(ctx, `SELECT count(*) FROM messages`).Scan(&total)
	return out, total, err
}

func (s pgStore) markProcessed(ctx context.Context, id int64, by, reply string) error {
	_, err := s.Exec(ctx, `UPDATE messages SET processed_at = now(), processed_by = $2, reply = $3 WHERE id = $1`, id, by, reply)
	return err
}

// dbConn is what the worker needs from the database (a fake in tests).
type dbConn interface {
	getMessage(ctx context.Context, id int64) (message, error)
	markProcessed(ctx context.Context, id int64, by, reply string) error
}

type pgStore struct{ *pgxpool.Pool }

func (s pgStore) getMessage(ctx context.Context, id int64) (message, error) {
	var m message
	err := s.QueryRow(ctx, `SELECT id, name, body, created_at, version, instance FROM messages WHERE id = $1`, id).
		Scan(&m.ID, &m.Name, &m.Body, &m.CreatedAt, &m.Version, &m.Instance)
	return m, err
}

// runCleanup is the cron job: it removes messages older than KEEP_FOR.
func runCleanup(ctx context.Context, cfg config) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	db, err := openDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	tag, err := db.Exec(ctx, `DELETE FROM messages WHERE created_at < $1`, time.Now().Add(-cfg.KeepFor))
	if err != nil {
		return err
	}
	slog.Info("cleanup: done", "removed", tag.RowsAffected(), "older_than", cfg.KeepFor.String())
	return nil
}
