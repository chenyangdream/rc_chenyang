package retry

import (
	"math"
	"time"
)

type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeRetry
	OutcomePermanent
)

func Classify(statusCode int, err error) Outcome {
	if err != nil {
		return OutcomeRetry
	}
	switch {
	case statusCode >= 200 && statusCode < 300:
		return OutcomeSuccess
	case statusCode == 408 || statusCode == 429:
		return OutcomeRetry
	case statusCode >= 500:
		return OutcomeRetry
	default:
		return OutcomePermanent
	}
}

type BackoffConfig struct {
	Base   time.Duration
	Factor float64
	Cap    time.Duration
}

// Backoff returns the delay before the next attempt. attempts is the count of
// prior attempts (0 = first retry). jitter returns a fraction in [0,1).
func Backoff(attempts int, cfg BackoffConfig, jitter func() float64) time.Duration {
	delay := float64(cfg.Base) * math.Pow(cfg.Factor, float64(attempts))
	if delay > float64(cfg.Cap) {
		delay = float64(cfg.Cap)
	}
	delay += delay * jitter()
	return time.Duration(delay)
}
