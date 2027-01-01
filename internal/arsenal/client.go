// Package arsenal provides a typed HTTP client for the Reapers Arsenal Member API.
package arsenal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/frontier-reapers/reapers-helper/internal/killmail"
)

// TokenProvider supplies a current OAuth Bearer access token.
type TokenProvider interface {
	AccessToken(ctx context.Context) (string, error)
}

type rejectedTokenRefresher interface {
	RefreshRejectedAccessToken(ctx context.Context, rejected string) (string, error)
}

type tokenScopeChecker interface {
	AccessTokenHasScopes(token string, scopes ...string) bool
}

const (
	maxAPIErrorRawRunes     = 300
	maxAPIErrorPayloadRunes = 1024
)

// APIError represents an HTTP error response from Reapers Arsenal.
type APIError struct {
	StatusCode  int
	Code        string
	Description string
	Raw         string
	Method      string
	Path        string
	RequestBody string
	RetryAfter  time.Duration
}

const maxRetryAfter = 15 * time.Minute

// IsRateLimited reports whether err is an HTTP 429 rate-limit response.
func IsRateLimited(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests
}

// RetryAfterDuration returns the parsed server Retry-After duration from err when positive.
func RetryAfterDuration(err error) (time.Duration, bool) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter <= 0 {
		return 0, false
	}
	return apiErr.RetryAfter, true
}

func parseRetryAfter(header string, now time.Time) time.Duration {
	raw := strings.TrimSpace(header)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := when.Sub(now)
		if d <= 0 {
			return 0
		}
		if d > maxRetryAfter {
			return maxRetryAfter
		}
		return d
	}
	return 0
}

func truncateString(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "reapers-arsenal API %d", e.StatusCode)
	if e.Code != "" {
		fmt.Fprintf(&b, " (%s)", e.Code)
	}
	if e.Method != "" && e.Path != "" {
		fmt.Fprintf(&b, " [%s %s]", e.Method, e.Path)
	} else if e.Path != "" {
		fmt.Fprintf(&b, " [%s]", e.Path)
	}
	if detail := truncateString(e.Raw, maxAPIErrorRawRunes); detail != "" {
		fmt.Fprintf(&b, ": %s", detail)
	}
	if reqPayload := truncateString(e.RequestBody, maxAPIErrorPayloadRunes); reqPayload != "" {
		fmt.Fprintf(&b, " (payload: %s)", reqPayload)
	}
	return b.String()
}

// IsUnauthorized reports whether the error is a 401 authentication failure.
func IsUnauthorized(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized
}

// IsCharacterAccessDenied reports whether err is an authoritative server denial
// of character or telemetry access (distinct from a refreshable 401 expiry or
// transient server/network error).
func IsCharacterAccessDenied(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.Code))
	switch apiErr.StatusCode {
	case http.StatusForbidden:
		switch code {
		case "character_required",
			"telemetry_not_eligible",
			"telemetry_consent_required",
			"insufficient_scope",
			"character_unauthorized",
			"character_revoked",
			"access_denied":
			return true
		}
	case http.StatusUnauthorized:
		switch code {
		case "invalid_grant", "token_revoked", "grant_revoked", "character_revoked":
			return true
		case "invalid_token":
			return strings.EqualFold(apiErrorDescription(apiErr), "character access is not currently authorized")
		}
	}
	return false
}

