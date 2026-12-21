package telemetry

import (
	"sync"
	"time"
)

// DefaultPipeTimeoutThreshold is how long a GhostProtocol pipe_error (reason: timeout)
// incident must persist without recovery before a single redacted summary is staged for triage.
const DefaultPipeTimeoutThreshold = 15 * time.Minute

// Timer represents a cancellable one-shot timer (satisfied by *time.Timer).
type Timer interface {
	Stop() bool
}

// PipeTimeoutGateOptions configures a PipeTimeoutGate.
type PipeTimeoutGateOptions struct {
	Threshold     time.Duration
	Now           func() time.Time
	AfterFunc     func(d time.Duration, f func()) Timer
	StillExpected func() bool
	OnStage       func(elapsed time.Duration, attempts int)
}

// PipeTimeoutGate tracks a single persistent pipe_error (reason: timeout) incident in memory
// and stages one summary only after the incident persists for Threshold without recovery.
// Lock discipline: g.mu is never held while calling StillExpected or OnStage.
type PipeTimeoutGate struct {
	threshold     time.Duration
	now           func() time.Time
	afterFunc     func(d time.Duration, f func()) Timer
	stillExpected func() bool
	onStage       func(elapsed time.Duration, attempts int)

	mu        sync.Mutex
	active    bool
	staged    bool
	gen       uint64
	startedAt time.Time
	attempts  int
	timer     Timer
}

// NewPipeTimeoutGate constructs an isolated PipeTimeoutGate.
func NewPipeTimeoutGate(opts PipeTimeoutGateOptions) *PipeTimeoutGate {
	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = DefaultPipeTimeoutThreshold
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	afterFn := opts.AfterFunc
	if afterFn == nil {
		afterFn = func(d time.Duration, f func()) Timer {
			return time.AfterFunc(d, f)
		}
	}
	return &PipeTimeoutGate{
		threshold:     threshold,
		now:           nowFn,
		afterFunc:     afterFn,
		stillExpected: opts.StillExpected,
		onStage:       opts.OnStage,
	}
}

// Record starts an incident timer or increments the failed-attempt count if one is active.
func (g *PipeTimeoutGate) Record() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.active {
		g.active = true
		g.staged = false
		g.gen++
		g.startedAt = g.now()
		g.attempts = 1
		gen := g.gen
		g.timer = g.afterFunc(g.threshold, func() {
			g.onTimer(gen)
		})
		return
	}
	g.attempts++
}

// Clear stops any active timer and discards the current incident.
func (g *PipeTimeoutGate) Clear() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.resetLocked()
	g.mu.Unlock()
}

// MaybeStage stages the incident summary if an active incident has already reached Threshold
// while StillExpected returns true.
func (g *PipeTimeoutGate) MaybeStage() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if !g.active || g.staged {
		g.mu.Unlock()
		return
	}
	gen := g.gen
	if g.now().Sub(g.startedAt) < g.threshold {
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()

	if !g.checkExpected() {
		g.mu.Lock()
		if g.active && g.gen == gen {
			g.resetLocked()
		}
		g.mu.Unlock()
		return
	}

	g.mu.Lock()
	if !g.active || g.gen != gen || g.staged {
		g.mu.Unlock()
		return
	}
	elapsed := g.now().Sub(g.startedAt)
	if elapsed < g.threshold {
		g.mu.Unlock()
		return
	}
	attempts := g.markStagedLocked()
	g.mu.Unlock()

	if g.onStage != nil {
		g.onStage(elapsed, attempts)
	}
}

func (g *PipeTimeoutGate) onTimer(gen uint64) {
	g.mu.Lock()
	if !g.active || g.gen != gen || g.staged {
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()

	if !g.checkExpected() {
		g.mu.Lock()
		if g.active && g.gen == gen {
			g.resetLocked()
		}
		g.mu.Unlock()
		return
	}

	g.mu.Lock()
	if !g.active || g.gen != gen || g.staged {
		g.mu.Unlock()
		return
	}
	elapsed := g.now().Sub(g.startedAt)
	if elapsed < g.threshold {
		remaining := g.threshold - elapsed
		g.timer = g.afterFunc(remaining, func() {
			g.onTimer(gen)
		})
		g.mu.Unlock()
		return
	}
	attempts := g.markStagedLocked()
	g.mu.Unlock()

	if g.onStage != nil {
		g.onStage(elapsed, attempts)
	}
}

func (g *PipeTimeoutGate) checkExpected() bool {
	if g.stillExpected == nil {
		return true
	}
	return g.stillExpected()
}

func (g *PipeTimeoutGate) resetLocked() {
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	if g.active {
		g.active = false
		g.staged = false
		g.startedAt = time.Time{}
		g.attempts = 0
		g.gen++
	}
}

func (g *PipeTimeoutGate) markStagedLocked() int {
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	g.staged = true
	return g.attempts
}
