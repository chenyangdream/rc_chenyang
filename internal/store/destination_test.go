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

func TestCreateDestinationDuplicate(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	d := &model.Destination{ID: "dup.id", URL: "https://x.example.com/h", Method: "POST"}
	if err := s.CreateDestination(ctx, d); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if err := s.CreateDestination(ctx, d); !errors.Is(err, ErrDuplicate) {
		t.Errorf("second Create err = %v, want ErrDuplicate", err)
	}
}
