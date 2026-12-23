// Package ghost adapts github.com/frontier-reapers/go-ghostprotocol
// with Reapers Helper defaults (program "reapers-helper", read-only "observe" scope).
package ghost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/frontier-reapers/go-ghostprotocol"
)

type (
	CommandRunner      = ghostprotocol.CommandRunner
	EnvCommandRunner   = ghostprotocol.EnvCommandRunner
	ExecRunner         = ghostprotocol.ExecRunner
	WineRuntime        = ghostprotocol.WineRuntime
	ResolvedCLI        = ghostprotocol.ResolvedCLI
	GameClient         = ghostprotocol.GameClient
	KnownSystem        = ghostprotocol.KnownSystem
	KnownSystemsResult = ghostprotocol.KnownSystemsResult
	SystemMapData      = ghostprotocol.SystemMapData
	SystemMapInfo      = ghostprotocol.SystemMapInfo
	ShipSnapshot       = ghostprotocol.ShipSnapshot
)

// ProtocolError represents a structured error payload returned by the GhostProtocol CLI.
type ProtocolError struct {
	Code   string
	Reason string
	Err    error
}

// Error returns the underlying error message or a compact code/reason string.
func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.Reason != "" {
		return fmt.Sprintf("ghostprotocol %s (%s)", e.Code, e.Reason)
	}
	return fmt.Sprintf("ghostprotocol %s", e.Code)
}

// Unwrap returns the underlying error wrapped by ProtocolError.
func (e *ProtocolError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ErrClientUnavailable indicates GhostProtocol confirmed no running game client
// is available for the requested character.
var ErrClientUnavailable = errors.New("ghostprotocol client unavailable")

// IsPipeTimeout reports whether err is a structured GhostProtocol pipe_error with reason timeout.
// It inspects structured ProtocolError fields rather than matching human-readable error text.
func IsPipeTimeout(err error) bool {
	var pe *ProtocolError
	if !errors.As(err, &pe) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(pe.Code), "pipe_error") &&
		strings.EqualFold(strings.TrimSpace(pe.Reason), "timeout")
}

// IsUnknownSystem reports whether err is a structured GhostProtocol game_error
// with reason unknown_system (e.g. querying a system the character has not visited).
func IsUnknownSystem(err error) bool {
	var pe *ProtocolError
	if !errors.As(err, &pe) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(pe.Code), "game_error") &&
		strings.EqualFold(strings.TrimSpace(pe.Reason), "unknown_system")
}

// IsClientUnavailable reports whether err is a confirmed GhostProtocol missing/unavailable
// game client error, using ErrClientUnavailable or structured ProtocolError fields rather
// than inferring from a generic CLI exit status.
func IsClientUnavailable(err error) bool {
	if errors.Is(err, ErrClientUnavailable) {
		return true
	}
	var pe *ProtocolError
	if !errors.As(err, &pe) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(pe.Code))
	reason := strings.ToLower(strings.TrimSpace(pe.Reason))
	switch code {
	case "no_client", "client_not_found", "character_not_found", "client_unavailable":
		return true
	case "pipe_error":
		switch reason {
		case "not_found", "no_client", "client_not_found", "not_running":
			return true
		}
	}
	return false
}

// Client wraps ghostprotocol.Client to preserve structured CLI JSON error fields
// (such as error="pipe_error", reason="timeout") across command calls.
type Client struct {
	*ghostprotocol.Client
}

type protocolErrorSlotKey struct{}

type protocolErrorSlot struct {
	mu     sync.Mutex
	code   string
	reason string
}

func (s *protocolErrorSlot) set(code, reason string) {
	s.mu.Lock()
	s.code = code
	s.reason = reason
	s.mu.Unlock()
}

func (s *protocolErrorSlot) get() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code, s.reason
}

func withProtocolErrorSlot(ctx context.Context) (context.Context, *protocolErrorSlot) {
	if existing, ok := ctx.Value(protocolErrorSlotKey{}).(*protocolErrorSlot); ok && existing != nil {
		return ctx, existing
	}
	slot := &protocolErrorSlot{}
	return context.WithValue(ctx, protocolErrorSlotKey{}, slot), slot
}

