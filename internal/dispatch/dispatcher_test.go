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
	if got.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", got.Attempts)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Errorf("hits = %d, want 1 (no retry on 4xx)", hits)
	}
}
