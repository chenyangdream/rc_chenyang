package store

import (
	"context"
	"errors"
	"time"

	"github.com/claudechen/rc_chenyang/internal/model"
)

var ErrNotFound = errors.New("not found")

// ErrDuplicate is returned when an insert violates a unique constraint —
// a repeated destination id or notification idempotency key.
var ErrDuplicate = errors.New("duplicate key")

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
	MarkDead(ctx context.Context, id string, attempts int, lastErr string, statusCode int) error

	Close() error
}
