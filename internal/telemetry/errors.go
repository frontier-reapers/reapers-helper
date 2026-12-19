package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
)

// Error-reporting limits matching Reapers Arsenal server policy.
const (
	MaxErrorReportsPerHour = 24
	ErrorDedupeWindow      = time.Hour
)

// ErrorSink submits a redacted collection error report to Reapers Arsenal.
type ErrorSink interface {
	ReportCollectionError(ctx context.Context, req arsenal.CollectionErrorRequest) error
}

// ErrorReport is a raw collection error captured before redaction and deduplication.
type ErrorReport struct {
	Category  string
	ErrorCode string
	Summary   string
	Detail    map[string]any
}

// PendingErrorReport is a redacted collection error staged for user-confirmed triage upload.
type PendingErrorReport struct {
	ID            string         `json:"id"`
	Category      string         `json:"category"`
	SubjectLabel  string         `json:"subjectLabel"`
	ErrorCode     string         `json:"errorCode"`
	Summary       string         `json:"summary"`
	Detail        map[string]any `json:"detail,omitempty"`
	HelperVersion string         `json:"helperVersion"`
	Platform      string         `json:"platform"`
	Count         int            `json:"count"`
	OccurredAt    string         `json:"occurredAt"`
}

type pendingErrorEntry struct {
	view PendingErrorReport
	req  arsenal.CollectionErrorRequest
}

// ErrorReporter redacts, deduplicates, rate-limits (24/hr), and stages collection errors
// for user confirmation before uploading behind its own isolated circuit breaker.
// Failures in ErrorReporter never re-enqueue.
type ErrorReporter struct {
	sink          ErrorSink
	redactor      *Redactor
	scopes        ScopeChecker
	helperVersion string
	platform      string
	onChange      func()
	now           func() time.Time
	breaker       *Breaker

	mu            sync.Mutex
	authenticated bool
	recent        map[string]time.Time
	sentTimes     []time.Time
	pending       []pendingErrorEntry
	reportedCount int
}

// ErrorReporterOptions configures an ErrorReporter.
type ErrorReporterOptions struct {
	Sink          ErrorSink
	Redactor      *Redactor
	Scopes        ScopeChecker
	HelperVersion string
	Platform      string
	OnChange      func()
	Now           func() time.Time
}

// NewErrorReporter constructs an ErrorReporter.
func NewErrorReporter(opts ErrorReporterOptions) *ErrorReporter {
	redactor := opts.Redactor
	if redactor == nil {
		redactor = NewRedactor()
	}
	platform := opts.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ver := opts.HelperVersion
	if ver == "" {
		ver = "dev"
	}
	return &ErrorReporter{
		sink:          opts.Sink,
		redactor:      redactor,
		scopes:        opts.Scopes,
		helperVersion: ver,
		platform:      platform,
		onChange:      opts.OnChange,
		now:           nowFn,
		breaker:       NewBreaker(DefaultMaxFailures, DefaultBackoffStart, DefaultBackoffMax),
		recent:        make(map[string]time.Time),
	}
}

// SetAuthenticated toggles whether error reports may be staged or sent.
func (r *ErrorReporter) SetAuthenticated(auth bool) {
	r.mu.Lock()
	r.authenticated = auth
	cleared := false
	if !auth && len(r.pending) > 0 {
		r.pending = nil
		cleared = true
	}
	r.mu.Unlock()
	if cleared {
		r.notifyChange()
	}
}

// Redactor returns the underlying redactor so callers can keep known names fresh.
func (r *ErrorReporter) Redactor() *Redactor {
	return r.redactor
}

// ReportedCount returns how many error reports have been delivered in this session.
func (r *ErrorReporter) ReportedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reportedCount
}

// Pending returns a snapshot copy of staged error reports awaiting Send/Ignore.
func (r *ErrorReporter) Pending() []PendingErrorReport {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.pending) == 0 {
		return nil
	}
	out := make([]PendingErrorReport, len(r.pending))
	for i, entry := range r.pending {
		cp := entry.view
		cp.Detail = cloneDetailMap(entry.view.Detail)
		out[i] = cp
	}
	return out
}

func cloneDetailMap(src map[string]any) map[string]any {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneDetailValue(v)
	}
	return dst
}

func cloneDetailValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneDetailMap(x)
	case []string:
		cp := make([]string, len(x))
		copy(cp, x)
		return cp
	case []any:
		cp := make([]any, len(x))
		for i, item := range x {
			cp[i] = cloneDetailValue(item)
		}
		return cp
	default:
		return v
	}
}

// BreakerSnapshot returns the error reporter's isolated circuit breaker snapshot.
func (r *ErrorReporter) BreakerSnapshot() BreakerSnapshot {
	return r.breaker.Snapshot()
}

// Rearm closes the error reporter's isolated circuit breaker.
func (r *ErrorReporter) Rearm() BreakerSnapshot {
	return r.breaker.Rearm()
}

// Report redacts, deduplicates, and stages a collection error for user confirmation.
// It never auto-uploads in the background.
func (r *ErrorReporter) Report(rep ErrorReport) {
	if r == nil || strings.TrimSpace(rep.Summary) == "" {
		return
	}
	now := r.now()
	if r.breaker.Snapshot().CircuitOpen {
		return
	}
	r.mu.Lock()
	auth := r.authenticated
	r.mu.Unlock()
	if !auth {
		return
	}
	if r.scopes != nil && !r.scopes.HasScope("telemetry:write") {
		return
	}

	category := normalizeCategory(rep.Category)
	errorCode := truncateRunes(r.redactor.ScrubText(rep.ErrorCode), 128)
	if errorCode == "" {
		errorCode = "unknown_error"
	}
	summary := truncateRunes(r.redactor.ScrubText(rep.Summary), 1024)
	if summary == "" {
		return
	}
	detail := r.redactor.ScrubDetail(rep.Detail)

	fp := fingerprintError(category, errorCode, summary)
	occurredAt := now.UTC().Format(time.RFC3339)

	r.mu.Lock()
	r.pruneLocked(now)
	if last, ok := r.recent[fp]; ok && now.Sub(last) < ErrorDedupeWindow {
		r.mu.Unlock()
		return
	}
	if len(r.sentTimes) >= MaxErrorReportsPerHour {
		r.mu.Unlock()
		return
	}
	for i := range r.pending {
		if r.pending[i].view.ID == fp {
			r.pending[i].view.Count++
			r.pending[i].view.OccurredAt = occurredAt
			r.mu.Unlock()
			r.notifyChange()
			return
		}
	}
	entry := pendingErrorEntry{
		view: PendingErrorReport{
			ID:            fp,
			Category:      category,
			SubjectLabel:  categorySubjectLabel(category),
			ErrorCode:     errorCode,
			Summary:       summary,
			Detail:        detail,
			HelperVersion: r.helperVersion,
			Platform:      r.platform,
			Count:         1,
			OccurredAt:    occurredAt,
		},
		req: arsenal.CollectionErrorRequest{
			Category:      category,
			ErrorCode:     errorCode,
			Summary:       summary,
			Detail:        detail,
			HelperVersion: r.helperVersion,
			Platform:      r.platform,
		},
	}
	if len(r.pending) >= MaxErrorReportsPerHour {
		r.pending = append(r.pending[1:], entry)
	} else {
		r.pending = append(r.pending, entry)
	}
	r.mu.Unlock()
	r.notifyChange()
}

// SendPending uploads a staged error report (or the oldest pending entry if id is empty).
// Returns true if the report was delivered to the server.
func (r *ErrorReporter) SendPending(ctx context.Context, id string) (bool, error) {
	if r == nil || r.sink == nil {
		return false, nil
	}
	now := r.now()
	if !r.breaker.Allow(now) {
		return false, nil
	}

	r.mu.Lock()
	if !r.authenticated {
		r.mu.Unlock()
		return false, nil
	}
	if r.scopes != nil && !r.scopes.HasScope("telemetry:write") {
		r.mu.Unlock()
		return false, nil
	}
	r.pruneLocked(now)
	if len(r.sentTimes) >= MaxErrorReportsPerHour {
		r.mu.Unlock()
		return false, nil
	}
	idx := r.findPendingLocked(id)
	if idx < 0 {
		r.mu.Unlock()
		return false, nil
	}
	entry := r.pending[idx]
	r.mu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := r.sink.ReportCollectionError(reqCtx, entry.req)
	if err != nil {
		// Never enqueue an error report about an error-report upload failure.
		log.Printf("WARN telemetry error upload failed (%s): %v", entry.view.Category, err)
		if isClientError(err) {
			r.breaker.DeferRetry(err, DefaultBackoffMax, now)
		} else {
			r.breaker.RecordFailure(err, now)
		}
		r.notifyChange()
		return false, err
	}

	r.breaker.RecordSuccess()
	r.mu.Lock()
	r.pruneLocked(now)
	if rmIdx := r.findPendingLocked(entry.view.ID); rmIdx >= 0 {
		r.pending = append(r.pending[:rmIdx], r.pending[rmIdx+1:]...)
	}
	r.recent[entry.view.ID] = now
	r.sentTimes = append(r.sentTimes, now)
	r.reportedCount++
	r.mu.Unlock()
	r.notifyChange()
	return true, nil
}

