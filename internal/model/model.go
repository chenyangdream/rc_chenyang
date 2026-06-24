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
