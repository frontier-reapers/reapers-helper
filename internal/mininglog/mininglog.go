// Package mininglog converts GhostProtocol `list_game_messages` output into
// EVE Frontier `(mining)` gamelog lines accepted by POST /api/industry/yields.
package mininglog

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// MaxLinesPerBatch matches the Reapers Arsenal per-request limit of 200 entries.
const MaxLinesPerBatch = 200

var (
	minedRE  = regexp.MustCompile(`(?i)\byou\s+mined\s+[\d,]+(?:\.\d+)?\s+units?\s+of\s+\S`)
	markupRE = regexp.MustCompile(`<[^>]+>`)
	spaceRE  = regexp.MustCompile(`\s+`)
)

// Message is one entry of the in-game log window.
type Message struct {
	Time int64
	Kind string
	Text string
}

// Parse extracts messages from a `list_game_messages` response. It accepts the
// array under any of the usual container keys, or as the only array in the response.
func Parse(resp map[string]any) []Message {
	rows := findRows(resp)
	msgs := make([]Message, 0, len(rows))
	for _, row := range rows {
		m, ok := row.(map[string]any)
		if !ok {
			continue
		}
		text, _ := m["text"].(string)
		if strings.TrimSpace(text) == "" {
			continue
		}
		kind, _ := m["kind"].(string)
		msgs = append(msgs, Message{Time: unixSeconds(m["time"]), Kind: kind, Text: text})
	}
	return msgs
}

func findRows(resp map[string]any) []any {
	for _, key := range []string{"messages", "items", "entries", "log"} {
		if rows, ok := resp[key].([]any); ok {
			return rows
		}
	}
	var only []any
	count := 0
	for _, v := range resp {
		if rows, ok := v.([]any); ok {
			only = rows
			count++
		}
	}
	if count == 1 {
		return only
	}
	return nil
}

func unixSeconds(v any) int64 {
	switch x := v.(type) {
	case float64:
		if x > 0 && x < 1e18 {
			return normalizeUnix(int64(x))
		}
	case int64:
		return normalizeUnix(x)
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return normalizeUnix(n)
		}
		if f, err := x.Float64(); err == nil && f > 0 && f < 1e18 {
			return normalizeUnix(int64(f))
		}
	}
	return 0
}

func normalizeUnix(n int64) int64 {
	if n > 1_000_000_000_000 {
		return n / 1000
	}
	return n
}

// CountMining counts parsed messages that match the mining text, regardless of timestamp.
func CountMining(msgs []Message) int {
	count := 0
	for _, m := range msgs {
		if minedRE.MatchString(clean(m.Text)) {
			count++
		}
	}
	return count
}

// Lines returns `(mining)` gamelog lines for mining messages with time >= since,
// oldest first, plus the newest message time seen among them (0 if none).
// Messages without a timestamp are skipped because the server could not dedupe them.
func Lines(msgs []Message, since int64) (lines []string, newest int64) {
	sorted := append([]Message(nil), msgs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time < sorted[j].Time })
	for _, m := range sorted {
		text := clean(m.Text)
		if m.Time <= 0 || m.Time < since || !minedRE.MatchString(text) {
			continue
		}
		stamp := time.Unix(m.Time, 0).UTC().Format("2006.01.02 15:04:05")
		lines = append(lines, fmt.Sprintf("[ %s ] (mining) %s", stamp, text))
		if m.Time > newest {
			newest = m.Time
		}
	}
	return lines, newest
}

func clean(text string) string {
	return strings.TrimSpace(spaceRE.ReplaceAllString(markupRE.ReplaceAllString(text, " "), " "))
}

// Batches splits lines into chunks of at most size entries.
func Batches(lines []string, size int) [][]string {
	if size <= 0 {
		size = MaxLinesPerBatch
	}
	var out [][]string
	for len(lines) > 0 {
		n := size
		if len(lines) < n {
			n = len(lines)
		}
		out = append(out, lines[:n])
		lines = lines[n:]
	}
	return out
}