func protocolErrorSlotFromContext(ctx context.Context) *protocolErrorSlot {
	slot, _ := ctx.Value(protocolErrorSlotKey{}).(*protocolErrorSlot)
	return slot
}

func wrapProtocolError(err error, slot *protocolErrorSlot) error {
	if err == nil || slot == nil {
		return err
	}
	code, reason := slot.get()
	if code == "" {
		return err
	}
	return &ProtocolError{Code: code, Reason: reason, Err: err}
}

type protocolErrorRunner struct {
	inner CommandRunner
}

func (r protocolErrorRunner) Run(ctx context.Context, name string, args []string, stdin []byte) ([]byte, []byte, error) {
	stdout, stderr, err := r.inner.Run(ctx, name, args, stdin)
	r.capture(ctx, stdout, stderr, err != nil)
	return stdout, stderr, err
}

func (r protocolErrorRunner) RunWithEnv(ctx context.Context, name string, args []string, env []string, stdin []byte) ([]byte, []byte, error) {
	var stdout, stderr []byte
	var err error
	if envRunner, ok := r.inner.(EnvCommandRunner); ok {
		stdout, stderr, err = envRunner.RunWithEnv(ctx, name, args, env, stdin)
	} else {
		stdout, stderr, err = r.inner.Run(ctx, name, args, stdin)
	}
	r.capture(ctx, stdout, stderr, err != nil)
	return stdout, stderr, err
}

func (r protocolErrorRunner) capture(ctx context.Context, stdout, stderr []byte, failed bool) {
	slot := protocolErrorSlotFromContext(ctx)
	if slot == nil {
		return
	}
	if code, reason, ok := parseProtocolErrorPayload(stderr, failed); ok {
		slot.set(code, reason)
		return
	}
	if code, reason, ok := parseProtocolErrorPayload(stdout, failed); ok {
		slot.set(code, reason)
	}
}

func parseProtocolErrorPayload(raw []byte, allowWithoutOK bool) (string, string, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\ufeff")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "", false
	}
	var payload map[string]any
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return "", "", false
	}
	if okVal, hasOK := payload["ok"].(bool); hasOK {
		if okVal {
			return "", "", false
		}
	} else if !allowWithoutOK {
		return "", "", false
	}

	var code, reason string
	switch errField := payload["error"].(type) {
	case string:
		code = strings.TrimSpace(errField)
	case map[string]any:
		code, reason = extractProtocolErrorFields(errField)
		if dataMap, ok := errField["data"].(map[string]any); ok {
			dCode, dReason := extractProtocolErrorFields(dataMap)
			if code == "" {
				code = dCode
			}
			if reason == "" {
				reason = dReason
			}
		}
	}
	if dataMap, ok := payload["data"].(map[string]any); ok {
		dCode, dReason := extractProtocolErrorFields(dataMap)
		if code == "" {
			code = dCode
		}
		if reason == "" {
			reason = dReason
		}
	}
	if reason == "" {
		reason = extractProtocolReason(payload)
	}
	if code == "" {
		return "", "", false
	}
	return code, reason, true
}

func extractProtocolErrorFields(m map[string]any) (string, string) {
	code := anyString(m["code"])
	if code == "" {
		code = anyString(m["error"])
	}
	return code, extractProtocolReason(m)
}

func extractProtocolReason(m map[string]any) string {
	if r := anyString(m["reason"]); r != "" {
		return r
	}
	if detail, ok := m["detail"].(map[string]any); ok {
		if r := anyString(detail["reason"]); r != "" {
			return r
		}
	}
	if details, ok := m["details"].(map[string]any); ok {
		if r := anyString(details["reason"]); r != "" {
			return r
		}
	}
	return ""
}

// NewClient constructs a GhostProtocol CLI client defaulting to program
// "reapers-helper", scope "observe", and honoring REAPERS_HELPER_WINE.
func NewClient(cli ResolvedCLI, program, scopes string, runner CommandRunner) *Client {
	if program == "" {
		program = "reapers-helper"
	}
	if scopes == "" {
		scopes = "observe"
	}
	if runner == nil {
		runner = ExecRunner{}
	}
	c := ghostprotocol.NewClient(cli, program, scopes, protocolErrorRunner{inner: runner})
	if envWine := strings.TrimSpace(os.Getenv("REAPERS_HELPER_WINE")); envWine != "" {
		c.SetWineBinOverride(envWine)
	}
	return &Client{Client: c}
}

