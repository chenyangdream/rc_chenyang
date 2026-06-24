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