func apiErrorDescription(apiErr *APIError) string {
	if desc := strings.TrimSpace(apiErr.Description); desc != "" {
		return desc
	}
	raw := strings.TrimSpace(apiErr.Raw)
	if raw == "" || raw[0] != '{' {
		return ""
	}
	var errEnv struct {
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal([]byte(raw), &errEnv); err != nil {
		return ""
	}
	return strings.TrimSpace(errEnv.ErrorDescription)
}

// IsWorldChanged reports whether the error is a 409 world_changed conflict.
func IsWorldChanged(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict && apiErr.Code == "world_changed"
}

// IsDuplicateKill reports whether a killmail submission already exists.
func IsDuplicateKill(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict &&
		(apiErr.Code == "kill_already_exists" || apiErr.Code == "kill_deleted")
}

// AccountCharacter is returned by GET /api/account/character.
type AccountCharacter struct {
	CharacterID             string `json:"character_id"`
	Name                    string `json:"name"`
	Role                    string `json:"role"`
	Wallet                  string `json:"wallet"`
	TelemetryEligible       bool   `json:"telemetry_eligible"`
	TelemetryConsentAt      *int64 `json:"telemetry_consent_at,omitempty"`
	TelemetryConsentVersion string `json:"telemetry_consent_version,omitempty"`
}

// PresenceReportRequest matches PUT /api/telemetry/presence.
type PresenceReportRequest struct {
	Status          string `json:"status"`
	SolarSystemID   string `json:"solarSystemId,omitempty"`
	SolarSystemName string `json:"solarSystemName,omitempty"`
	PausedUntil     *int64 `json:"pausedUntil,omitempty"`
	HelperVersion   string `json:"helperVersion,omitempty"`
}

// ProximityPilot represents another opted-in tribe member in the same solar system.
type ProximityPilot struct {
	CharacterID     string `json:"characterId"`
	GameID          string `json:"gameId"`
	CharacterName   string `json:"characterName"`
	SolarSystemID   string `json:"solarSystemId"`
	SolarSystemName string `json:"solarSystemName"`
	LastSeenAt      int64  `json:"lastSeenAt"`
}

// PresenceReportResponse is returned by PUT /api/telemetry/presence.
type PresenceReportResponse struct {
	OK         bool             `json:"ok"`
	Status     string           `json:"status"`
	ServerTime int64            `json:"serverTime"`
	Proximity  []ProximityPilot `json:"proximity"`
}

// CollectionErrorRequest matches POST /api/telemetry/errors.
type CollectionErrorRequest struct {
	Category      string         `json:"category"`
	ErrorCode     string         `json:"errorCode"`
	Summary       string         `json:"summary"`
	Detail        map[string]any `json:"detail,omitempty"`
	HelperVersion string         `json:"helperVersion"`
	Platform      string         `json:"platform"`
}

// WorldRecord describes an EVE Frontier world/cycle in Reapers Arsenal.
// FlexBool unmarshals JSON booleans as well as numeric 0/1 values (e.g. SQLite booleans).
type FlexBool bool

// UnmarshalJSON decodes either a JSON boolean or a JSON number into FlexBool.
func (b *FlexBool) UnmarshalJSON(data []byte) error {
	var rawBool bool
	if err := json.Unmarshal(data, &rawBool); err == nil {
		*b = FlexBool(rawBool)
		return nil
	}
	var rawNum float64
	if err := json.Unmarshal(data, &rawNum); err == nil {
		*b = FlexBool(rawNum != 0)
		return nil
	}
	return fmt.Errorf("cannot unmarshal %s into FlexBool", string(data))
}

// FlexString unmarshals JSON strings as well as JSON numbers into a string.
type FlexString string

// UnmarshalJSON decodes either a JSON string or a JSON number into FlexString.
func (s *FlexString) UnmarshalJSON(data []byte) error {
	var rawStr string
	if err := json.Unmarshal(data, &rawStr); err == nil {
		*s = FlexString(rawStr)
		return nil
	}
	var rawNum json.Number
	if err := json.Unmarshal(data, &rawNum); err == nil {
		*s = FlexString(rawNum.String())
		return nil
	}
	return fmt.Errorf("cannot unmarshal %s into FlexString", string(data))
}

type WorldRecord struct {
	ID       string     `json:"id"`
	WorldKey string     `json:"world_key"`
	Server   string     `json:"server"`
	Era      FlexString `json:"era"`
	Cycle    FlexString `json:"cycle"`
	Active   FlexBool   `json:"active"`
}

// DisplayName returns the human-readable world key (e.g. "stillness:e2c8"),
// falling back to formatting server/era/cycle or the raw ID.
func (w WorldRecord) DisplayName() string {
	if key := strings.TrimSpace(w.WorldKey); key != "" {
		return key
	}
	server := strings.TrimSpace(w.Server)
	era := strings.TrimSpace(string(w.Era))
	cycle := strings.TrimSpace(string(w.Cycle))
	switch {
	case server != "" && era != "" && cycle != "":
		return fmt.Sprintf("%s:e%sc%s", server, era, cycle)
	case server != "" && cycle != "":
		return fmt.Sprintf("%s:c%s", server, cycle)
	case server != "":
		return server
	default:
		return strings.TrimSpace(w.ID)
	}
}

// WorldCatalog is returned by GET /api/worlds.
type WorldCatalog struct {
	Items         []WorldRecord `json:"items"`
	Version       int64         `json:"version"`
	ActiveWorldID string        `json:"activeWorldId"`
}

// ActiveWorldName resolves the human-readable name for ActiveWorldID from Items,
// falling back to ActiveWorldID if no matching record is present.
func (c WorldCatalog) ActiveWorldName() string {
	id := strings.TrimSpace(c.ActiveWorldID)
	if id == "" {
		return ""
	}
	for _, item := range c.Items {
		if strings.TrimSpace(item.ID) == id {
			return item.DisplayName()
		}
	}
	return id
}

// GraphSystem is a system item returned by GET /api/graph?kind=systems.
type GraphSystem struct {
	ID            string `json:"id"`
	SolarSystemID string `json:"solar_system_id"`
	Name          string `json:"name"`
	Version       int    `json:"version"`
	SpectralClass string `json:"spectral_class,omitempty"`
	RegionName    string `json:"region_name,omitempty"`
}

// GraphConnection is a connection item returned by GET /api/graph?kind=connections.
type GraphConnection struct {
	ID       string `json:"id"`
	SourceID string `json:"source_id"`
	TargetID string `json:"target_id"`
	Type     string `json:"type"`
	Status   string `json:"status"`
}

// SystemSurveyRequest matches POST /api/systems/{id}/surveys.
type SystemSurveyRequest struct {
	SpectralClass    *string  `json:"spectral_class,omitempty"`
	PlanetCount      *int     `json:"planet_count,omitempty"`
	CrudeUmbra       *float64 `json:"crude_umbra,omitempty"`
	InfestationIndex *int     `json:"infestation_index,omitempty"`
	RegionName       *string  `json:"region_name,omitempty"`
}

// ConnectionCreateRequest matches POST /api/connections.
type ConnectionCreateRequest struct {
	SourceID  string `json:"sourceId"`
	TargetID  string `json:"targetId"`
	Type      string `json:"type"`
	Direction string `json:"direction"`
	Status    string `json:"status,omitempty"`
}

// KillmailSubmissionResponse matches POST /api/killboard/v4/submissions.
type KillmailSubmissionResponse struct {
	ID            string  `json:"id"`
	Verification  string  `json:"verification"`
	WorldID       *string `json:"worldId"`
	ArchiveStatus string  `json:"archiveStatus"`
}

// FittingLayoutSection describes one hull section inside a composite fitting layout.
type FittingLayoutSection struct {
	ID         string `json:"id"`
	PartTypeID int    `json:"partTypeId"`
	Root       bool   `json:"root"`
}

// FittingLayoutConnection describes a structural connector joint between two hull sections.
type FittingLayoutConnection struct {
	SectionA   string `json:"sectionA"`
	ConnectorA int    `json:"connectorA"`
	SectionB   string `json:"sectionB"`
	ConnectorB int    `json:"connectorB"`
	Rotation   int    `json:"rotation"`
}

// FittingLayout stores the composite hull graph for schemaVersion 3 fittings.
type FittingLayout struct {
	Sections    []FittingLayoutSection    `json:"sections"`
	Connections []FittingLayoutConnection `json:"connections"`
}

// FittingModuleLink describes an output->input module link (e.g. Cast Vector Controller -> Lantern).
type FittingModuleLink struct {
	OutputItemID string `json:"outputItemId"`
	InputItemID  string `json:"inputItemId"`
	PortKind     *int   `json:"portKind,omitempty"`
}

// FittingGpOrientation preserves lossless GhostProtocol interior rotation degrees.
type FittingGpOrientation struct {
	Rotation int `json:"rotation"`
	TipX     int `json:"tipX"`
	TipY     int `json:"tipY"`
}

// FittingItem matches shared/fitting-contracts.ts FittingItem.
type FittingItem struct {
	ID            string                `json:"id"`
	Kind          string                `json:"kind"` // "interior", "exterior", or "port"
	TypeID        int                   `json:"typeId"`
	Name          string                `json:"name"`
	SectionID     string                `json:"sectionId"`
	Rotation      []int                 `json:"rotation,omitempty"`
	Size          []int                 `json:"size,omitempty"`
	Position      []int                 `json:"position,omitempty"`
	GPAnchor      []int                 `json:"gpAnchor,omitempty"`
	GPOrientation *FittingGpOrientation `json:"gpOrientation,omitempty"`
	Point         string                `json:"point,omitempty"`
	QuarterTurns  *int                  `json:"quarterTurns,omitempty"`
	ConnectorID   *int                  `json:"connectorId,omitempty"`
	Online        *bool                 `json:"online,omitempty"`
	ChargeTypeID  *int                  `json:"chargeTypeId,omitempty"`
}

// FittingShowInfoAttribute matches shared/fitting-contracts.ts FittingShowInfoAttribute.
type FittingShowInfoAttribute struct {
	AttributeID *int   `json:"attributeId"`
	Name        string `json:"name"`
	Value       string `json:"value"`
}

// FittingShowInfo matches shared/fitting-contracts.ts FittingShowInfo.
type FittingShowInfo struct {
	Title       string                     `json:"title"`
	TypeID      int                        `json:"typeId"`
	ItemID      *string                    `json:"itemId"`
	Description string                     `json:"description"`
	Attributes  []FittingShowInfoAttribute `json:"attributes"`
}

// FittingPayload matches POST /api/fittings.
type FittingPayload struct {
	Name          string              `json:"name"`
	Notes         *string             `json:"notes"`
	AssemblyID    string              `json:"assemblyId"`
	AssemblyName  string              `json:"assemblyName"`
	SchemaVersion int                 `json:"schemaVersion"`
	SourceBuild   string              `json:"sourceBuild"`
	Layout        *FittingLayout      `json:"layout,omitempty"`
	Links         []FittingModuleLink `json:"links,omitempty"`
	ShipPowered   *bool               `json:"shipPowered,omitempty"`
	ShipShowInfo  *FittingShowInfo    `json:"shipShowInfo,omitempty"`
	Items         []FittingItem       `json:"items"`
}

// SavedFittingSummary matches GET /api/fittings items.
type SavedFittingSummary struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Notes         *string `json:"notes"`
	AssemblyID    string  `json:"assemblyId"`
	AssemblyName  string  `json:"assemblyName"`
	InteriorCount int     `json:"interiorCount"`
	ExteriorCount int     `json:"exteriorCount"`
	PortCount     int     `json:"portCount"`
	SectionCount  *int    `json:"sectionCount,omitempty"`
	Version       int     `json:"version"`
	UpdatedAt     int64   `json:"updatedAt"`
}

