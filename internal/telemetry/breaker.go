// Package telemetry provides isolated presence/proximity reporting,
// redacted collection-error diagnostics, and reusable circuit breakers.
package telemetry

import (
	"sync"
	"time"
)

// Default circuit-breaker parameters matching repository reliability standards.
const (
	DefaultMaxFailures  = 5
	DefaultBackoffStart = 5 * time.Second
	DefaultBackoffMax   = 60 * time.Second
)

// BreakerSnapshot exposes the current state of an isolated circuit breaker.
type BreakerSnapshot struct {
	ConsecutiveFailures int    `json:"consecutiveFailures"`
	CircuitOpen         bool   `json:"circuitOpen"`
	CircuitError        string `json:"circuitError,omitempty"`
	NextRetryAt         string `json:"nextRetryAt,omitempty"`
}

// Breaker isolates backoff and open-circuit state for one background loop.
type Breaker struct {
	mu           sync.Mutex
	maxFailures  int
	backoffStart time.Duration
	backoffMax   time.Duration

	failures    int
	deferrals   int
	open        bool
	lastError   string
	nextRetryAt time.Time
}

// NewBreaker creates a new isolated circuit breaker.
func NewBreaker(maxFailures int, backoffStart, backoffMax time.Duration) *Breaker {
	if maxFailures <= 0 {
		maxFailures = DefaultMaxFailures
	}
	if backoffStart <= 0 {
		backoffStart = DefaultBackoffStart
	}
	if backoffMax <= 0 {
		backoffMax = DefaultBackoffMax
	}
	if backoffMax < backoffStart {
		backoffMax = backoffStart
	}
	return &Breaker{
		maxFailures:  maxFailures,
		backoffStart: backoffStart,
		backoffMax:   backoffMax,
	}
}

// Allow reports whether the loop may attempt work at time now.
func (b *Breaker) Allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open {
		return false
	}
	return b.nextRetryAt.IsZero() || !now.Before(b.nextRetryAt)
}

// RecordSuccess clears failure count, backoff, and open state.
func (b *Breaker) RecordSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resetLocked()
}

// RecordFailure increments failure count, applies exponential backoff, or trips open.
func (b *Breaker) RecordFailure(err error, now time.Time) BreakerSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if err != nil {
		b.lastError = err.Error()
	}
	if b.failures >= b.maxFailures {
		b.open = true
		b.nextRetryAt = time.Time{}
		return b.snapshotLocked()
	}
	delay := b.computeBackoffLocked()
	b.nextRetryAt = now.Add(delay)
	return b.snapshotLocked()
}

// Rearm closes the breaker and resets backoff immediately.
func (b *Breaker) Rearm() BreakerSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resetLocked()
	return b.snapshotLocked()
}

// DeferRetry records a non-breaker backoff delay (e.g. HTTP 429/403) without incrementing failures.
func (b *Breaker) DeferRetry(err error, delay time.Duration, now time.Time) BreakerSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		b.lastError = err.Error()
	}
	if delay <= 0 {
		delay = b.backoffMax
	}
	if !b.open {
		b.nextRetryAt = now.Add(delay)
	}
	return b.snapshotLocked()
}

// Snapshot returns a copy of the breaker's current state.
func (b *Breaker) Snapshot() BreakerSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snapshotLocked()
}

// RetryRemaining returns how long remains before Allow(now) becomes true, or 0 when ready or open.
func (b *Breaker) RetryRemaining(now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.open || b.nextRetryAt.IsZero() || !now.Before(b.nextRetryAt) {
		return 0
	}
	return b.nextRetryAt.Sub(now)
}

// DeferBackoff records a non-breaker backoff delay (e.g. HTTP 429) without incrementing failures.
// When explicitDelay > 0, it is clamped to [time.Second, backoffMax]; otherwise exponential backoff
// grows from backoffStart up to backoffMax across consecutive deferrals.
func (b *Breaker) DeferBackoff(err error, explicitDelay time.Duration, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deferrals++
	if err != nil {
		b.lastError = err.Error()
	}
	delay := b.computeDeferDelayLocked(explicitDelay)
	if !b.open {
		b.nextRetryAt = now.Add(delay)
	}
	return delay
}

func (b *Breaker) computeDeferDelayLocked(explicitDelay time.Duration) time.Duration {
	if explicitDelay > 0 {
		if explicitDelay < time.Second {
			return time.Second
		}
		if explicitDelay > b.backoffMax {
			return b.backoffMax
		}
		return explicitDelay
	}
	return b.computeExponentialLocked(b.deferrals)
}

func (b *Breaker) resetLocked() {
	b.failures = 0
	b.deferrals = 0
	b.open = false
	b.lastError = ""
	b.nextRetryAt = time.Time{}
}

func (b *Breaker) computeBackoffLocked() time.Duration {
	return b.computeExponentialLocked(b.failures)
}

func (b *Breaker) computeExponentialLocked(hits int) time.Duration {
	d := b.backoffStart
	for i := 1; i < hits; i++ {
		if d >= b.backoffMax/2 {
			return b.backoffMax
		}
		d *= 2
	}
	if d > b.backoffMax {
		return b.backoffMax
	}
	return d
}

func (b *Breaker) snapshotLocked() BreakerSnapshot {
	s := BreakerSnapshot{
		ConsecutiveFailures: b.failures,
		CircuitOpen:         b.open,
		CircuitError:        b.lastError,
	}
	if !b.nextRetryAt.IsZero() {
		s.NextRetryAt = b.nextRetryAt.UTC().Format(time.RFC3339)
	}
	return s
}
