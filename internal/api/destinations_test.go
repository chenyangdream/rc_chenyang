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

func TestCreateDestinationDuplicateReturns409(t *testing.T) {
	h := newTestServer(t).Handler()
	body := map[string]any{"id": "d1", "url": "https://x.example.com/h", "enabled": true}
	if rec := do(t, h, "POST", "/destinations", "admin-tok", body); rec.Code != http.StatusCreated {
		t.Fatalf("first create code = %d body=%s", rec.Code, rec.Body.String())
	}
	rec := do(t, h, "POST", "/destinations", "admin-tok", body)
	if rec.Code != http.StatusConflict {
		t.Errorf("duplicate create code = %d, want 409 body=%s", rec.Code, rec.Body.String())
	}
}

func TestUpdateDestinationRejectsEmptyURL(t *testing.T) {
	h := newTestServer(t).Handler()
	rec := do(t, h, "POST", "/destinations", "admin-tok", map[string]any{
		"id": "d1", "url": "https://x.example.com/h", "enabled": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create code = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "PUT", "/destinations/d1", "admin-tok", map[string]any{"name": "x", "enabled": true})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
	}
}

func TestUpdateDestinationRejectsMaskedAuth(t *testing.T) {
	h := newTestServer(t).Handler()
	rec := do(t, h, "POST", "/destinations", "admin-tok", map[string]any{
		"id": "d1", "url": "https://x.example.com/h", "auth": "Bearer secret", "enabled": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create code = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = do(t, h, "PUT", "/destinations/d1", "admin-tok", map[string]any{
		"url": "https://x.example.com/h", "auth": "***",
	})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want 400", rec.Code)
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
