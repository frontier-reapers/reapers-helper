// Package fitwatch decides when to offer submitting the player's current ship
// fit to Reapers Arsenal. A fit is "on Arsenal" when ANY saved tribe fitting has
// identical content (see fitting.Fingerprint); names and authors are ignored.
package fitwatch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/frontier-reapers/reapers-helper/internal/arsenal"
	"github.com/frontier-reapers/reapers-helper/internal/fitting"
	"github.com/frontier-reapers/reapers-helper/internal/ghost"
)

// Prompt kinds.
const (
	KindSubmit      = "submit"
	KindUnsupported = "unsupported"
)

// MaxCandidates bounds how many saved fittings are downloaded per check.
const MaxCandidates = 10

// IssueRepo is where unsupported-hull reports are filed.
const IssueRepo = "Scetrov/reapers-arsenal"

// Prompt is shown to the user as a banner.
type Prompt struct {
	Kind         string   `json:"kind"`
	Fingerprint  string   `json:"fingerprint"`
	ShipName     string   `json:"shipName,omitempty"`
	AssemblyName string   `json:"assemblyName,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	Unsupported  []string `json:"unsupported,omitempty"`
}

// Snapshotter reads the live ship from GhostProtocol.
type Snapshotter interface {
	GetShipSnapshot(ctx context.Context, character string) (*ghost.ShipSnapshot, error)
}

// Server lists and reads saved fittings.
type Server interface {
	ListFittings(ctx context.Context) ([]arsenal.SavedFittingSummary, error)
	GetFitting(ctx context.Context, id string) (*arsenal.FittingDetail, error)
}

type cachedDetail struct {
	version     int
	fingerprint string
}

// Watcher compares the current fit with Reapers Arsenal.
type Watcher struct {
	ghost  Snapshotter
	server Server

	mu       sync.Mutex
	known    map[string]bool
	declined map[string]bool
	details  map[string]cachedDetail
	warned   map[string]bool
}

// New constructs a Watcher.
func New(g Snapshotter, s Server) *Watcher {
	return &Watcher{
		ghost: g, server: s,
		known: map[string]bool{}, declined: map[string]bool{},
		details: map[string]cachedDetail{}, warned: map[string]bool{},
	}
}

// MarkKnown records that a fit is on Arsenal (after a successful submit).
func (w *Watcher) MarkKnown(fingerprint string) {
	w.mu.Lock()
	w.known[fingerprint] = true
	w.mu.Unlock()
}

// Decline suppresses a prompt for this fingerprint until the helper restarts.
func (w *Watcher) Decline(fingerprint string) {
	w.mu.Lock()
	w.declined[fingerprint] = true
	w.mu.Unlock()
}

// Check reads the live fit and returns a prompt when one is warranted.
// dismissed reports fingerprints the user chose never to be asked about again.
func (w *Watcher) Check(ctx context.Context, character string, dismissed func(string) bool) (*Prompt, error) {
	snap, err := w.ghost.GetShipSnapshot(ctx, character)
	if err != nil {
		return nil, fmt.Errorf("read ship: %w", err)
	}
	insp := fitting.BuildFromSnapshot(snap, "", "")
	if !insp.CanSubmit || insp.Payload == nil {
		return w.unsupportedOrNil(insp), nil
	}
	fp := fitting.Fingerprint(fitting.ContentFromPayload(insp.Payload))
	if w.isSuppressed(fp, dismissed) {
		return nil, nil
	}
	onServer, err := w.onServer(ctx, insp.Payload, fp)
	if err != nil {
		return nil, err
	}
	if onServer {
		w.MarkKnown(fp)
		return nil, nil
	}
	return &Prompt{
		Kind: KindSubmit, Fingerprint: fp, ShipName: insp.ShipName, AssemblyName: insp.AssemblyName,
		Summary: fmt.Sprintf("%d modules, %d sections", len(insp.MappedItems), insp.SectionCount),
	}, nil
}

func (w *Watcher) isSuppressed(fp string, dismissed func(string) bool) bool {
	w.mu.Lock()
	suppressed := w.known[fp] || w.declined[fp]
	w.mu.Unlock()
	return suppressed || (dismissed != nil && dismissed(fp))
}

func (w *Watcher) unsupportedOrNil(insp fitting.Inspection) *Prompt {
	if len(insp.Unsupported) == 0 {
		if insp.DeferredReason != "" {
			w.warnOnce("unmappable:"+insp.DeferredReason, "WARN fit prompt: current fit cannot be mapped: %s", insp.DeferredReason)
		}
		return nil
	}
	sum := sha256.Sum256([]byte(strings.Join(insp.Unsupported, "|")))
	fp := "unsupported:" + hex.EncodeToString(sum[:8])
	w.warnOnce(fp, "WARN fit prompt: unsupported hull/assembly: %s", strings.Join(insp.Unsupported, ", "))
	w.mu.Lock()
	declined := w.declined[fp]
	w.mu.Unlock()
	if declined {
		return nil
	}
	return &Prompt{Kind: KindUnsupported, Fingerprint: fp, ShipName: insp.ShipName, AssemblyName: insp.ShipType, Unsupported: insp.Unsupported}
}

func (w *Watcher) warnOnce(key, format string, args ...any) {
	w.mu.Lock()
	seen := w.warned[key]
	w.warned[key] = true
	w.mu.Unlock()
	if !seen {
		log.Printf(format, args...)
	}
}

// onServer reports whether any saved fitting has identical content.
func (w *Watcher) onServer(ctx context.Context, payload *arsenal.FittingPayload, fp string) (bool, error) {
	list, err := w.server.ListFittings(ctx)
	if err != nil {
		return false, fmt.Errorf("list fittings: %w", err)
	}
	var fetch []arsenal.SavedFittingSummary
	for _, s := range list {
		if cached, ok := w.cached(s.ID, s.Version); ok {
			if cached == fp {
				return true, nil
			}
			continue
		}
		if fitting.Prefilter(s, payload) {
			fetch = append(fetch, s)
		}
	}
	sort.SliceStable(fetch, func(i, j int) bool { return fetch[i].UpdatedAt > fetch[j].UpdatedAt })
	if len(fetch) > MaxCandidates {
		log.Printf("WARN fit prompt: %d candidate fittings, comparing the newest %d", len(fetch), MaxCandidates)
		fetch = fetch[:MaxCandidates]
	}
	for _, s := range fetch {
		detail, err := w.server.GetFitting(ctx, s.ID)
		if err != nil {
			return false, fmt.Errorf("get fitting %s: %w", s.ID, err)
		}
		got := fitting.Fingerprint(fitting.ContentFromDetail(detail))
		w.mu.Lock()
		w.details[s.ID] = cachedDetail{version: s.Version, fingerprint: got}
		w.mu.Unlock()
		if got == fp {
			return true, nil
		}
	}
	return false, nil
}

func (w *Watcher) cached(id string, version int) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c, ok := w.details[id]
	if !ok || c.version != version {
		return "", false
	}
	return c.fingerprint, true
}

// IssueURL builds a prefilled GitHub "new issue" link reporting an unsupported hull/assembly.
func IssueURL(p Prompt, helperVersion string) string {
	title := "Fitting: unsupported hull/assembly"
	if len(p.Unsupported) > 0 {
		title += " - " + p.Unsupported[0]
	}
	var b strings.Builder
	b.WriteString("Reapers Helper could not map the current ship fit because the hull/assembly is not in the Reapers Arsenal fitting catalog.\n\n")
	b.WriteString("**Unsupported sections**\n")
	for _, u := range p.Unsupported {
		b.WriteString("- " + u + "\n")
	}
	if p.ShipName != "" {
		b.WriteString("\n**Ship:** " + p.ShipName + "\n")
	}
	b.WriteString("**Reapers Helper:** " + helperVersion + "\n\n")
	b.WriteString("Please add support for this hull/assembly. (Feature request / bug)\n")
	q := url.Values{}
	q.Set("title", title)
	q.Set("body", b.String())
	return "https://github.com/" + IssueRepo + "/issues/new?" + q.Encode()
}
