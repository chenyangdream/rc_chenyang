# Notification Relay Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a Go service that accepts notification requests referencing a registered destination and reliably delivers them to external vendor APIs with at-least-once semantics.

**Architecture:** A registered-destination relay. Business callers submit `destination_id + body`; the service resolves the destination from an admin-managed registry, snapshots the target, persists the notification in a SQLite-backed durable queue, and an in-process worker pool delivers it with retry/backoff and dead-lettering. Open-proxy/SSRF risk is removed at the API surface (no free-form URL) plus SSRF guards at registration and delivery.

**Tech Stack:** Go 1.22, `net/http` (stdlib), `modernc.org/sqlite` (pure-Go SQLite driver, no cgo), `github.com/google/uuid`. Standard `testing` + `httptest`.

## Global Constraints

- Go module path: `github.com/claudechen/rc_chenyang` (relay service).
- Go version floor: 1.22.
- SQLite driver: `modernc.org/sqlite` (driver name registered as `"sqlite"`). No cgo.
- Delivery semantics: at-least-once. Never silently drop a task; exhausted/permanent failures go to `dead`.
- HTTP client MUST NOT follow redirects.
- Business callers authenticate with `X-API-Key`; destination admin endpoints authenticate with a separate `X-Admin-Token`.
- Status values are exactly: `pending`, `in_flight`, `succeeded`, `dead`.
- All times stored as RFC3339 / Unix; compare in UTC.

---

### Task 1: Project scaffold and configuration

**Files:**
- Create: `go.mod`
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `retry.BackoffConfig` is defined in Task 2, but to avoid a forward dependency, `config.Config` holds primitive backoff fields (`BackoffBase time.Duration`, `BackoffFactor float64`, `BackoffCap time.Duration`) and Task 6 maps them into `retry.BackoffConfig`.
  - `func config.Load() (*Config, error)` reads env vars with defaults.
  - `type Config struct` with fields: `Addr string`, `DBPath string`, `Workers int`, `PollInterval time.Duration`, `LeaseTimeout time.Duration`, `DefaultTimeout time.Duration`, `DefaultMaxRetries int`, `BackoffBase time.Duration`, `BackoffFactor float64`, `BackoffCap time.Duration`, `APIKeys map[string]bool`, `AdminToken string`.

- [ ] **Step 1: Initialize the module and add dependencies**

Run:
```bash
cd /Users/chenyang/source/rc_chenyang
go mod init github.com/claudechen/rc_chenyang
go get modernc.org/sqlite@latest
go get github.com/google/uuid@latest
```
Expected: `go.mod` and `go.sum` created with the two dependencies.

- [ ] **Step 2: Write the failing test**

Create `internal/config/config_test.go`:
```go
package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("RELAY_API_KEYS", "k1,k2")
	t.Setenv("RELAY_ADMIN_TOKEN", "admin-secret")

	c, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Addr != ":8080" {
		t.Errorf("Addr = %q, want :8080", c.Addr)
	}
	if c.Workers != 4 {
		t.Errorf("Workers = %d, want 4", c.Workers)
	}
	if c.PollInterval != 500*time.Millisecond {
		t.Errorf("PollInterval = %v, want 500ms", c.PollInterval)
	}
	if !c.APIKeys["k1"] || !c.APIKeys["k2"] {
		t.Errorf("APIKeys = %v, want k1,k2", c.APIKeys)
	}
	if c.AdminToken != "admin-secret" {
		t.Errorf("AdminToken = %q", c.AdminToken)
	}
}

func TestLoadRequiresAdminToken(t *testing.T) {
	t.Setenv("RELAY_API_KEYS", "k1")
	t.Setenv("RELAY_ADMIN_TOKEN", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when admin token missing")
	}
}
```

- [ ] **Step 3: Run test to verify it fails**

Run: `go test ./internal/config/ -run TestLoad -v`
Expected: build failure / FAIL (`Load` undefined).

- [ ] **Step 4: Write minimal implementation**

Create `internal/config/config.go`:
```go
package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr              string
	DBPath            string
	Workers           int
	PollInterval      time.Duration
	LeaseTimeout      time.Duration
	DefaultTimeout    time.Duration
	DefaultMaxRetries int
	BackoffBase       time.Duration
	BackoffFactor     float64
	BackoffCap        time.Duration
	APIKeys           map[string]bool
	AdminToken        string
}

func Load() (*Config, error) {
	c := &Config{
		Addr:              env("RELAY_ADDR", ":8080"),
		DBPath:            env("RELAY_DB_PATH", "relay.db"),
		Workers:           envInt("RELAY_WORKERS", 4),
		PollInterval:      envDur("RELAY_POLL_INTERVAL", 500*time.Millisecond),
		LeaseTimeout:      envDur("RELAY_LEASE_TIMEOUT", 30*time.Second),
		DefaultTimeout:    envDur("RELAY_DELIVER_TIMEOUT", 10*time.Second),
		DefaultMaxRetries: envInt("RELAY_MAX_RETRIES", 8),
		BackoffBase:       envDur("RELAY_BACKOFF_BASE", time.Second),
		BackoffFactor:     envFloat("RELAY_BACKOFF_FACTOR", 2.0),
		BackoffCap:        envDur("RELAY_BACKOFF_CAP", 5*time.Minute),
		AdminToken:        os.Getenv("RELAY_ADMIN_TOKEN"),
	}
	c.APIKeys = map[string]bool{}
	for _, k := range strings.Split(os.Getenv("RELAY_API_KEYS"), ",") {
		if k = strings.TrimSpace(k); k != "" {
			c.APIKeys[k] = true
		}
	}
	if c.AdminToken == "" {
		return nil, errors.New("RELAY_ADMIN_TOKEN is required")
	}
	return c, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v := os.Getenv(k); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func envDur(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
```

- [ ] **Step 5: Run test to verify it passes**

Run: `go test ./internal/config/ -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/config/
git commit -m "feat: project scaffold and config loader"
```

---

### Task 2: Failure classification and backoff

**Files:**
- Create: `internal/retry/retry.go`
- Test: `internal/retry/retry_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `type Outcome int` with `OutcomeSuccess`, `OutcomeRetry`, `OutcomePermanent`.
  - `func Classify(statusCode int, err error) Outcome` — `err != nil` ⇒ Retry; 2xx ⇒ Success; 408/429/5xx ⇒ Retry; all other (incl. 3xx and other 4xx) ⇒ Permanent.
  - `type BackoffConfig struct { Base time.Duration; Factor float64; Cap time.Duration }`.
  - `func Backoff(attempts int, cfg BackoffConfig, jitter func() float64) time.Duration` — `min(Base*Factor^attempts, Cap)` then add `jitter()` fraction (0..1) of the computed delay. `attempts` is the count of prior attempts (0-based).

- [ ] **Step 1: Write the failing test**

Create `internal/retry/retry_test.go`:
```go
package retry