// SitrepSubmitRequest matches POST /api/intel/sitreps.
type SitrepSubmitRequest struct {
	LocationSystemID   *string `json:"locationSystemId,omitempty"`
	SubjectName        *string `json:"subjectName,omitempty"`
	SubjectCharacterID *string `json:"subjectCharacterId,omitempty"`
	AssemblyID         *string `json:"assemblyId,omitempty"`
	ObservedFact       string  `json:"observedFact"`
	ObservedAt         int64   `json:"observedAt"`
	EvidenceNote       *string `json:"evidenceNote,omitempty"`
}

// SitrepReceipt matches the 201 response from POST /api/intel/sitreps.
type SitrepReceipt struct {
	ID        string `json:"id"`
	ReportSeq int    `json:"reportSeq"`
	WorldID   string `json:"worldId"`
	Status    string `json:"status"`
	Version   int    `json:"version"`
	CreatedAt int64  `json:"createdAt"`
}

// WorldFence supplies X-World-ID and X-World-Version headers required on world-scoped mutations.
type WorldFence struct {
	WorldID string
	Version int64
}

// Client communicates with the Reapers Arsenal Member API using OAuth Bearer tokens.
type Client struct {
	origin     string
	tokens     TokenProvider
	httpClient *http.Client
}

// NewClient constructs a Reapers Arsenal API client.
func NewClient(origin string, tokens TokenProvider, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	return &Client{
		origin:     strings.TrimRight(origin, "/"),
		tokens:     tokens,
		httpClient: httpClient,
	}
}

