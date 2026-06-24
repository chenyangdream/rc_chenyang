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
	AllowPrivateURLs  bool // dev only: disable SSRF private-IP check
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
		AllowPrivateURLs:  os.Getenv("RELAY_ALLOW_PRIVATE_URLS") == "true",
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
