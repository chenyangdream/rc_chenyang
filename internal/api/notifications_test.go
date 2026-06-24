package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func httptestNewJSON(method, path string, body any) *http.Request {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }

func TestSubmitNotificationEnqueues(t *testing.T) {
	s := newTestServer(t)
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

func TestSubmitOverridesCallerAuth(t *testing.T) {
	s := newTestServer(t)
	seedDestination(t, s, true)
	h := s.Handler()
	code, body := callerPost(t, h, map[string]any{
		"destination_id": "d1",
		"body":           map[string]string{"x": "y"},
		"headers": map[string]string{
			"Authorization": "caller-override",
			"Content-Type":  "caller-ct",
		},
	})
	if *code != http.StatusAccepted {
		t.Fatalf("code = %d body=%s", *code, body)
	}
	var resp struct{ ID string }
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("unmarshal submit response: %v", err)
	}
	n, err := s.store.GetNotification(context.Background(), resp.ID)
	if err != nil {
		t.Fatalf("GetNotification: %v", err)
	}
	if got := n.SnapshotHeaders["Authorization"]; got != "Bearer secret" {
		t.Errorf("Authorization = %q, want %q (destination auth must win)", got, "Bearer secret")
	}
	if got := n.SnapshotHeaders["Content-Type"]; got != "application/json" {
		t.Errorf("Content-Type = %q, want %q (destination static header must win)", got, "application/json")
	}
}

func TestSubmitUnknownDestination(t *testing.T) {
	s := newTestServer(t)
	// no destination seeded; post to a nonexistent id
	h := s.Handler()
	code, _ := callerPost(t, h, map[string]any{
		"destination_id": "nonexistent",
		"body":           map[string]string{"x": "y"},
	})
	if *code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400 for unknown destination", *code)
	}
}

func TestGetNotificationFound(t *testing.T) {
	s := newTestServer(t)
	seedDestination(t, s, true)
	h := s.Handler()
	// submit to get an id
	code, body := callerPost(t, h, map[string]any{
		"destination_id": "d1",
		"body":           map[string]string{"x": "y"},
	})
	if *code != http.StatusAccepted {
		t.Fatalf("submit code = %d body=%s", *code, body)
	}
	var submitResp struct{ ID string }
	if err := json.Unmarshal([]byte(body), &submitResp); err != nil {
		t.Fatalf("unmarshal submit response: %v", err)
	}
	// GET the notification
	req := httptestNewJSON("GET", "/notifications/"+submitResp.ID, nil)
	req.Header.Set("X-API-Key", "caller-key")
	rec := newRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET code = %d body=%s", rec.Code, rec.Body.String())
	}
	var dto notificationDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatalf("unmarshal DTO: %v", err)
	}
	if dto.Status != "pending" {
		t.Errorf("status = %q, want %q", dto.Status, "pending")
	}
	if dto.DestinationID != "d1" {
		t.Errorf("destination_id = %q, want %q", dto.DestinationID, "d1")
	}
}

func TestGetNotificationNotFound(t *testing.T) {
	s := newTestServer(t)
	req := httptestNewJSON("GET", "/notifications/does-not-exist", nil)
	req.Header.Set("X-API-Key", "caller-key")
	rec := newRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("code = %d, want 404", rec.Code)
	}
}

func TestGetNotificationRequiresCallerKey(t *testing.T) {
	s := newTestServer(t)
	req := httptestNewJSON("GET", "/notifications/whatever", nil)
	// no X-API-Key
	rec := newRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401", rec.Code)
	}
}