import (
	"errors"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		code int
		err  error
		want Outcome
	}{
		{"network error", 0, errors.New("dial tcp"), OutcomeRetry},
		{"200", 200, nil, OutcomeSuccess},
		{"201", 201, nil, OutcomeSuccess},
		{"400", 400, nil, OutcomePermanent},
		{"404", 404, nil, OutcomePermanent},
		{"408", 408, nil, OutcomeRetry},
		{"429", 429, nil, OutcomeRetry},
		{"500", 500, nil, OutcomeRetry},
		{"503", 503, nil, OutcomeRetry},
		{"302 redirect", 302, nil, OutcomePermanent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Classify(c.code, c.err); got != c.want {
				t.Errorf("Classify(%d,%v) = %v, want %v", c.code, c.err, got, c.want)
			}
		})
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	cfg := BackoffConfig{Base: time.Second, Factor: 2, Cap: 10 * time.Second}
	zero := func() float64 { return 0 }
	if d := Backoff(0, cfg, zero); d != time.Second {
		t.Errorf("attempt0 = %v, want 1s", d)
	}
	if d := Backoff(2, cfg, zero); d != 4*time.Second {
		t.Errorf("attempt2 = %v, want 4s", d)
	}
	if d := Backoff(10, cfg, zero); d != 10*time.Second {
		t.Errorf("attempt10 = %v, want capped 10s", d)
	}
}

