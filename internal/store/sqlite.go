package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"github.com/claudechen/rc_chenyang/internal/model"
)

type SQLiteStore struct {
	db *sql.DB
}

func OpenSQLite(path string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // serialize writes; SQLite single-writer
	s := &SQLiteStore{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLiteStore) Close() error { return s.db.Close() }

func (s *SQLiteStore) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS destinations (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	method TEXT NOT NULL,
	headers TEXT NOT NULL,
	auth TEXT NOT NULL,
	timeout_ms INTEGER NOT NULL,
	max_retries INTEGER NOT NULL,
	enabled INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notifications (
	id TEXT PRIMARY KEY,
	idempotency_key TEXT,
	destination_id TEXT NOT NULL,
	snapshot_url TEXT NOT NULL,
	snapshot_method TEXT NOT NULL,
	snapshot_headers TEXT NOT NULL,
	body BLOB,
	status TEXT NOT NULL,
	attempts INTEGER NOT NULL,
	max_retries INTEGER NOT NULL,
	next_attempt_at INTEGER NOT NULL,
	claimed_at INTEGER,
	last_error TEXT NOT NULL DEFAULT '',
	last_status_code INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	event_type TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_notif_idem ON notifications(idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notif_due ON notifications(status, next_attempt_at);
`)
	return err
}

func mustJSON(m map[string]string) string {
	if m == nil {
		m = map[string]string{}
	}
	b, err := json.Marshal(m)
	if err != nil {
		// map[string]string always marshals cleanly; a failure here is a programmer/runtime bug, not bad input.
		panic(fmt.Sprintf("mustJSON: marshal map[string]string: %v", err))
	}
	return string(b)
}

func parseJSON(s string) (map[string]string, error) {
	m := map[string]string{}
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *SQLiteStore) CreateDestination(ctx context.Context, d *model.Destination) error {
	now := time.Now().Unix()
	d.CreatedAt = time.Unix(now, 0)
	d.UpdatedAt = d.CreatedAt
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO destinations (id,name,url,method,headers,auth,timeout_ms,max_retries,enabled,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.Name, d.URL, d.Method, mustJSON(d.Headers), d.Auth, d.TimeoutMS, d.MaxRetries,
		boolToInt(d.Enabled), now, now)
	return err
}

func (s *SQLiteStore) GetDestination(ctx context.Context, id string) (*model.Destination, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id,name,url,method,headers,auth,timeout_ms,max_retries,enabled,created_at,updated_at
		 FROM destinations WHERE id = ?`, id)
	return scanDestination(row)
}

func (s *SQLiteStore) ListDestinations(ctx context.Context) ([]*model.Destination, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,name,url,method,headers,auth,timeout_ms,max_retries,enabled,created_at,updated_at
		 FROM destinations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Destination
	for rows.Next() {
		d, err := scanDestination(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateDestination(ctx context.Context, d *model.Destination) error {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`UPDATE destinations SET name=?,url=?,method=?,headers=?,auth=?,timeout_ms=?,max_retries=?,enabled=?,updated_at=?
		 WHERE id=?`,
		d.Name, d.URL, d.Method, mustJSON(d.Headers), d.Auth, d.TimeoutMS, d.MaxRetries,
		boolToInt(d.Enabled), now, d.ID)
	if err != nil {
		return err
	}
	return checkAffected(res)
}

func (s *SQLiteStore) DeleteDestination(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM destinations WHERE id=?`, id)
	if err != nil {
		return err
	}
	return checkAffected(res)
}

type scanner interface {
	Scan(dest ...any) error
}

func scanDestination(sc scanner) (*model.Destination, error) {
	var d model.Destination
	var headers string
	var enabled int
	var created, updated int64
	err := sc.Scan(&d.ID, &d.Name, &d.URL, &d.Method, &headers, &d.Auth,
		&d.TimeoutMS, &d.MaxRetries, &enabled, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Headers, err = parseJSON(headers)
	if err != nil {
		return nil, err
	}
	d.Enabled = enabled != 0
	d.CreatedAt = time.Unix(created, 0)
	d.UpdatedAt = time.Unix(updated, 0)
	return &d, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func checkAffected(res interface{ RowsAffected() (int64, error) }) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
