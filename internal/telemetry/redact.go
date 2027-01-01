package telemetry

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// RedactedMarker is the canonical replacement token for scrubbed values.
const RedactedMarker = "## REDACTED ##"

var (
	redactedNameKeys = map[string]bool{
		"name": true, "character_name": true, "charactername": true,
		"pilot_name": true, "pilotname": true, "owner_name": true, "ownername": true,
		"victim": true, "victim_name": true, "attacker": true, "attacker_name": true,
		"subject": true, "subjectname": true, "subject_name": true,
		"character": true, "pilot": true, "user": true, "username": true,
		"discord_username": true, "display_name": true, "author": true,
		"killer": true, "killer_name": true,
		"character_id": true, "characterid": true,
		"victim_character_id": true, "victimcharacterid": true,
		"victim_id": true, "victimid": true,
		"attacker_id": true, "attackerid": true,
		"killer_id": true, "killerid": true,
	}
	bearerRE        = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/-]+=*`)
	jwtRE           = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	emailRE         = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	winHomeRE       = regexp.MustCompile(`(?i)([A-Za-z]:[\\/]+Users[\\/]+|(?:\\\\|//)[^\\/\s"']+[\\/]+[^\\/\s"']+[\\/]+Users[\\/]+)[^\\/\s"']+`)
	unixHomeRE      = regexp.MustCompile(`(?i)(/(?:home|users)/|/mnt/[a-z]/users/)[^/\s"']+`)
	walletRE        = regexp.MustCompile(`0x[0-9a-fA-F]{40,64}`)
	opaqueTokenRE   = regexp.MustCompile(`\b[A-Za-z0-9_-]{32,}\b`)
	ipv4CandidateRE = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	ipv6RE          = regexp.MustCompile(`(?i)(?:(?:[0-9a-f]{1,4}:){3,7}[0-9a-f]{1,4}|(?:[0-9a-f]{1,4}:){1,7}:|(?:[0-9a-f]{1,4}:){1,6}:[0-9a-f]{1,4}|(?:[0-9a-f]{1,4}:){1,5}(?::[0-9a-f]{1,4}){1,2}|(?:[0-9a-f]{1,4}:){1,4}(?::[0-9a-f]{1,4}){1,3}|(?:[0-9a-f]{1,4}:){1,3}(?::[0-9a-f]{1,4}){1,4}|(?:[0-9a-f]{1,4}:){1,2}(?::[0-9a-f]{1,4}){1,5}|[0-9a-f]{1,4}:(?::[0-9a-f]{1,4}){1,6}|:(?::[0-9a-f]{1,4}){1,7})`)
	jsonNameRE      = buildJSONNameRE()
	jsonNumIDRE     = buildJSONNumericIDRE()
	quotedRoleRE    = regexp.MustCompile(`(?i)\b(pilot|character|victim|attacker|killer|owner|user|player)\s+(?:"[^"\r\n]{1,80}"|'[^'\r\n]{1,80}')`)
	kmLineRE        = regexp.MustCompile(`(?im)((?:^|\r?\n|\\[rn]|")(?:victim|name|attacker|killer|involved|final\s*blow|pilot)\s*:\s*)(?:[^\r\n"\\]|\\[^rn])+`)
	uuidRE          = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	isoTSRE         = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}t\d{2}:\d{2}:\d{2}(?:\.\d+)?z?\b`)
	digitsRE        = regexp.MustCompile(`\b\d+\b`)
	multiSpace      = regexp.MustCompile(`\s+`)
)

func sortedRedactedKeys() string {
	keys := make([]string, 0, len(redactedNameKeys))
	for k := range redactedNameKeys {
		keys = append(keys, regexp.QuoteMeta(k))
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	return strings.Join(keys, "|")
}

func buildJSONNameRE() *regexp.Regexp {
	return regexp.MustCompile(`(?i)("(` + sortedRedactedKeys() + `)"\s*:\s*")[^"]*(")`)
}

func buildJSONNumericIDRE() *regexp.Regexp {
	return regexp.MustCompile(`(?i)("(` + sortedRedactedKeys() + `)"\s*:\s*)(?:0x[0-9a-f]+|\d+)`)
}

type compiledName struct {
	re         *regexp.Regexp
	checkLeft  bool
	checkRight bool
}

// Redactor scrubs sensitive strings and known player/character names with RedactedMarker.
type Redactor struct {
	mu    sync.RWMutex
	names []compiledName
}

// NewRedactor creates a Redactor initialized with optional known names.
func NewRedactor(initialNames ...string) *Redactor {
	r := &Redactor{}
	if len(initialNames) > 0 {
		r.SetKnownNames(initialNames)
	}
	return r
}

// SetKnownNames replaces the dynamic list of known character/player names to scrub.
// Names shorter than 3 characters are skipped to avoid false-positive redactions.
func (r *Redactor) SetKnownNames(names []string) {
	seen := map[string]bool{}
	var uniq []string
	for _, raw := range names {
		trimmed := strings.TrimSpace(raw)
		if utf8.RuneCountInString(trimmed) < 3 {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		uniq = append(uniq, trimmed)
	}
	// Replace longest names first to avoid partial leftovers.
	sort.Slice(uniq, func(i, j int) bool { return len(uniq[i]) > len(uniq[j]) })
	compiled := make([]compiledName, 0, len(uniq))
	for _, name := range uniq {
		if re, err := regexp.Compile(`(?i)` + regexp.QuoteMeta(name)); err == nil {
			first, _ := utf8.DecodeRuneInString(name)
			last, _ := utf8.DecodeLastRuneInString(name)
			compiled = append(compiled, compiledName{
				re:         re,
				checkLeft:  isWordRune(first),
				checkRight: isWordRune(last),
			})
		}
	}
	r.mu.Lock()
	r.names = compiled
	r.mu.Unlock()
}

// ScrubText replaces sensitive patterns and known names in raw with RedactedMarker.
func (r *Redactor) ScrubText(raw string) string {
	out := bearerRE.ReplaceAllString(raw, "Bearer "+RedactedMarker)
	out = jwtRE.ReplaceAllString(out, RedactedMarker)
	out = emailRE.ReplaceAllString(out, RedactedMarker)
	out = winHomeRE.ReplaceAllString(out, "${1}"+RedactedMarker)
	out = unixHomeRE.ReplaceAllString(out, "${1}"+RedactedMarker)
	out = walletRE.ReplaceAllString(out, RedactedMarker)
	out = scrubOpaqueTokens(out)
	out = scrubValidIPv4(out)
	out = ipv6RE.ReplaceAllString(out, RedactedMarker)
	out = jsonNameRE.ReplaceAllString(out, "${1}"+RedactedMarker+"${3}")
	out = jsonNumIDRE.ReplaceAllString(out, `${1}"`+RedactedMarker+`"`)
	out = quotedRoleRE.ReplaceAllString(out, `${1} "`+RedactedMarker+`"`)
	out = kmLineRE.ReplaceAllString(out, "${1}"+RedactedMarker)
	r.mu.RLock()
	nameREs := r.names
	r.mu.RUnlock()
	for _, cn := range nameREs {
		out = replaceWordBounded(out, cn, RedactedMarker)
	}
	return out
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func replaceWordBounded(s string, cn compiledName, repl string) string {
	matches := cn.re.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		if cn.checkLeft && start > 0 {
			r, _ := utf8.DecodeLastRuneInString(s[:start])
			if isWordRune(r) {
				continue
			}
		}
		if cn.checkRight && end < len(s) {
			r, _ := utf8.DecodeRuneInString(s[end:])
			if isWordRune(r) {
				continue
			}
		}
		b.WriteString(s[prev:start])
		b.WriteString(repl)
		prev = end
	}
	if prev == 0 {
		return s
	}
	b.WriteString(s[prev:])
	return b.String()
}

func scrubValidIPv4(s string) string {
	matches := ipv4CandidateRE.FindAllStringIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		if start > 0 {
			r, _ := utf8.DecodeLastRuneInString(s[:start])
			if r == '.' || unicode.IsDigit(r) || unicode.IsLetter(r) {
				continue
			}
		}
		if end < len(s) {
			r, _ := utf8.DecodeRuneInString(s[end:])
			if r == '.' || unicode.IsDigit(r) {
				continue
			}
		}
		if !validIPv4Octets(s[start:end]) {
			continue
		}
		b.WriteString(s[prev:start])
		b.WriteString(RedactedMarker)
		prev = end
	}
	if prev == 0 {
		return s
	}
	b.WriteString(s[prev:])
	return b.String()
}

func validIPv4Octets(candidate string) bool {
	parts := strings.Split(candidate, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

func scrubOpaqueTokens(s string) string {
	return opaqueTokenRE.ReplaceAllStringFunc(s, func(tok string) string {
		hasLetter, hasDigit := false, false
		for _, r := range tok {
			switch {
			case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
				hasLetter = true
			case r >= '0' && r <= '9':
				hasDigit = true
			}
		}
		if hasLetter && hasDigit {
			return RedactedMarker
		}
		return tok
	})
}

// ScrubDetail returns a copy of detail with sensitive keys and values redacted.
func (r *Redactor) ScrubDetail(detail map[string]any) map[string]any {
	if len(detail) == 0 {
		return nil
	}
	return r.scrubMap(detail, 0)
}

func (r *Redactor) scrubMap(m map[string]any, depth int) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if redactedNameKeys[strings.ToLower(strings.TrimSpace(k))] {
			out[k] = RedactedMarker
			continue
		}
		out[k] = r.scrubAny(v, depth+1)
	}
	return out
}

func (r *Redactor) scrubAny(v any, depth int) any {
	if depth > 5 {
		return RedactedMarker
	}
	switch x := v.(type) {
	case string:
		return truncateRunes(r.ScrubText(x), 512)
	case []string:
		out := make([]string, 0, min(len(x), 25))
		for i, s := range x {
			if i >= 25 {
				break
			}
			out = append(out, truncateRunes(r.ScrubText(s), 128))
		}
		return out
	case []any:
		out := make([]any, 0, min(len(x), 25))
		for i, item := range x {
			if i >= 25 {
				break
			}
			out = append(out, r.scrubAny(item, depth+1))
		}
		return out
	case map[string]any:
		return r.scrubMap(x, depth)
	case bool, int, int64, float64, nil:
		return x
	default:
		return nil
	}
}

func normalizeFingerprintText(s string) string {
	out := strings.ToLower(s)
	out = uuidRE.ReplaceAllString(out, "#uuid")
	out = isoTSRE.ReplaceAllString(out, "#ts")
	out = digitsRE.ReplaceAllString(out, "#n")
	out = multiSpace.ReplaceAllString(out, " ")
	return strings.TrimSpace(out)
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