func TestBackoffJitterAdds(t *testing.T) {
	cfg := BackoffConfig{Base: time.Second, Factor: 2, Cap: time.Hour}
	half := func() float64 { return 0.5 }
	// base delay for attempt 1 = 2s, +50% jitter = 3s
	if d := Backoff(1, cfg, half); d != 3*time.Second {
		t.Errorf("jittered = %v, want 3s", d)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/retry/ -v`
Expected: build failure (`Classify`, `Backoff` undefined).

- [ ] **Step 3: Write minimal implementation**

Create `internal/retry/retry.go`:
```go
package retry

import (
	"math"
	"time"
)

type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeRetry
	OutcomePermanent
)

func Classify(statusCode int, err error) Outcome {
	if err != nil {
		return OutcomeRetry
	}
	switch {
	case statusCode >= 200 && statusCode < 300:
		return OutcomeSuccess
	case statusCode == 408 || statusCode == 429:
		return OutcomeRetry
	case statusCode >= 500:
		return OutcomeRetry
	default:
		return OutcomePermanent
	}
}

type BackoffConfig struct {
	Base   time.Duration
	Factor float64
	Cap    time.Duration
}

// Backoff returns the delay before the next attempt. attempts is the count of
// prior attempts (0 = first retry). jitter returns a fraction in [0,1).
func Backoff(attempts int, cfg BackoffConfig, jitter func() float64) time.Duration {
	delay := float64(cfg.Base) * math.Pow(cfg.Factor, float64(attempts))
	if delay > float64(cfg.Cap) {
		delay = float64(cfg.Cap)
	}
	delay += delay * jitter()
	return time.Duration(delay)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/retry/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/retry/
git commit -m "feat: failure classification and exponential backoff"
```

---

### Task 3: SSRF / destination URL validation

**Files:**
- Create: `internal/security/ssrf.go`
- Test: `internal/security/ssrf_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `type Validator struct { Resolve func(host string) ([]net.IP, error); AllowHTTP bool }`.
  - `func NewValidator() *Validator` — default `Resolve = net.LookupIP`, `AllowHTTP = true`.
  - `func (v *Validator) ValidateURL(rawURL string) error` — scheme must be `https` (or `http` if `AllowHTTP`); host must resolve only to public IPs (reject private, loopback, link-local, unspecified, multicast).

- [ ] **Step 1: Write the failing test**

Create `internal/security/ssrf_test.go`:
```go
package security

import (
	"net"
	"testing"
)

func newTestValidator(ips map[string][]string) *Validator {
	v := NewValidator()
	v.Resolve = func(host string) ([]net.IP, error) {
		var out []net.IP
		for _, s := range ips[host] {
			out = append(out, net.ParseIP(s))
		}
		return out, nil
	}
	return v
}

func TestValidateURL(t *testing.T) {
	v := newTestValidator(map[string][]string{
		"vendor.example.com": {"93.184.216.34"},
		"evil.example.com":   {"10.0.0.5"},
		"meta.example.com":   {"169.254.169.254"},
	})
	cases := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"public https", "https://vendor.example.com/webhook", false},
		{"private ip via dns", "https://evil.example.com/x", true},
		{"metadata ip", "https://meta.example.com/x", true},
		{"loopback literal", "https://127.0.0.1/x", true},
		{"private literal", "https://10.1.2.3/x", true},
		{"bad scheme", "file:///etc/passwd", true},
		{"no host", "https:///x", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := v.ValidateURL(c.url)
			if (err != nil) != c.wantErr {
				t.Errorf("ValidateURL(%q) err=%v, wantErr=%v", c.url, err, c.wantErr)
			}
		})
	}
}

func TestValidateURLLiteralPublicIP(t *testing.T) {
	v := NewValidator()
	if err := v.ValidateURL("https://93.184.216.34/x"); err != nil {
		t.Errorf("public literal IP should pass: %v", err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/security/ -v`
Expected: build failure (`NewValidator`, `Validator` undefined).

- [ ] **Step 3: Write minimal implementation**

Create `internal/security/ssrf.go`:
```go
package security

import (
	"fmt"
	"net"
	"net/url"
)

type Validator struct {
	Resolve   func(host string) ([]net.IP, error)
	AllowHTTP bool
}

func NewValidator() *Validator {
	return &Validator{Resolve: net.LookupIP, AllowHTTP: true}
}

func (v *Validator) ValidateURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse url: %w", err)
	}
	if u.Scheme != "https" && !(v.AllowHTTP && u.Scheme == "http") {
		return fmt.Errorf("scheme %q not allowed", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("missing host")
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		ips, err = v.Resolve(host)
		if err != nil {
			return fmt.Errorf("resolve %q: %w", host, err)
		}
		if len(ips) == 0 {
			return fmt.Errorf("no addresses for %q", host)
		}
	}
	for _, ip := range ips {
		if !isPublic(ip) {
			return fmt.Errorf("resolves to non-public address %s", ip)
		}
	}
	return nil
}

func isPublic(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	return true
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/security/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/security/
git commit -m "feat: SSRF destination URL validation"
```

---

### Task 4: Models, store interface, schema, and destination CRUD

**Files:**
- Create: `internal/model/model.go`
- Create: `internal/store/store.go`
- Create: `internal/store/sqlite.go`
- Test: `internal/store/destination_test.go`

**Interfaces:**
- Consumes: `model` types.
- Produces:
  - `model.Status` (`StatusPending`/`StatusInFlight`/`StatusSucceeded`/`StatusDead`), `model.Destination`, `model.Notification` (full struct per spec §5).
  - `store.Store` interface (full method set below; notification-queue methods implemented in Task 5).
  - `func store.OpenSQLite(path string) (*SQLiteStore, error)` returning a `*SQLiteStore` that satisfies `Store`; constructor runs migrations.
  - Destination methods: `CreateDestination`, `GetDestination`, `ListDestinations`, `UpdateDestination`, `DeleteDestination`.
  - `store.ErrNotFound` sentinel error.

- [ ] **Step 1: Write the model**

Create `internal/model/model.go`:
```go
package model

import "time"

type Status string

const (
	StatusPending   Status = "pending"
	StatusInFlight  Status = "in_flight"
	StatusSucceeded Status = "succeeded"
	StatusDead      Status = "dead"
)

type Destination struct {
	ID         string
	Name       string
	URL        string
	Method     string
	Headers    map[string]string
	Auth       string // credential value (e.g., "Bearer xyz"); masked on read APIs
	TimeoutMS  int
	MaxRetries int
	Enabled    bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type Notification struct {
	ID              string
	IdempotencyKey  string
	DestinationID   string
	SnapshotURL     string
	SnapshotMethod  string
	SnapshotHeaders map[string]string
	Body            []byte
	Status          Status
	Attempts        int
	MaxRetries      int
	NextAttemptAt   time.Time
	ClaimedAt       *time.Time
	LastError       string
	LastStatusCode  int
	Source          string
	EventType       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}
```

- [ ] **Step 2: Write the store interface**

Create `internal/store/store.go`:
```go
package store

import (
	"context"
	"errors"
	"time"

	"github.com/claudechen/rc_chenyang/internal/model"
)

var ErrNotFound = errors.New("not found")

type Store interface {
	// destinations
	CreateDestination(ctx context.Context, d *model.Destination) error
	GetDestination(ctx context.Context, id string) (*model.Destination, error)
	ListDestinations(ctx context.Context) ([]*model.Destination, error)
	UpdateDestination(ctx context.Context, d *model.Destination) error
	DeleteDestination(ctx context.Context, id string) error

	// notifications / queue (implemented in Task 5)
	Enqueue(ctx context.Context, n *model.Notification) error
	GetNotification(ctx context.Context, id string) (*model.Notification, error)
	GetByIdempotencyKey(ctx context.Context, key string) (*model.Notification, error)
	ClaimDue(ctx context.Context, limit int, now time.Time, lease time.Duration) ([]*model.Notification, error)
	MarkSucceeded(ctx context.Context, id string, statusCode int) error
	MarkRetry(ctx context.Context, id string, attempts int, nextAttemptAt time.Time, lastErr string, statusCode int) error
	MarkDead(ctx context.Context, id string, lastErr string, statusCode int) error

	Close() error
}
```

- [ ] **Step 3: Write the failing destination test**

Create `internal/store/destination_test.go`:
```go
package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/claudechen/rc_chenyang/internal/model"
)

func newStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDestinationCRUD(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	d := &model.Destination{
		ID: "crm.contact.update", Name: "CRM", URL: "https://crm.example.com/h",
		Method: "POST", Headers: map[string]string{"Content-Type": "application/json"},
		Auth: "Bearer secret", TimeoutMS: 5000, MaxRetries: 3, Enabled: true,
	}
	if err := s.CreateDestination(ctx, d); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := s.GetDestination(ctx, d.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.URL != d.URL || got.Auth != "Bearer secret" || !got.Enabled {
		t.Errorf("got %+v", got)
	}
	if got.Headers["Content-Type"] != "application/json" {
		t.Errorf("headers not round-tripped: %v", got.Headers)
	}

	got.Enabled = false
	if err := s.UpdateDestination(ctx, got); err != nil {
		t.Fatalf("Update: %v", err)
	}
	again, _ := s.GetDestination(ctx, d.ID)
	if again.Enabled {
		t.Error("update did not persist Enabled=false")
	}

	list, err := s.ListDestinations(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("List: %v len=%d", err, len(list))
	}

	if err := s.DeleteDestination(ctx, d.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.GetDestination(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete err = %v, want ErrNotFound", err)
	}
}
```

- [ ] **Step 4: Run test to verify it fails**

Run: `go test ./internal/store/ -run TestDestinationCRUD -v`
Expected: build failure (`OpenSQLite`, `SQLiteStore` undefined).

- [ ] **Step 5: Write the SQLite store (schema + destination CRUD)**

Create `internal/store/sqlite.go`:
```go
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	b, _ := json.Marshal(m)
	return string(b)
}

func parseJSON(s string) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal([]byte(s), &m)
	return m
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
	d.Headers = parseJSON(headers)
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
```

- [ ] **Step 6: Run test to verify it passes**

Run: `go test ./internal/store/ -run TestDestinationCRUD -v`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add internal/model/ internal/store/
git commit -m "feat: models, store interface, schema, destination CRUD"
```

---

### Task 5: SQLite notification queue (enqueue, claim, mark, lease)

**Files:**
- Modify: `internal/store/sqlite.go` (add notification methods)
- Test: `internal/store/queue_test.go`

**Interfaces:**
- Consumes: `SQLiteStore`, `model.Notification`, `ErrNotFound`.
- Produces: implementations of `Enqueue`, `GetNotification`, `GetByIdempotencyKey`, `ClaimDue`, `MarkSucceeded`, `MarkRetry`, `MarkDead`.
  - `Enqueue` inserts a row in `pending` with `next_attempt_at = now`; a duplicate `idempotency_key` returns `ErrDuplicate`.
  - `ClaimDue` atomically selects up to `limit` rows that are due (`status=pending AND next_attempt_at<=now`) OR stale-claimed (`status=in_flight AND claimed_at < now-lease`), sets them to `in_flight` with `claimed_at=now`, and returns them.
  - `store.ErrDuplicate` sentinel error.

- [ ] **Step 1: Write the failing test**

Create `internal/store/queue_test.go`:
```go
package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudechen/rc_chenyang/internal/model"
)

func sampleNotif(id, key string) *model.Notification {
	return &model.Notification{
		ID: id, IdempotencyKey: key, DestinationID: "d1",
		SnapshotURL: "https://x/y", SnapshotMethod: "POST",
		SnapshotHeaders: map[string]string{"A": "b"}, Body: []byte(`{"k":1}`),
		Status: model.StatusPending, MaxRetries: 3,
	}
}

func TestEnqueueAndGet(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	n := sampleNotif("n1", "key1")
	if err := s.Enqueue(ctx, n); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	got, err := s.GetNotification(ctx, "n1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != model.StatusPending || string(got.Body) != `{"k":1}` {
		t.Errorf("got %+v", got)
	}
	if got.SnapshotHeaders["A"] != "b" {
		t.Errorf("headers lost: %v", got.SnapshotHeaders)
	}
}

func TestEnqueueDuplicateKey(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if err := s.Enqueue(ctx, sampleNotif("n1", "dup")); err != nil {
		t.Fatal(err)
	}
	err := s.Enqueue(ctx, sampleNotif("n2", "dup"))
	if !errors.Is(err, ErrDuplicate) {
		t.Errorf("err = %v, want ErrDuplicate", err)
	}
}

func TestClaimDueAndTransitions(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Now()
	_ = s.Enqueue(ctx, sampleNotif("n1", ""))

	claimed, err := s.ClaimDue(ctx, 10, now, 30*time.Second)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("ClaimDue: %v len=%d", err, len(claimed))
	}
	if claimed[0].Status != model.StatusInFlight {
		t.Errorf("claimed status = %v", claimed[0].Status)
	}
	// second claim returns nothing (already in_flight, lease not expired)
	again, _ := s.ClaimDue(ctx, 10, now, 30*time.Second)
	if len(again) != 0 {
		t.Errorf("double claim returned %d", len(again))
	}
	// success
	if err := s.MarkSucceeded(ctx, "n1", 200); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetNotification(ctx, "n1")
	if got.Status != model.StatusSucceeded || got.LastStatusCode != 200 {
		t.Errorf("after success: %+v", got)
	}
}

func TestClaimReclaimsStaleLease(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Now()
	_ = s.Enqueue(ctx, sampleNotif("n1", ""))
	_, _ = s.ClaimDue(ctx, 10, now, 30*time.Second)
	// 60s later, lease expired -> reclaimable
	later := now.Add(60 * time.Second)
	reclaimed, _ := s.ClaimDue(ctx, 10, later, 30*time.Second)
	if len(reclaimed) != 1 {
		t.Errorf("stale lease not reclaimed: %d", len(reclaimed))
	}
}

