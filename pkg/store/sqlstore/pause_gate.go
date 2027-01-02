package sqlstore

import (
	"context"
	"sync"
	"time"
)

// PauseGate is a process-wide WriteGate. Writes share the gate; Pause stops
// admitting new writes and waits until in-flight writes finish.
type PauseGate struct {
	mu       sync.Mutex
	maxWait  time.Duration
	writers  int
	paused   bool
	changed  chan struct{}
	observer func(time.Duration)
	last     time.Duration
}

// PauseGateOption configures a PauseGate.
type PauseGateOption func(*PauseGate)

// WithPauseObserver calls fn after every pause ends with the time during which
// new writes were blocked, including the time spent draining in-flight writes.
// fn runs outside the gate's lock and should not block.
func WithPauseObserver(fn func(duration time.Duration)) PauseGateOption {
	return func(g *PauseGate) { g.observer = fn }
}

// NewPauseGate creates a gate whose write waiters give up after maxWait.
// A non-positive maxWait makes writes fail immediately while the gate is paused.
func NewPauseGate(maxWait time.Duration, opts ...PauseGateOption) *PauseGate {
	g := &PauseGate{maxWait: maxWait, changed: make(chan struct{})}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	return g
}

func (g *PauseGate) broadcast() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// LastPauseDuration returns the duration of the most recently completed pause.
func (g *PauseGate) LastPauseDuration() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.last
}

// Enter admits a write or waits while the gate is paused.
func (g *PauseGate) Enter(ctx context.Context) (func(), error) {
	if l := activeLease(ctx); l != nil && l.gate == WriteGate(g) {
		return nil, ErrWriteGateReentry
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	var timer *time.Timer
	var timeout <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !g.paused {
			g.writers++
			var once sync.Once
			return func() {
				once.Do(func() {
					g.mu.Lock()
					g.writers--
					if g.writers == 0 {
						g.broadcast()
					}
					g.mu.Unlock()
				})
			}, nil
		}
		if g.maxWait <= 0 {
			return nil, ErrWriteGateTimeout
		}
		if timer == nil {
			timer = time.NewTimer(g.maxWait)
			timeout = timer.C
		}
		changed := g.changed
		g.mu.Unlock()
		var err error
		select {
		case <-changed:
		case <-ctx.Done():
			err = ctx.Err()
		case <-timeout:
			err = ErrWriteGateTimeout
		}
		g.mu.Lock()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
	}
}

// Pause blocks new writes and waits for in-flight writes to drain.
// The returned resume function is idempotent. The pause lasts until resume is
// called, even if ctx ends after Pause returned. Concurrent Pause calls wait
// for the preceding pause to end.
func (g *PauseGate) Pause(ctx context.Context) (resume func(), err error) {
	if l := activeLease(ctx); l != nil && l.gate == WriteGate(g) {
		return nil, ErrWriteGateReentry
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !g.paused {
			break
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		g.mu.Lock()
	}
	start := time.Now()
	g.paused = true
	g.broadcast()
	finish := func() {
		g.paused = false
		d := time.Since(start)
		g.last = d
		g.broadcast()
		g.mu.Unlock()
		if g.observer != nil {
			g.observer(d)
		}
	}
	for g.writers > 0 {
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		g.mu.Lock()
		if err := ctx.Err(); err != nil {
			finish()
			g.mu.Lock()
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		finish()
		g.mu.Lock()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			finish()
		})
	}, nil
}
