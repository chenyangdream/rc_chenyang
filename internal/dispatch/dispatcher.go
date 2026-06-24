package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"time"

	"github.com/claudechen/rc_chenyang/internal/model"
	"github.com/claudechen/rc_chenyang/internal/retry"
	"github.com/claudechen/rc_chenyang/internal/store"
)

type Config struct {
	Workers        int
	PollInterval   time.Duration
	Lease          time.Duration
	DeliverTimeout time.Duration
	Backoff        retry.BackoffConfig
}

type Dispatcher struct {
	store  store.Store
	cfg    Config
	client *http.Client
}

func New(st store.Store, cfg Config) *Dispatcher {
	return &Dispatcher{
		store: st,
		cfg:   cfg,
		client: &http.Client{
			Timeout: cfg.DeliverTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse // do not follow redirects
			},
		},
	}
}

func (d *Dispatcher) Run(ctx context.Context) {
	ticker := time.NewTicker(d.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := d.Tick(ctx); err != nil {
				// log-and-continue; transient store errors shouldn't kill the loop
				log.Printf("dispatch: tick error: %v", err)
			}
		}
	}
}

// Tick claims due tasks and delivers them concurrently (bounded by Workers).
func (d *Dispatcher) Tick(ctx context.Context) (int, error) {
	batch, err := d.store.ClaimDue(ctx, d.cfg.Workers, time.Now(), d.cfg.Lease)
	if err != nil {
		return 0, err
	}
	sem := make(chan struct{}, d.cfg.Workers)
	done := make(chan struct{}, len(batch))
	for _, n := range batch {
		sem <- struct{}{}
		go func(n *model.Notification) {
			defer func() { <-sem; done <- struct{}{} }()
			d.deliverOne(ctx, n)
		}(n)
	}
	for range batch {
		<-done
	}
	return len(batch), nil
}

func (d *Dispatcher) deliverOne(ctx context.Context, n *model.Notification) {
	code, derr := d.send(ctx, n)
	switch retry.Classify(code, derr) {
	case retry.OutcomeSuccess:
		if err := d.store.MarkSucceeded(ctx, n.ID, code); err != nil {
			log.Printf("dispatch: MarkSucceeded %s: %v", n.ID, err)
		}
	case retry.OutcomePermanent:
		if err := d.store.MarkDead(ctx, n.ID, n.Attempts+1, errString(code, derr), code); err != nil {
			log.Printf("dispatch: MarkDead %s: %v", n.ID, err)
		}
	case retry.OutcomeRetry:
		attempts := n.Attempts + 1
		if attempts >= n.MaxRetries {
			if err := d.store.MarkDead(ctx, n.ID, attempts, errString(code, derr), code); err != nil {
				log.Printf("dispatch: MarkDead %s: %v", n.ID, err)
			}
			return
		}
		delay := retry.Backoff(attempts, d.cfg.Backoff, rand.Float64)
		if err := d.store.MarkRetry(ctx, n.ID, attempts, time.Now().Add(delay), errString(code, derr), code); err != nil {
			log.Printf("dispatch: MarkRetry %s: %v", n.ID, err)
		}
	}
}

func (d *Dispatcher) send(ctx context.Context, n *model.Notification) (int, error) {
	req, err := http.NewRequestWithContext(ctx, n.SnapshotMethod, n.SnapshotURL, bytes.NewReader(n.Body))
	if err != nil {
		return 0, err
	}
	for k, v := range n.SnapshotHeaders {
		req.Header.Set(k, v)
	}
	req.Header.Set("X-Relay-Destination-ID", n.DestinationID)
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

func errString(code int, err error) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("status %d", code)
}