func TestMarkRetryReschedules(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Now()
	_ = s.Enqueue(ctx, sampleNotif("n1", ""))
	_, _ = s.ClaimDue(ctx, 10, now, 30*time.Second)
	next := now.Add(2 * time.Second)
	if err := s.MarkRetry(ctx, "n1", 1, next, "500", 500); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetNotification(ctx, "n1")
	if got.Status != model.StatusPending || got.Attempts != 1 {
		t.Errorf("after retry: %+v", got)
	}
	// not yet due
	if c, _ := s.ClaimDue(ctx, 10, now, 30*time.Second); len(c) != 0 {
		t.Error("retried task claimed before next_attempt_at")
	}
	// due now
	if c, _ := s.ClaimDue(ctx, 10, next, 30*time.Second); len(c) != 1 {
		t.Error("retried task not claimable at next_attempt_at")
	}
}

func TestMarkDead(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	_ = s.Enqueue(ctx, sampleNotif("n1", ""))
	if err := s.MarkDead(ctx, "n1", "400 bad", 400); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetNotification(ctx, "n1")
	if got.Status != model.StatusDead || got.LastError != "400 bad" {
		t.Errorf("after dead: %+v", got)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/store/ -run TestEnqueue -v`
Expected: build failure (`ErrDuplicate`, `Enqueue` undefined).

- [ ] **Step 3: Add notification methods to the store**

Append to `internal/store/store.go` (sentinel):
```go
var ErrDuplicate = errors.New("duplicate idempotency key")
```

Append to `internal/store/sqlite.go`:
```go
func nullableUnix(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

func (s *SQLiteStore) Enqueue(ctx context.Context, n *model.Notification) error {
	now := time.Now()
	if n.NextAttemptAt.IsZero() {
		n.NextAttemptAt = now
	}
	var key any
	if n.IdempotencyKey != "" {
		key = n.IdempotencyKey
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO notifications
		 (id,idempotency_key,destination_id,snapshot_url,snapshot_method,snapshot_headers,body,
		  status,attempts,max_retries,next_attempt_at,claimed_at,last_error,last_status_code,
		  source,event_type,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, key, n.DestinationID, n.SnapshotURL, n.SnapshotMethod, mustJSON(n.SnapshotHeaders),
		n.Body, model.StatusPending, 0, n.MaxRetries, n.NextAttemptAt.Unix(), nil, "", 0,
		n.Source, n.EventType, now.Unix(), now.Unix())
	if err != nil && isUniqueViolation(err) {
		return ErrDuplicate
	}
	return err
}

func isUniqueViolation(err error) bool {
	// modernc.org/sqlite surfaces constraint errors in the message
	return err != nil && (containsAny(err.Error(), "UNIQUE constraint failed", "constraint failed"))
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if len(sub) <= len(s) && indexOf(s, sub) >= 0 {
			return true
		}
	}
	return false
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

const notifCols = `id,idempotency_key,destination_id,snapshot_url,snapshot_method,snapshot_headers,
	body,status,attempts,max_retries,next_attempt_at,claimed_at,last_error,last_status_code,
	source,event_type,created_at,updated_at`

func scanNotification(sc scanner) (*model.Notification, error) {
	var n model.Notification
	var key sql.NullString
	var headers string
	var nextAt, created, updated int64
	var claimed sql.NullInt64
	err := sc.Scan(&n.ID, &key, &n.DestinationID, &n.SnapshotURL, &n.SnapshotMethod, &headers,
		&n.Body, &n.Status, &n.Attempts, &n.MaxRetries, &nextAt, &claimed, &n.LastError,
		&n.LastStatusCode, &n.Source, &n.EventType, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	n.IdempotencyKey = key.String
	n.SnapshotHeaders = parseJSON(headers)
	n.NextAttemptAt = time.Unix(nextAt, 0)
	if claimed.Valid {
		t := time.Unix(claimed.Int64, 0)
		n.ClaimedAt = &t
	}
	n.CreatedAt = time.Unix(created, 0)
	n.UpdatedAt = time.Unix(updated, 0)
	return &n, nil
}

func (s *SQLiteStore) GetNotification(ctx context.Context, id string) (*model.Notification, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+notifCols+` FROM notifications WHERE id=?`, id)
	return scanNotification(row)
}

func (s *SQLiteStore) GetByIdempotencyKey(ctx context.Context, key string) (*model.Notification, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+notifCols+` FROM notifications WHERE idempotency_key=?`, key)
	return scanNotification(row)
}

func (s *SQLiteStore) ClaimDue(ctx context.Context, limit int, now time.Time, lease time.Duration) ([]*model.Notification, error) {
	staleBefore := now.Add(-lease).Unix()
	rows, err := s.db.QueryContext(ctx,
		`UPDATE notifications SET status=?, claimed_at=?, updated_at=?
		 WHERE id IN (
		   SELECT id FROM notifications
		   WHERE (status=? AND next_attempt_at<=?)
		      OR (status=? AND claimed_at < ?)
		   ORDER BY next_attempt_at
		   LIMIT ?
		 )
		 RETURNING `+notifCols,
		model.StatusInFlight, now.Unix(), now.Unix(),
		model.StatusPending, now.Unix(),
		model.StatusInFlight, staleBefore,
		limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Notification
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) MarkSucceeded(ctx context.Context, id string, statusCode int) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE notifications SET status=?, last_status_code=?, claimed_at=NULL, updated_at=? WHERE id=?`,
		model.StatusSucceeded, statusCode, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	return checkAffected(res)
}

func (s *SQLiteStore) MarkRetry(ctx context.Context, id string, attempts int, nextAttemptAt time.Time, lastErr string, statusCode int) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE notifications SET status=?, attempts=?, next_attempt_at=?, last_error=?, last_status_code=?, claimed_at=NULL, updated_at=? WHERE id=?`,
		model.StatusPending, attempts, nextAttemptAt.Unix(), lastErr, statusCode, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	return checkAffected(res)
}

func (s *SQLiteStore) MarkDead(ctx context.Context, id string, lastErr string, statusCode int) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE notifications SET status=?, last_error=?, last_status_code=?, claimed_at=NULL, updated_at=? WHERE id=?`,
		model.StatusDead, lastErr, statusCode, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	return checkAffected(res)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/store/ -v`
Expected: PASS (all destination + queue tests).

- [ ] **Step 5: Commit**

```bash
git add internal/store/
git commit -m "feat: SQLite notification queue with idempotency, lease-based claim, transitions"
```

---

### Task 6: Dispatcher and delivery client

**Files:**
- Create: `internal/dispatch/dispatcher.go`
- Test: `internal/dispatch/dispatcher_test.go`

**Interfaces:**
- Consumes: `store.Store`, `model.Notification`, `retry.Classify`, `retry.Backoff`, `retry.BackoffConfig`.
- Produces:
  - `type Config struct { Workers int; PollInterval time.Duration; Lease time.Duration; DeliverTimeout time.Duration; Backoff retry.BackoffConfig }`.
  - `func New(st store.Store, cfg Config) *Dispatcher`.
  - `func (d *Dispatcher) Run(ctx context.Context)` — loops until ctx cancelled: claim due tasks, deliver each, update store. Uses an `http.Client` whose `CheckRedirect` returns `http.ErrUseLastResponse` (no redirect following).
  - `func (d *Dispatcher) Tick(ctx context.Context) (int, error)` — one claim+deliver cycle; returns number processed (exposed for tests).

- [ ] **Step 1: Write the failing test**

Create `internal/dispatch/dispatcher_test.go`:
```go
package dispatch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/retry"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func newDispatcher(t *testing.T) (*Dispatcher, *store.SQLiteStore) {
	t.Helper()
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	d := New(st, Config{
		Workers: 2, PollInterval: 10 * time.Millisecond, Lease: 30 * time.Second,
		DeliverTimeout: 2 * time.Second,
		Backoff:        retry.BackoffConfig{Base: time.Millisecond, Factor: 2, Cap: 10 * time.Millisecond},
	})
	return d, st
}

func enqueue(t *testing.T, st *store.SQLiteStore, id, url string, maxRetries int) {
	t.Helper()
	n := &model.Notification{
		ID: id, DestinationID: "d1", SnapshotURL: url, SnapshotMethod: "POST",
		SnapshotHeaders: map[string]string{"Content-Type": "application/json"},
		Body:            []byte(`{"x":1}`), MaxRetries: maxRetries,
	}
	if err := st.Enqueue(context.Background(), n); err != nil {
		t.Fatal(err)
	}
}

func TestDeliverSuccess(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("missing header")
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()

	d, st := newDispatcher(t)
	enqueue(t, st, "n1", srv.URL, 3)

	if _, err := d.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetNotification(context.Background(), "n1")
	if got.Status != model.StatusSucceeded {
		t.Errorf("status = %v", got.Status)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Errorf("hits = %d", hits)
	}
}

func TestDeliverRetriesThenDead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()

	d, st := newDispatcher(t)
	enqueue(t, st, "n1", srv.URL, 2) // max 2 retries

	ctx := context.Background()
	// keep ticking; backoff is ~ms so it becomes due quickly
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.Tick(ctx)
		got, _ := st.GetNotification(ctx, "n1")
		if got.Status == model.StatusDead {
			if got.Attempts != 2 {
				t.Errorf("attempts = %d, want 2", got.Attempts)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("did not reach dead state")
}

func TestDeliver4xxIsPermanent(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(400)
	}))
	defer srv.Close()

	d, st := newDispatcher(t)
	enqueue(t, st, "n1", srv.URL, 5)

	d.Tick(context.Background())
	got, _ := st.GetNotification(context.Background(), "n1")
	if got.Status != model.StatusDead {
		t.Errorf("status = %v, want dead", got.Status)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Errorf("hits = %d, want 1 (no retry on 4xx)", hits)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/dispatch/ -v`
Expected: build failure (`New`, `Dispatcher` undefined).

- [ ] **Step 3: Write the dispatcher**

Create `internal/dispatch/dispatcher.go`:
```go
package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"time"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/retry"
	"github.com/claudechen/rc_chenyang/internal/store"
)

type Config struct {
	Workers        int
	PollInterval   time.Duration
	Lease          time.Duration
	DeliverTimeout time.Duration
	Backoff        retry.BackoffConfig
}

type Dispatcher struct {
	store  store.Store
	cfg    Config
	client *http.Client
}

func New(st store.Store, cfg Config) *Dispatcher {
	return &Dispatcher{
		store: st,
		cfg:   cfg,
		client: &http.Client{
			Timeout: cfg.DeliverTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse // do not follow redirects
			},
		},
	}
}

func (d *Dispatcher) Run(ctx context.Context) {
	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := d.Tick(ctx); err != nil {
				// log-and-continue; transient store errors shouldn't kill the loop
				fmt.Printf("dispatch tick error: %v\n", err)
			}
		}
	}
}

// Tick claims due tasks and delivers them concurrently (bounded by Workers).
func (d *Dispatcher) Tick(ctx context.Context) (int, error) {
	batch, err := d.store.ClaimDue(ctx, d.cfg.Workers, time.Now(), d.cfg.Lease)
	if err != nil {
		return 0, err
	}
	sem := make(chan struct{}, d.cfg.Workers)
	done := make(chan struct{}, len(batch))
	for _, n := range batch {
		sem <- struct{}{}
		go func(n *model.Notification) {
			defer func() { <-sem; done <- struct{}{} }()
			d.deliverOne(ctx, n)
		}(n)
	}
	for range batch {
		<-done
	}
	return len(batch), nil
}

func (d *Dispatcher) deliverOne(ctx context.Context, n *model.Notification) {
	code, derr := d.send(ctx, n)
	switch retry.Classify(code, derr) {
	case retry.OutcomeSuccess:
		_ = d.store.MarkSucceeded(ctx, n.ID, code)
	case retry.OutcomePermanent:
		_ = d.store.MarkDead(ctx, n.ID, errString(code, derr), code)
	case retry.OutcomeRetry:
		attempts := n.Attempts + 1
		if attempts >= n.MaxRetries {
			_ = d.store.MarkDead(ctx, n.ID, errString(code, derr), code)
			return
		}
		delay := retry.Backoff(attempts, d.cfg.Backoff, rand.Float64)
		_ = d.store.MarkRetry(ctx, n.ID, attempts, time.Now().Add(delay), errString(code, derr), code)
	}
}

func (d *Dispatcher) send(ctx context.Context, n *model.Notification) (int, error) {
	req, err := http.NewRequestWithContext(ctx, n.SnapshotMethod, n.SnapshotURL, bytes.NewReader(n.Body))
	if err != nil {
		return 0, err
	}
	for k, v := range n.SnapshotHeaders {
		req.Header.Set(k, v)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

func errString(code int, err error) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("status %d", code)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/dispatch/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/dispatch/
git commit -m "feat: worker-pool dispatcher with retry/backoff and no-redirect client"
```

---

### Task 7: Destination admin API

**Files:**
- Create: `internal/api/server.go`
- Create: `internal/api/destinations.go`
- Test: `internal/api/destinations_test.go`

**Interfaces:**
- Consumes: `store.Store`, `security.Validator`, `model.Destination`.
- Produces:
  - `type Server struct` with `func NewServer(st store.Store, v *security.Validator, apiKeys map[string]bool, adminToken string, defaultTimeoutMS, defaultMaxRetries int) *Server`.
  - `func (s *Server) Handler() http.Handler` — returns a `*http.ServeMux` with routes registered (Go 1.22 method+path patterns).
  - Admin routes: `POST /destinations`, `GET /destinations`, `GET /destinations/{id}`, `PUT /destinations/{id}`, `DELETE /destinations/{id}` — require `X-Admin-Token`.
  - `POST /destinations` validates URL via `security.Validator` and returns `400` on failure; `GET` responses mask `auth` (return `"***"` when set).

- [ ] **Step 1: Write the failing test**

Create `internal/api/destinations_test.go`:
```go
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v := security.NewValidator()
	v.AllowHTTP = true
	// resolve everything to a public IP for tests
	v.Resolve = func(host string) ([]net.IPType, error) { return nil, nil } // placeholder, replaced below
	return NewServer(st, v, map[string]bool{"caller-key": true}, "admin-tok", 5000, 5)
}
```

> NOTE: the placeholder resolver line above is intentionally wrong to force a compile error first. Replace it in Step 3 with the real resolver (see corrected helper in Step 3).

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/api/ -v`
Expected: build failure (`Server`, `NewServer` undefined, plus the bogus `net.IPType`).

- [ ] **Step 3: Write server + destinations handlers, and fix the test helper**

Create `internal/api/server.go`:
```go
package api

import (
	"encoding/json"
	"net/http"

	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

type Server struct {
	store             store.Store
	validator         *security.Validator
	apiKeys           map[string]bool
	adminToken        string
	defaultTimeoutMS  int
	defaultMaxRetries int
}

func NewServer(st store.Store, v *security.Validator, apiKeys map[string]bool, adminToken string, defaultTimeoutMS, defaultMaxRetries int) *Server {
	return &Server{st, v, apiKeys, adminToken, defaultTimeoutMS, defaultMaxRetries}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// destinations (admin)
	mux.HandleFunc("POST /destinations", s.requireAdmin(s.createDestination))
	mux.HandleFunc("GET /destinations", s.requireAdmin(s.listDestinations))
	mux.HandleFunc("GET /destinations/{id}", s.requireAdmin(s.getDestination))
	mux.HandleFunc("PUT /destinations/{id}", s.requireAdmin(s.updateDestination))
	mux.HandleFunc("DELETE /destinations/{id}", s.requireAdmin(s.deleteDestination))
	// notifications (caller) — registered in Task 8
	s.registerNotificationRoutes(mux)
	return mux
}

func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin-Token") != s.adminToken || s.adminToken == "" {
			writeError(w, http.StatusUnauthorized, "invalid admin token")
			return
		}
		h(w, r)
	}
}

func (s *Server) requireCaller(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.apiKeys[r.Header.Get("X-API-Key")] {
			writeError(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
```

Create `internal/api/destinations.go`:
```go
package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/store"
)

type destinationDTO struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	URL        string            `json:"url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers"`
	Auth       string            `json:"auth"`
	TimeoutMS  int               `json:"timeout_ms"`
	MaxRetries int               `json:"max_retries"`
	Enabled    bool              `json:"enabled"`
}

func toDTO(d *model.Destination) destinationDTO {
	auth := ""
	if d.Auth != "" {
		auth = "***" // mask credential on read
	}
	return destinationDTO{d.ID, d.Name, d.URL, d.Method, d.Headers, auth, d.TimeoutMS, d.MaxRetries, d.Enabled}
}

func (s *Server) createDestination(w http.ResponseWriter, r *http.Request) {
	var in destinationDTO
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.ID == "" || in.URL == "" {
		writeError(w, http.StatusBadRequest, "id and url are required")
		return
	}
	if err := s.validator.ValidateURL(in.URL); err != nil {
		writeError(w, http.StatusBadRequest, "url rejected: "+err.Error())
		return
	}
	if in.Method == "" {
		in.Method = "POST"
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = s.defaultTimeoutMS
	}
	if in.MaxRetries == 0 {
		in.MaxRetries = s.defaultMaxRetries
	}
	d := &model.Destination{
		ID: in.ID, Name: in.Name, URL: in.URL, Method: in.Method, Headers: in.Headers,
		Auth: in.Auth, TimeoutMS: in.TimeoutMS, MaxRetries: in.MaxRetries, Enabled: in.Enabled,
	}
	if err := s.store.CreateDestination(r.Context(), d); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, toDTO(d))
}

func (s *Server) listDestinations(w http.ResponseWriter, r *http.Request) {
	ds, err := s.store.ListDestinations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]destinationDTO, 0, len(ds))
	for _, d := range ds {
		out = append(out, toDTO(d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDestination(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDestination(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toDTO(d))
}

func (s *Server) updateDestination(w http.ResponseWriter, r *http.Request) {
	var in destinationDTO
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.validator.ValidateURL(in.URL); err != nil {
		writeError(w, http.StatusBadRequest, "url rejected: "+err.Error())
		return
	}
	d := &model.Destination{
		ID: r.PathValue("id"), Name: in.Name, URL: in.URL, Method: in.Method, Headers: in.Headers,
		Auth: in.Auth, TimeoutMS: in.TimeoutMS, MaxRetries: in.MaxRetries, Enabled: in.Enabled,
	}
	if d.Method == "" {
		d.Method = "POST"
	}
	err := s.store.UpdateDestination(r.Context(), d)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toDTO(d))
}

func (s *Server) deleteDestination(w http.ResponseWriter, r *http.Request) {
	err := s.store.DeleteDestination(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

Now fix the test helper in `internal/api/destinations_test.go` — replace the whole file with:
```go
package api

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v := security.NewValidator()
	v.AllowHTTP = true
	v.Resolve = func(host string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }
	return NewServer(st, v, map[string]bool{"caller-key": true}, "admin-tok", 5000, 5)
}

func do(t *testing.T, h http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCreateDestinationRequiresAdmin(t *testing.T) {
	h := newTestServer(t).Handler()
	rec := do(t, h, "POST", "/destinations", "", map[string]any{"id": "d1", "url": "https://x.example.com/h"})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401", rec.Code)
	}
}

func TestCreateAndGetDestinationMasksAuth(t *testing.T) {
	h := newTestServer(t).Handler()
	rec := do(t, h, "POST", "/destinations", "admin-tok", map[string]any{
		"id": "d1", "url": "https://x.example.com/h", "auth": "Bearer secret", "enabled": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create code = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "GET", "/destinations/d1", "admin-tok", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get code = %d", rec.Code)
	}
	var dto destinationDTO
	json.Unmarshal(rec.Body.Bytes(), &dto)
	if dto.Auth != "***" {
		t.Errorf("auth = %q, want masked ***", dto.Auth)
	}
}

func TestCreateDestinationRejectsPrivateURL(t *testing.T) {
	srv := newTestServer(t)
	srv.validator.Resolve = func(host string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.1")}, nil }
	h := srv.Handler()
	rec := do(t, h, "POST", "/destinations", "admin-tok", map[string]any{"id": "d1", "url": "https://internal.example.com/h"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "rejected") {
		t.Errorf("body = %s", rec.Body.String())
	}
}
```

> This task does not compile until Task 8 provides `registerNotificationRoutes`. Add a temporary stub to make Task 7 self-contained: in `internal/api/server.go` it is referenced; create `internal/api/notifications.go` now with only the stub:
```go
package api

import "net/http"

func (s *Server) registerNotificationRoutes(mux *http.ServeMux) {}
```
Task 8 replaces this file's contents with the real handlers.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/api/ -v`
Expected: PASS (3 destination tests).

- [ ] **Step 5: Commit**

```bash
git add internal/api/
git commit -m "feat: destination admin API with admin auth, SSRF check, masked credentials"
```

---

### Task 8: Notification submit/query API

**Files:**
- Modify: `internal/api/notifications.go` (replace stub with real handlers)
- Test: `internal/api/notifications_test.go`

**Interfaces:**
- Consumes: `store.Store`, `model.Notification`, `model.Destination`, `uuid`.
- Produces:
  - Caller routes (require `X-API-Key`): `POST /notifications`, `GET /notifications/{id}`.
  - `POST /notifications` body: `{destination_id, body (raw JSON or string), headers?, idempotency_key?, source?, event_type?}`. Resolves destination (must exist and be enabled → else `400`/`404`), snapshots `url`/`method`/merged headers (static destination headers + auth header, with the destination's static headers and auth taking precedence over caller-supplied dynamic headers), enqueues, returns `202 {id,status}`. Idempotency hit returns existing `{id,status}` with `200`.
  - Header merge rule: start from destination `Headers`; if `Auth != ""` set `Authorization` = Auth; then add caller `headers` only for keys not already present (static/auth win).

- [ ] **Step 1: Write the failing test**

Create `internal/api/notifications_test.go`:
```go
package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"github.com/claudechen/rc_chenyang/internal/model"
)

func seedDestination(t *testing.T, s *Server, enabled bool) {
	t.Helper()
	d := &model.Destination{
		ID: "d1", Name: "D", URL: "https://x.example.com/h", Method: "POST",
		Headers: map[string]string{"Content-Type": "application/json"},
		Auth:    "Bearer secret", TimeoutMS: 5000, MaxRetries: 3, Enabled: enabled,
	}
	if err := s.store.CreateDestination(context.Background(), d); err != nil {
		t.Fatal(err)
	}
}

func callerPost(t *testing.T, h http.Handler, body any) (*int, string) {
	req := httptestNewJSON("POST", "/notifications", body)
	req.Header.Set("X-API-Key", "caller-key")
	rec := newRecorder()
	h.ServeHTTP(rec, req)
	return &rec.Code, rec.Body.String()
}

func TestSubmitNotificationEnqueues(t *testing.T) {
	s := newTestServer(t)
	_ = net.ParseIP // keep import
	seedDestination(t, s, true)
	h := s.Handler()
	code, body := callerPost(t, h, map[string]any{
		"destination_id": "d1", "body": map[string]int{"k": 1},
		"idempotency_key": "key1", "source": "billing", "event_type": "paid",
	})
	if *code != http.StatusAccepted {
		t.Fatalf("code = %d body=%s", *code, body)
	}
	var resp struct{ ID, Status string }
	json.Unmarshal([]byte(body), &resp)
	if resp.Status != "pending" || resp.ID == "" {
		t.Fatalf("resp = %+v", resp)
	}
	n, _ := s.store.GetNotification(context.Background(), resp.ID)
	if n.SnapshotURL != "https://x.example.com/h" {
		t.Errorf("snapshot url = %q", n.SnapshotURL)
	}
	if n.SnapshotHeaders["Authorization"] != "Bearer secret" {
		t.Errorf("auth header not injected: %v", n.SnapshotHeaders)
	}
	if n.Source != "billing" || n.EventType != "paid" {
		t.Errorf("tags lost: %+v", n)
	}
}

func TestSubmitIdempotent(t *testing.T) {
	s := newTestServer(t)
	seedDestination(t, s, true)
	h := s.Handler()
	c1, b1 := callerPost(t, h, map[string]any{"destination_id": "d1", "body": map[string]int{"k": 1}, "idempotency_key": "dup"})
	if *c1 != http.StatusAccepted {
		t.Fatalf("first code %d", *c1)
	}
	c2, b2 := callerPost(t, h, map[string]any{"destination_id": "d1", "body": map[string]int{"k": 2}, "idempotency_key": "dup"})
	if *c2 != http.StatusOK {
		t.Fatalf("second code %d (want 200 idempotent)", *c2)
	}
	var r1, r2 struct{ ID string }
	json.Unmarshal([]byte(b1), &r1)
	json.Unmarshal([]byte(b2), &r2)
	if r1.ID != r2.ID {
		t.Errorf("idempotent ids differ: %s vs %s", r1.ID, r2.ID)
	}
}

func TestSubmitToDisabledDestinationRejected(t *testing.T) {
	s := newTestServer(t)
	seedDestination(t, s, false)
	h := s.Handler()
	code, _ := callerPost(t, h, map[string]any{"destination_id": "d1", "body": map[string]int{"k": 1}})
	if *code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400 for disabled destination", *code)
	}
}

func TestSubmitRequiresCallerKey(t *testing.T) {
	s := newTestServer(t)
	seedDestination(t, s, true)
	req := httptestNewJSON("POST", "/notifications", map[string]any{"destination_id": "d1", "body": "x"})
	// no X-API-Key
	rec := newRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401", rec.Code)
	}
}
```

Add small test helpers to `internal/api/notifications_test.go` (so the file is self-contained):
```go
// at top-level in notifications_test.go
import (
	"bytes"
	"net/http/httptest"
)

func httptestNewJSON(method, path string, body any) *http.Request {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }
```
> Merge these imports into the single import block of the test file (Go does not allow duplicate import blocks for the same file — combine `bytes`, `encoding/json`, `net`, `net/http`, `net/http/httptest`, `testing`, `context`, and the two project packages into one block).

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/api/ -run TestSubmit -v`
Expected: FAIL (stub registers no routes → 404, or build error referencing real handler).

- [ ] **Step 3: Replace the notifications stub with real handlers**

Replace the entire contents of `internal/api/notifications.go`:
```go
package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func (s *Server) registerNotificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /notifications", s.requireCaller(s.submitNotification))
	mux.HandleFunc("GET /notifications/{id}", s.requireCaller(s.getNotification))
}

type submitRequest struct {
	DestinationID  string            `json:"destination_id"`
	Body           json.RawMessage   `json:"body"`
	Headers        map[string]string `json:"headers"`
	IdempotencyKey string            `json:"idempotency_key"`
	Source         string            `json:"source"`
	EventType      string            `json:"event_type"`
}

type submitResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (s *Server) submitNotification(w http.ResponseWriter, r *http.Request) {
	var in submitRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if in.DestinationID == "" {
		writeError(w, http.StatusBadRequest, "destination_id is required")
		return
	}

	// Idempotency: return existing if key already seen.
	if in.IdempotencyKey != "" {
		if existing, err := s.store.GetByIdempotencyKey(r.Context(), in.IdempotencyKey); err == nil {
			writeJSON(w, http.StatusOK, submitResponse{existing.ID, string(existing.Status)})
			return
		} else if !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	dest, err := s.store.GetDestination(r.Context(), in.DestinationID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusBadRequest, "unknown destination_id")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !dest.Enabled {
		writeError(w, http.StatusBadRequest, "destination is disabled")
		return
	}

	n := &model.Notification{
		ID:              uuid.NewString(),
		IdempotencyKey:  in.IdempotencyKey,
		DestinationID:   dest.ID,
		SnapshotURL:     dest.URL,
		SnapshotMethod:  dest.Method,
		SnapshotHeaders: mergeHeaders(dest, in.Headers),
		Body:            []byte(in.Body),
		MaxRetries:      dest.MaxRetries,
		Source:          in.Source,
		EventType:       in.EventType,
	}
	if err := s.store.Enqueue(r.Context(), n); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			// race: another request inserted same key first; return that one
			if existing, gerr := s.store.GetByIdempotencyKey(r.Context(), in.IdempotencyKey); gerr == nil {
				writeJSON(w, http.StatusOK, submitResponse{existing.ID, string(existing.Status)})
				return
			}
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, submitResponse{n.ID, string(model.StatusPending)})
}

// mergeHeaders builds the outbound header set: destination static headers and
// the injected Authorization credential take precedence over caller-supplied
// dynamic headers.
func mergeHeaders(d *model.Destination, dynamic map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range dynamic {
		out[k] = v
	}
	for k, v := range d.Headers {
		out[k] = v
	}
	if d.Auth != "" {
		out["Authorization"] = d.Auth
	}
	return out
}

type notificationDTO struct {
	ID             string `json:"id"`
	DestinationID  string `json:"destination_id"`
	Status         string `json:"status"`
	Attempts       int    `json:"attempts"`
	MaxRetries     int    `json:"max_retries"`
	LastError      string `json:"last_error"`
	LastStatusCode int    `json:"last_status_code"`
	Source         string `json:"source"`
	EventType      string `json:"event_type"`
}

func (s *Server) getNotification(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.GetNotification(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, notificationDTO{
		ID: n.ID, DestinationID: n.DestinationID, Status: string(n.Status),
		Attempts: n.Attempts, MaxRetries: n.MaxRetries, LastError: n.LastError,
		LastStatusCode: n.LastStatusCode, Source: n.Source, EventType: n.EventType,
	})
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/api/ -v`
Expected: PASS (all destination + notification tests).

- [ ] **Step 5: Commit**

```bash
git add internal/api/
git commit -m "feat: notification submit/query API with idempotency and header merge"
```

---

### Task 9: Main wiring, end-to-end test, and README

**Files:**
- Create: `cmd/relay/main.go`
- Create: `internal/api/e2e_test.go`
- Create: `README.md`

**Interfaces:**
- Consumes: everything from prior tasks.
- Produces: a runnable binary `cmd/relay` and an end-to-end test proving submit → background delivery → `succeeded`.

- [ ] **Step 1: Write the end-to-end failing test**

Create `internal/api/e2e_test.go`:
```go
package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/claudechen/rc_chenyang/internal/dispatch"
	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/retry"
	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func TestEndToEndDelivery(t *testing.T) {
	var hits int32
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("missing auth header")
		}
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(200)
	}))
	defer vendor.Close()

	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v := security.NewValidator()
	v.AllowHTTP = true
	v.Resolve = func(host string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }
	srv := NewServer(st, v, map[string]bool{"caller-key": true}, "admin-tok", 5000, 5)
	h := srv.Handler()

	// register destination pointing at the vendor (bypass SSRF resolver via public stub)
	d := &model.Destination{
		ID: "d1", URL: vendor.URL, Method: "POST",
		Headers: map[string]string{"Content-Type": "application/json"},
		Auth:    "Bearer secret", TimeoutMS: 2000, MaxRetries: 3, Enabled: true,
	}
	if err := st.CreateDestination(context.Background(), d); err != nil {
		t.Fatal(err)
	}

	// submit
	code, body := callerPost(t, h, map[string]any{"destination_id": "d1", "body": map[string]int{"k": 1}})
	if *code != http.StatusAccepted {
		t.Fatalf("submit code %d: %s", *code, body)
	}
	var resp submitResponse
	json.Unmarshal([]byte(body), &resp)

	// run dispatcher
	disp := dispatch.New(st, dispatch.Config{
		Workers: 2, PollInterval: 5 * time.Millisecond, Lease: 30 * time.Second,
		DeliverTimeout: 2 * time.Second,
		Backoff:        retry.BackoffConfig{Base: time.Millisecond, Factor: 2, Cap: 10 * time.Millisecond},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go disp.Run(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		n, _ := st.GetNotification(context.Background(), resp.ID)
		if n.Status == model.StatusSucceeded {
			if atomic.LoadInt32(&hits) != 1 {
				t.Errorf("hits = %d", hits)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("notification not delivered in time")
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/api/ -run TestEndToEnd -v`
Expected: PASS already if all prior tasks complete — but if `cmd/relay` is missing the build of `./...` fails. Confirm the e2e test itself passes:
Expected: PASS.

- [ ] **Step 3: Write main**

Create `cmd/relay/main.go`:
```go
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/claudechen/rc_chenyang/internal/api"
	"github.com/claudechen/rc_chenyang/internal/config"
	"github.com/claudechen/rc_chenyang/internal/dispatch"
	"github.com/claudechen/rc_chenyang/internal/retry"
	"github.com/claudechen/rc_chenyang/internal/security"
	"github.com/claudechen/rc_chenyang/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	st, err := store.OpenSQLite(cfg.DBPath)
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()

	srv := api.NewServer(st, security.NewValidator(), cfg.APIKeys, cfg.AdminToken,
		int(cfg.DefaultTimeout.Milliseconds()), cfg.DefaultMaxRetries)

	disp := dispatch.New(st, dispatch.Config{
		Workers: cfg.Workers, PollInterval: cfg.PollInterval, Lease: cfg.LeaseTimeout,
		DeliverTimeout: cfg.DefaultTimeout,
		Backoff:        retry.BackoffConfig{Base: cfg.BackoffBase, Factor: cfg.BackoffFactor, Cap: cfg.BackoffCap},
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go disp.Run(ctx)

	httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Handler()}
	go func() {
		<-ctx.Done()
		httpSrv.Close()
	}()
	log.Printf("listening on %s", cfg.Addr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server: %v", err)
	}
	os.Exit(0)
}
```

- [ ] **Step 4: Verify the whole project builds and all tests pass**

Run: `go build ./... && go test ./... -v`
Expected: build succeeds; all tests PASS.

- [ ] **Step 5: Write the README**

Create `README.md` covering: problem understanding (link to the design doc), how to run (`RELAY_API_KEYS=... RELAY_ADMIN_TOKEN=... go run ./cmd/relay`), curl examples for registering a destination and submitting a notification, and a pointer to `docs/superpowers/specs/2026-06-24-notification-relay-design.md` for architecture and trade-offs. Keep it concise; the design doc holds the depth.

- [ ] **Step 6: Commit**

```bash
git add cmd/ internal/api/e2e_test.go README.md
git commit -m "feat: main wiring, end-to-end test, and README"
```

---

## Self-Review

**1. Spec coverage:**
- §2 registered-destination relay → Tasks 4 (destinations), 8 (snapshot + submit by `destination_id`). ✓
- §3 boundaries (no body transform, snapshot on enqueue) → Task 8 mergeHeaders + snapshot fields. ✓
- §5 data model (`destinations`, `notifications`) → Tasks 4, 5. ✓
- §6 at-least-once, classification, backoff, lease recovery, state machine → Tasks 2, 5 (claim/lease), 6 (dispatcher). ✓
- §7 security (no free-form URL, SSRF at registration, no redirects, caller vs admin auth, masked creds) → Tasks 3, 6 (no-redirect client), 7 (admin auth + SSRF + masking), 8 (caller auth). ✓
- §8 API surface → Tasks 7, 8. ✓
- §10 testing (unit, integration via httptest, persistence/lease, concurrency) → Tasks 2,3,5,6,9. ✓
- §11 evolution is documentation in the design doc; no code task needed. ✓

**2. Placeholder scan:** Task 7's intentionally-wrong resolver line is explicitly flagged as a deliberate first-fail and replaced in Step 3 — not a placeholder. No TBD/TODO remain.

**3. Type consistency:** `Store` method signatures in Task 4 match call sites in Tasks 6/7/8 (`ClaimDue(ctx,limit,now,lease)`, `MarkRetry(ctx,id,attempts,nextAttemptAt,lastErr,statusCode)`). `retry.Backoff(attempts,cfg,jitter)`, `retry.Classify(code,err)`, and `dispatch.Config` fields are consistent across Tasks 2, 6, 9. `security.Validator.Resolve func(string)([]net.IP,error)` consistent across Tasks 3, 7, 9.
