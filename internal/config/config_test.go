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