// GetAccountCharacter fetches GET /api/account/character.
func (c *Client) GetAccountCharacter(ctx context.Context) (*AccountCharacter, error) {
	var out AccountCharacter
	if err := c.doJSON(ctx, http.MethodGet, "/api/account/character", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetWorlds fetches GET /api/worlds.
func (c *Client) GetWorlds(ctx context.Context) (*WorldCatalog, error) {
	var out WorldCatalog
	if err := c.doJSON(ctx, http.MethodGet, "/api/worlds", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSystems fetches all paginated systems for the given worldId via GET /api/graph?kind=systems.
func (c *Client) ListSystems(ctx context.Context, worldID string) ([]GraphSystem, error) {
	var all []GraphSystem
	cursor := ""
	for page := 0; page < 50; page++ {
		q := url.Values{}
		q.Set("worldId", worldID)
		q.Set("kind", "systems")
		q.Set("limit", "200")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var resp struct {
			Items      []GraphSystem `json:"items"`
			NextCursor *string       `json:"nextCursor"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/api/graph?"+q.Encode(), nil, nil, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Items...)
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = *resp.NextCursor
	}
	return all, nil
}

// ListConnections fetches all paginated connections for the given worldId via GET /api/graph?kind=connections.
func (c *Client) ListConnections(ctx context.Context, worldID string) ([]GraphConnection, error) {
	var all []GraphConnection
	cursor := ""
	for page := 0; page < 50; page++ {
		q := url.Values{}
		q.Set("worldId", worldID)
		q.Set("kind", "connections")
		q.Set("limit", "200")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var resp struct {
			Items      []GraphConnection `json:"items"`
			NextCursor *string           `json:"nextCursor"`
		}
		if err := c.doJSON(ctx, http.MethodGet, "/api/graph?"+q.Encode(), nil, nil, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Items...)
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = *resp.NextCursor
	}
	return all, nil
}

// CreateSystems submits 1..100 discovered systems via POST /api/systems.
func (c *Client) CreateSystems(ctx context.Context, fence WorldFence, systems map[string]string, idempotencyKey string) error {
	headers := worldHeaders(fence, idempotencyKey)
	return c.doJSON(ctx, http.MethodPost, "/api/systems", headers, map[string]any{"systems": systems}, nil)
}

// SubmitSystemSurvey submits survey telemetry via POST /api/systems/{id}/surveys.
func (c *Client) SubmitSystemSurvey(ctx context.Context, fence WorldFence, systemID string, survey SystemSurveyRequest, idempotencyKey string) error {
	headers := worldHeaders(fence, idempotencyKey)
	path := "/api/systems/" + url.PathEscape(systemID) + "/surveys"
	return c.doJSON(ctx, http.MethodPost, path, headers, survey, nil)
}

// CreateConnection submits a gate connection via POST /api/connections.
func (c *Client) CreateConnection(ctx context.Context, fence WorldFence, req ConnectionCreateRequest, idempotencyKey string) error {
	headers := worldHeaders(fence, idempotencyKey)
	return c.doJSON(ctx, http.MethodPost, "/api/connections", headers, req, nil)
}

// KillmailAttributionAttacker maps one emitted combatant seq index to its GhostProtocol character ID.
type KillmailAttributionAttacker = killmail.AttributionAttacker

// KillmailAttribution provides optional non-Carbon participant ID hints for historical tribe attribution.
type KillmailAttribution = killmail.Attribution

// KillmailSubmission is the body of POST /api/killboard/v4/submissions.
type KillmailSubmission struct {
	RawText     string               `json:"rawText"`
	Attribution *KillmailAttribution `json:"attribution,omitempty"`
}

// SubmitKillmail submits Carbon-format raw killmail text (and optional GhostProtocol attribution hints)
// via POST /api/killboard/v4/submissions. If a server rejects `attribution` with 400 unexpected_field
// (older server) or invalid_killmail_attribution, it retries once with rawText only.
func (c *Client) SubmitKillmail(ctx context.Context, sub KillmailSubmission) (*KillmailSubmissionResponse, error) {
	var out KillmailSubmissionResponse
	err := c.doJSON(ctx, http.MethodPost, "/api/killboard/v4/submissions", nil, sub, &out)
	if err != nil && sub.Attribution != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest &&
			(apiErr.Code == "unexpected_field" || apiErr.Code == "invalid_killmail_attribution") {
			err = c.doJSON(ctx, http.MethodPost, "/api/killboard/v4/submissions", nil, KillmailSubmission{RawText: sub.RawText}, &out)
		}
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// SubmitIndustryCatalog sends public catalog definitions. Accepted records may
// have been observed before: Arsenal preserves the first definition by ID.
func (c *Client) SubmitIndustryCatalog(ctx context.Context, kind string, records []json.RawMessage) error {
	switch kind {
	case "ores", "materials", "schemas":
	default:
		return fmt.Errorf("unknown industry catalog kind")
	}
	var receipt struct {
		Accepted int `json:"accepted"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/industry/"+kind, nil, struct {
		Records []json.RawMessage `json:"records"`
	}{records}, &receipt); err != nil {
		return err
	}
	if receipt.Accepted != len(records) {
		return fmt.Errorf("unexpected industry catalog receipt")
	}
	return nil
}

// MiningLogSubmission is the body of POST /api/industry/yields for raw gamelog lines.
type MiningLogSubmission struct {
	RawLog          string `json:"rawLog"`
	SolarSystemName string `json:"solarSystemName,omitempty"`
	Source          string `json:"source"`
}

// MiningLogReceipt is the response of POST /api/industry/yields.
type MiningLogReceipt struct {
	Inserted   int `json:"inserted"`
	Duplicates int `json:"duplicates"`
}

// SubmitMiningLog uploads raw (mining) gamelog lines via POST /api/industry/yields.
func (c *Client) SubmitMiningLog(ctx context.Context, sub MiningLogSubmission) (*MiningLogReceipt, error) {
	if sub.Source == "" {
		sub.Source = "helper"
	}
	var out MiningLogReceipt
	if err := c.doJSON(ctx, http.MethodPost, "/api/industry/yields", nil, sub, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FittingDetail matches GET /api/fittings/{id} (the fields needed to compare fits).
type FittingDetail struct {
	SavedFittingSummary
	SchemaVersion int                 `json:"schemaVersion"`
	Layout        *FittingLayout      `json:"layout"`
	Links         []FittingModuleLink `json:"links"`
	ShipShowInfo  *FittingShowInfo    `json:"shipShowInfo,omitempty"`
	Items         []FittingItem       `json:"items"`
}

// GetFitting fetches one saved fitting via GET /api/fittings/{id}.
func (c *Client) GetFitting(ctx context.Context, id string) (*FittingDetail, error) {
	var out FittingDetail
	if err := c.doJSON(ctx, http.MethodGet, "/api/fittings/"+url.PathEscape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListFittings fetches saved tribe fittings via GET /api/fittings.
func (c *Client) ListFittings(ctx context.Context) ([]SavedFittingSummary, error) {
	var resp struct {
		Items []SavedFittingSummary `json:"items"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/fittings", nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// CreateFitting saves a fitting via POST /api/fittings.
func (c *Client) CreateFitting(ctx context.Context, payload FittingPayload) (*SavedFittingSummary, error) {
	var out SavedFittingSummary
	if err := c.doJSON(ctx, http.MethodPost, "/api/fittings", nil, payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SubmitSitrep submits a new intel SITREP via POST /api/intel/sitreps.
func (c *Client) SubmitSitrep(ctx context.Context, fence WorldFence, req SitrepSubmitRequest, idempotencyKey string) (*SitrepReceipt, error) {
	headers := worldHeaders(fence, idempotencyKey)
	var out SitrepReceipt
	if err := c.doJSON(ctx, http.MethodPost, "/api/intel/sitreps", headers, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReportPresence reports online/offline/paused status via PUT /api/telemetry/presence
// and returns same-system online pilots when proximity:read is granted.
func (c *Client) ReportPresence(ctx context.Context, req PresenceReportRequest) (*PresenceReportResponse, error) {
	var out PresenceReportResponse
	if err := c.doJSON(ctx, http.MethodPut, "/api/telemetry/presence", nil, req, &out, "telemetry:write", "proximity:read"); err != nil {
		return nil, err
	}
	return &out, nil
}

// RecordTelemetryConsent records explicit opt-in telemetry consent via POST /api/telemetry/consent.
func (c *Client) RecordTelemetryConsent(ctx context.Context, consentVersion string) error {
	payload := map[string]string{"version": consentVersion}
	return c.doJSON(ctx, http.MethodPost, "/api/telemetry/consent", nil, payload, nil)
}

// ReportCollectionError submits a redacted diagnostic report via POST /api/telemetry/errors.
func (c *Client) ReportCollectionError(ctx context.Context, req CollectionErrorRequest) error {
	return c.doJSON(ctx, http.MethodPost, "/api/telemetry/errors", nil, req, nil)
}

func worldHeaders(fence WorldFence, idempotencyKey string) map[string]string {
	h := map[string]string{
		"X-World-ID":      fence.WorldID,
		"X-World-Version": strconv.FormatInt(fence.Version, 10),
	}
	if idempotencyKey != "" {
		h["Idempotency-Key"] = idempotencyKey
	}
	return h
}

func (c *Client) doJSON(ctx context.Context, method, path string, extraHeaders map[string]string, payload any, out any, requiredScopes ...string) error {
	tok, err := c.tokens.AccessToken(ctx)
	if err != nil {
		return err
	}

	var body []byte
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
	}

	send := func(token string) error {
		// Refresh may narrow scopes or race with logout. Check the token that
		// will carry a presence update, not the scopes cached before refresh.
		if checker, ok := c.tokens.(tokenScopeChecker); ok && len(requiredScopes) > 0 &&
			!checker.AccessTokenHasScopes(token, requiredScopes...) {
			return errors.New("Arsenal access token lacks the required scopes")
		}
		return c.doJSONWithToken(ctx, method, path, extraHeaders, body, out, token)
	}
	err = send(tok)
	refresher, ok := c.tokens.(rejectedTokenRefresher)
	var apiErr *APIError
	if !ok || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized ||
		!strings.EqualFold(strings.TrimSpace(apiErr.Code), "invalid_token") || IsCharacterAccessDenied(err) {
		return err
	}

	// The server explicitly rejected authentication. Replay once with the same
	// body and headers (including idempotency keys), never on network errors.
	fresh, refreshErr := refresher.RefreshRejectedAccessToken(ctx, tok)
	if refreshErr != nil {
		return fmt.Errorf("refresh rejected Arsenal access token: %w", refreshErr)
	}
	if fresh == "" || fresh == tok {
		return err
	}
	return send(fresh)
}

func (c *Client) doJSONWithToken(ctx context.Context, method, path string, extraHeaders map[string]string, body []byte, out any, tok string) error {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return fmt.Errorf("read response %s %s: %w", method, path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errEnv struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(raw, &errEnv)
		return &APIError{
			StatusCode:  resp.StatusCode,
			Code:        errEnv.Error,
			Description: errEnv.ErrorDescription,
			Raw:         strings.TrimSpace(string(raw)),
			Method:      method,
			Path:        path,
			RequestBody: string(body),
			RetryAfter:  parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode %s %s: %w", method, path, err)
		}
	}
	return nil
}