// Call invokes a GhostProtocol command and wraps structured JSON error payloads in *ProtocolError.
func (c *Client) Call(ctx context.Context, character, command string, arguments map[string]any) (map[string]any, error) {
	ctx, slot := withProtocolErrorSlot(ctx)
	res, err := c.Client.Call(ctx, character, command, arguments)
	return res, wrapProtocolError(err, slot)
}

// ListKnownSystems wraps structured GhostProtocol errors from list_known_systems.
func (c *Client) ListKnownSystems(ctx context.Context, character string) (*KnownSystemsResult, error) {
	ctx, slot := withProtocolErrorSlot(ctx)
	res, err := c.Client.ListKnownSystems(ctx, character)
	return res, wrapProtocolError(err, slot)
}

// GetSystemMap wraps structured GhostProtocol errors from get_system_map.
func (c *Client) GetSystemMap(ctx context.Context, character, solarSystemID string) (*SystemMapData, error) {
	ctx, slot := withProtocolErrorSlot(ctx)
	res, err := c.Client.GetSystemMap(ctx, character, solarSystemID)
	return res, wrapProtocolError(err, slot)
}

// GetMapInfo wraps structured GhostProtocol errors from get_map_info.
func (c *Client) GetMapInfo(ctx context.Context, character, solarSystemID string) (*SystemMapInfo, error) {
	ctx, slot := withProtocolErrorSlot(ctx)
	res, err := c.Client.GetMapInfo(ctx, character, solarSystemID)
	return res, wrapProtocolError(err, slot)
}

// ListKillReports wraps structured GhostProtocol errors from list_kill_reports.
func (c *Client) ListKillReports(ctx context.Context, character, kind string) (map[string]any, error) {
	ctx, slot := withProtocolErrorSlot(ctx)
	res, err := c.Client.ListKillReports(ctx, character, kind)
	return res, wrapProtocolError(err, slot)
}

// ResolveCLI locates ghostprotocol/armyofone/swarm across Windows, macOS, and Linux (Wine/Lutris/Proton/WSL).
func ResolveCLI(explicitPath, server string) ResolvedCLI {
	return ghostprotocol.ResolveCLI(explicitPath, server)
}

// ResolveCLIWith resolves the CLI using injected platform probes (for deterministic tests).
func ResolveCLIWith(
	goos, explicitPath, server, home, winePrefix string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	return ghostprotocol.ResolveCLIWith(goos, explicitPath, server, home, winePrefix, exists, lookPath)
}

// ResolveCLIWithDrives resolves the CLI using injected platform probes and Windows fixed drive letters.
func ResolveCLIWithDrives(
	goos, explicitPath, server, home, winePrefix string,
	drives []string,
	exists func(string) bool,
	lookPath func(string) (string, error),
) ResolvedCLI {
	return ghostprotocol.ResolveCLIWithDrives(goos, explicitPath, server, home, winePrefix, drives, exists, lookPath)
}

// ResolveCLIFromClientExe locates a sibling GhostProtocol CLI next to a running EVE Frontier client executable.
func ResolveCLIFromClientExe(clientExePath, server string) (ResolvedCLI, bool) {
	return ghostprotocol.ResolveCLIFromClientExe(clientExePath, server)
}

// ResolveCLIFromClientExeWith resolves a sibling GhostProtocol CLI next to clientExePath using an injected probe.
func ResolveCLIFromClientExeWith(goos, clientExePath, server string, exists func(string) bool) (ResolvedCLI, bool) {
	return ghostprotocol.ResolveCLIFromClientExeWith(goos, clientExePath, server, exists)
}

// VisibleShip describes another player ship rendered by the EVE Frontier client via `list_ships`.
type VisibleShip struct {
	PilotID   string  `json:"pilotId"`
	PilotName string  `json:"pilotName"`
	Name      string  `json:"name,omitempty"`
	TypeName  string  `json:"typeName,omitempty"`
	DistanceM float64 `json:"distanceM"`
	NPC       bool    `json:"npc"`
	IFF       string  `json:"iff,omitempty"`
}

// Caller abstracts invoking a named GhostProtocol command.
type Caller interface {
	Call(ctx context.Context, character, command string, arguments map[string]any) (map[string]any, error)
}

