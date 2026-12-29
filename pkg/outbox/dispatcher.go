// Package outbox delivers jobs written in the same transaction as business changes.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

// Handler processes one job. Delivery is at least once, so handlers must be idempotent.
type Handler func(ctx context.Context, job domain.Job) error

// Config tunes delivery.
type Config struct {
	Lease       time.Duration
	MaxAttempts int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
	Now         func() time.Time
}

// Dispatcher claims jobs for registered topics and acknowledges or retries them.
type Dispatcher struct {
	queue    ports.LeasedQueue
	cfg      Config
	handlers map[string]Handler
}

// NewDispatcher builds a Dispatcher over a leased queue.
func NewDispatcher(queue ports.JobQueue, cfg Config) (*Dispatcher, error) {
	lq, ok := queue.(ports.LeasedQueue)
	if !ok {
		return nil, fmt.Errorf("%w: queue does not support leases", domain.ErrValidation)
	}
	if cfg.Lease <= 0 {
		cfg.Lease = time.Minute
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 5
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = time.Second
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 5 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Dispatcher{queue: lq, cfg: cfg, handlers: map[string]Handler{}}, nil
}

// Handle registers the handler for a topic. Call it before dispatching.
func (d *Dispatcher) Handle(topic string, h Handler) { d.handlers[topic] = h }

// Backoff returns the delay after the given failed attempt.
func (d *Dispatcher) Backoff(attempt int) time.Duration {
	delay := d.cfg.BaseBackoff
	for i := 1; i < attempt && delay < d.cfg.MaxBackoff; i++ {
		delay *= 2
	}
	return min(delay, d.cfg.MaxBackoff)
}

// DispatchOne delivers at most one job and reports whether a job was claimed.
// Handler failures are recorded on the job; only queue failures are returned.
func (d *Dispatcher) DispatchOne(ctx context.Context) (bool, error) {
	if len(d.handlers) == 0 {
		return false, nil
	}
	topics := make([]string, 0, len(d.handlers))
	for t := range d.handlers {
		topics = append(topics, t)
	}
	sort.Strings(topics)
	job, ok, err := d.queue.Claim(ctx, ports.ClaimOptions{Now: d.cfg.Now(), Lease: d.cfg.Lease, MaxAttempts: d.cfg.MaxAttempts, Topics: topics})
	if err != nil || !ok {
		return false, err
	}
	runCtx, cancel := context.WithTimeout(ctx, d.cfg.Lease)
	herr := invoke(runCtx, d.handlers[job.Topic], job)
	cancel()
	done := context.WithoutCancel(ctx)
	if herr == nil {
		err = d.queue.Ack(done, job)
	} else {
		_, err = d.queue.Retry(done, job, ports.RetryOptions{Now: d.cfg.Now(), Delay: d.Backoff(job.Attempts), MaxAttempts: d.cfg.MaxAttempts, Error: herr.Error()})
	}
	if errors.Is(err, domain.ErrVersionConflict) {
		return true, nil // the lease expired and another worker owns the job
	}
	return true, err
}

// Drain delivers every job that is currently available.
func (d *Dispatcher) Drain(ctx context.Context) (int, error) {
	n := 0
	for ctx.Err() == nil {
		ok, err := d.DispatchOne(ctx)
		if err != nil || !ok {
			return n, err
		}
		n++
	}
	return n, ctx.Err()
}

func invoke(ctx context.Context, h Handler, job domain.Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return h(ctx, job)
}
