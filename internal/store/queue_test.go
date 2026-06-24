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
	if err := s.MarkDead(ctx, "n1", 1, "400 bad", 400); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetNotification(ctx, "n1")
	if got.Status != model.StatusDead || got.LastError != "400 bad" || got.LastStatusCode != 400 || got.Attempts != 1 {
		t.Errorf("after dead: %+v", got)
	}
}