// ListVisibleShips queries `list_ships` (observe scope) and returns visible player ships.
// Transient non-space errors (`not_in_space`, `system_loading`) return an empty slice without error.
// Confirmed missing-client structured errors are wrapped with ErrClientUnavailable.
func ListVisibleShips(ctx context.Context, caller Caller, character string) ([]VisibleShip, error) {
	resp, err := caller.Call(ctx, character, "list_ships", nil)
	if err != nil {
		if IsClientUnavailable(err) {
			if errors.Is(err, ErrClientUnavailable) {
				return nil, err
			}
			return nil, fmt.Errorf("%w: %w", ErrClientUnavailable, err)
		}
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not_in_space") || strings.Contains(msg, "system_loading") {
			return nil, nil
		}
		return nil, err
	}
	return ParseVisibleShips(resp), nil
}

// ParseVisibleShips extracts non-NPC player ships from a GhostProtocol `list_ships` payload.
func ParseVisibleShips(resp map[string]any) []VisibleShip {
	rawShips, ok := resp["ships"].([]any)
	if !ok {
		return nil
	}
	var out []VisibleShip
	for _, entry := range rawShips {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if npc, ok := m["npc"].(bool); ok && npc {
			continue
		}
		pilotID := anyIDString(m["pilot_id"])
		pilotName := anyString(m["pilot_name"])
		if pilotID == "" && pilotName == "" {
			continue
		}
		out = append(out, VisibleShip{
			PilotID:   pilotID,
			PilotName: pilotName,
			Name:      anyString(m["name"]),
			TypeName:  anyString(m["type_name"]),
			DistanceM: anyFloat(m["distance"]),
			NPC:       false,
			IFF:       anyString(m["iff"]),
		})
	}
	return out
}

func anyString(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

const maxSafeFloatInt = 1 << 53

func anyIDString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x != math.Trunc(x) || math.Abs(x) >= maxSafeFloatInt {
			return ""
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return strings.TrimSpace(x.String())
	default:
		return ""
	}
}

func anyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

const (
	maxShowInfoAttributes     = 200
	maxShowInfoTitleRunes     = 120
	maxShowInfoDescRunes      = 2000
	maxShowInfoAttrNameRunes  = 120
	maxShowInfoAttrValueRunes = 160
)

// ShowInfoAttribute represents one row from GhostProtocol `show_info.attributes[]`,
// preserving the game's pre-formatted value string verbatim.
type ShowInfoAttribute struct {
	AttributeID *int   `json:"attributeId"`
	Name        string `json:"name"`
	Value       string `json:"value"`
}

// ShowInfo represents a bounded, sanitized ship Show Info snapshot from GhostProtocol.
type ShowInfo struct {
	Title       string              `json:"title"`
	TypeID      int                 `json:"typeId"`
	ItemID      *string             `json:"itemId"`
	Description string              `json:"description"`
	Attributes  []ShowInfoAttribute `json:"attributes"`
}

// ShipItemIDFromState extracts the active ship's exact uint64 decimal item_id from
// `get_ship_state`. It never falls back to type_id.
func ShipItemIDFromState(shipState map[string]any) (string, bool) {
	if shipState == nil {
		return "", false
	}
	return parsePositiveUint64String(shipState["ship_item_id"])
}

// GetShipShowInfo queries `show_info(item_id=<ship_item_id>)` for the active ship.
// It never calls `show_info` with `type_id`.
func (c *Client) GetShipShowInfo(ctx context.Context, character string, shipState map[string]any) (*ShowInfo, error) {
	return GetShipShowInfo(ctx, c, character, shipState)
}

// GetShipShowInfo queries `show_info` using `ship_item_id` from `shipState` (never `type_id`).
func GetShipShowInfo(ctx context.Context, caller Caller, character string, shipState map[string]any) (*ShowInfo, error) {
	if caller == nil {
		return nil, errors.New("ghostprotocol caller unavailable")
	}
	itemID, ok := ShipItemIDFromState(shipState)
	if !ok {
		return nil, errors.New("get_ship_state missing valid ship_item_id")
	}
	resp, err := caller.Call(ctx, character, "show_info", map[string]any{
		"item_id": json.Number(itemID),
	})
	if err != nil {
		return nil, err
	}
	return ParseShowInfo(resp, shipState)
}

