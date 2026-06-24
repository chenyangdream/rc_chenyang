package retry

import (
	"errors"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		code int
		err  error
		want Outcome
	}{
		{"network error", 0, errors.New("dial tcp"), OutcomeRetry},
		{"200", 200, nil, OutcomeSuccess},
		{"201", 201, nil, OutcomeSuccess},
		{"400", 400, nil, OutcomePermanent},
		{"404", 404, nil, OutcomePermanent},
		{"408", 408, nil, OutcomeRetry},
		{"429", 429, nil, OutcomeRetry},
		{"500", 500, nil, OutcomeRetry},
		{"503", 503, nil, OutcomeRetry},
		{"302 redirect", 302, nil, OutcomePermanent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Classify(c.code, c.err); got != c.want {
				t.Errorf("Classify(%d,%v) = %v, want %v", c.code, c.err, got, c.want)
			}
		})
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	cfg := BackoffConfig{Base: time.Second, Factor: 2, Cap: 10 * time.Second}
	zero := func() float64 { return 0 }
	if d := Backoff(0, cfg, zero); d != time.Second {
		t.Errorf("attempt0 = %v, want 1s", d)
	}
	if d := Backoff(2, cfg, zero); d != 4*time.Second {
		t.Errorf("attempt2 = %v, want 4s", d)
	}
	if d := Backoff(10, cfg, zero); d != 10*time.Second {
		t.Errorf("attempt10 = %v, want capped 10s", d)
	}
}

func TestBackoffJitterAdds(t *testing.T) {
	cfg := BackoffConfig{Base: time.Second, Factor: 2, Cap: time.Hour}
	half := func() float64 { return 0.5 }
	// base delay for attempt 1 = 2s, +50% jitter = 3s
	if d := Backoff(1, cfg, half); d != 3*time.Second {
		t.Errorf("jittered = %v, want 3s", d)
	}
}