// IgnorePending dismisses a staged error report (or the oldest pending entry if id is empty)
// and suppresses identical fingerprints for ErrorDedupeWindow (1 hour).
func (r *ErrorReporter) IgnorePending(id string) bool {
	if r == nil {
		return false
	}
	now := r.now()
	r.mu.Lock()
	r.pruneLocked(now)
	idx := r.findPendingLocked(id)
	if idx < 0 {
		r.mu.Unlock()
		return false
	}
	fp := r.pending[idx].view.ID
	r.pending = append(r.pending[:idx], r.pending[idx+1:]...)
	r.recent[fp] = now
	r.mu.Unlock()
	r.notifyChange()
	return true
}

// SendAllPending uploads staged error reports sequentially, stopping on the first upload error,
// open/backing-off circuit breaker, or hourly cap.
func (r *ErrorReporter) SendAllPending(ctx context.Context) (int, error) {
	if r == nil || r.sink == nil {
		return 0, nil
	}
	snapshot := r.Pending()
	sent := 0
	for _, item := range snapshot {
		ok, err := r.SendPending(ctx, item.ID)
		if err != nil {
			return sent, err
		}
		if !ok {
			break
		}
		sent++
	}
	return sent, nil
}

// IgnoreAllPending dismisses all staged error reports and suppresses identical fingerprints for 1 hour.
func (r *ErrorReporter) IgnoreAllPending() int {
	if r == nil {
		return 0
	}
	now := r.now()
	r.mu.Lock()
	r.pruneLocked(now)
	count := len(r.pending)
	if count == 0 {
		r.mu.Unlock()
		return 0
	}
	for _, entry := range r.pending {
		r.recent[entry.view.ID] = now
	}
	r.pending = nil
	r.mu.Unlock()
	r.notifyChange()
	return count
}

func (r *ErrorReporter) findPendingLocked(id string) int {
	if len(r.pending) == 0 {
		return -1
	}
	if id == "" {
		return 0
	}
	for i := range r.pending {
		if r.pending[i].view.ID == id {
			return i
		}
	}
	return -1
}

func (r *ErrorReporter) pruneLocked(now time.Time) {
	cutoff := now.Add(-ErrorDedupeWindow)
	for k, ts := range r.recent {
		if ts.Before(cutoff) {
			delete(r.recent, k)
		}
	}
	kept := r.sentTimes[:0]
	for _, ts := range r.sentTimes {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	r.sentTimes = kept
}

func (r *ErrorReporter) notifyChange() {
	if r.onChange != nil {
		r.onChange()
	}
}

func isClientError(err error) bool {
	var apiErr *arsenal.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500
}

func categorySubjectLabel(cat string) string {
	switch cat {
	case "killmail":
		return "kill"
	case "location", "map":
		return "system"
	case "mining":
		return "mining yield"
	case "fitting":
		return "fitting"
	case "sitrep":
		return "SITREP"
	case "presence":
		return "status update"
	default:
		return "data"
	}
}

func normalizeCategory(cat string) string {
	switch cat {
	case "killmail", "location", "mining", "map", "fitting", "sitrep", "presence":
		return cat
	default:
		return "other"
	}
}

func fingerprintError(category, errorCode, summary string) string {
	raw, _ := json.Marshal([]string{category, errorCode, normalizeFingerprintText(summary)})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