// ParseShowInfo converts a GhostProtocol `show_info` response into a bounded ShowInfo snapshot.
func ParseShowInfo(resp, shipState map[string]any) (*ShowInfo, error) {
	if resp == nil {
		return nil, errors.New("empty show_info response")
	}
	title := cleanShowInfoText(rawString(resp["title"]), maxShowInfoTitleRunes, false)
	if title == "" {
		return nil, errors.New("show_info response missing title")
	}
	typeID, ok := parseShowInfoIntRange(resp["type_id"], 1, math.MaxInt32)
	if !ok {
		typeID, ok = parseShowInfoIntRange(shipState["type_id"], 1, math.MaxInt32)
	}
	if !ok {
		return nil, errors.New("show_info response missing valid type_id")
	}
	var itemIDPtr *string
	if itemID, ok := parsePositiveUint64String(resp["item_id"]); ok {
		itemIDPtr = &itemID
	}
	description := cleanShowInfoText(rawString(resp["description"]), maxShowInfoDescRunes, true)

	attrs := make([]ShowInfoAttribute, 0)
	if rawAttrs, ok := resp["attributes"].([]any); ok {
		for _, entry := range rawAttrs {
			if len(attrs) >= maxShowInfoAttributes {
				break
			}
			m, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			name := cleanShowInfoText(rawString(m["name"]), maxShowInfoAttrNameRunes, false)
			value := cleanShowInfoText(rawString(m["value"]), maxShowInfoAttrValueRunes, false)
			if name == "" || value == "" {
				continue
			}
			var attrID *int
			if idVal, ok := parseShowInfoIntRange(m["attribute_id"], 0, math.MaxInt32); ok {
				v := idVal
				attrID = &v
			}
			attrs = append(attrs, ShowInfoAttribute{
				AttributeID: attrID,
				Name:        name,
				Value:       value,
			})
		}
	}

	return &ShowInfo{
		Title:       title,
		TypeID:      typeID,
		ItemID:      itemIDPtr,
		Description: description,
		Attributes:  attrs,
	}, nil
}

func rawString(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func cleanShowInfoText(s string, maxUnits int, allowMultiline bool) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == 0x7f {
			continue
		}
		if r < 0x20 {
			if allowMultiline && (r == '\n' || r == '\r' || r == '\t') {
				b.WriteRune(r)
			} else if r == '\t' || r == '\n' || r == '\r' {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(out) <= maxUnits {
		return out
	}
	runes := []rune(out)
	return strings.TrimSpace(string(runes[:maxUnits]))
}

func parsePositiveUint64String(v any) (string, bool) {
	var raw string
	switch x := v.(type) {
	case string:
		raw = strings.TrimSpace(x)
	case json.Number:
		raw = strings.TrimSpace(x.String())
	case int:
		if x <= 0 {
			return "", false
		}
		return strconv.Itoa(x), true
	case int64:
		if x <= 0 {
			return "", false
		}
		return strconv.FormatInt(x, 10), true
	case uint64:
		if x == 0 {
			return "", false
		}
		return strconv.FormatUint(x, 10), true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 || x != math.Trunc(x) || x >= maxSafeFloatInt {
			return "", false
		}
		return strconv.FormatFloat(x, 'f', -1, 64), true
	default:
		return "", false
	}
	if len(raw) == 0 || len(raw) > 20 || raw[0] < '1' || raw[0] > '9' {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return "", false
		}
	}
	if _, err := strconv.ParseUint(raw, 10, 64); err != nil {
		return "", false
	}
	return raw, true
}

func parseShowInfoIntRange(v any, minVal, maxVal int) (int, bool) {
	var n int64
	switch x := v.(type) {
	case int:
		n = int64(x)
	case int64:
		n = x
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x != math.Trunc(x) || math.Abs(x) >= maxSafeFloatInt {
			return 0, false
		}
		n = int64(x)
	case json.Number:
		parsed, err := x.Int64()
		if err != nil {
			return 0, false
		}
		n = parsed
	default:
		return 0, false
	}
	if n < int64(minVal) || n > int64(maxVal) {
		return 0, false
	}
	return int(n), true
}
