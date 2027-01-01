package arsenal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type staticToken string

func (s staticToken) AccessToken(context.Context) (string, error) { return string(s), nil }

func TestSubmitIndustryCatalog(t *testing.T) {
	for _, kind := range []string{"ores", "materials", "schemas"} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/industry/"+kind || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Errorf("unexpected catalog request: %s %s", r.Method, r.URL.Path)
				}
				var body struct {
					Records []json.RawMessage `json:"records"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Records) != 1 {
					t.Errorf("unexpected catalog body: %+v (%v)", body, err)
				}
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"accepted":1}`))
			}))
			defer srv.Close()
			c := NewClient(srv.URL, staticToken("test-token"), srv.Client())
			if err := c.SubmitIndustryCatalog(t.Context(), kind, []json.RawMessage{json.RawMessage(`{}`)}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClientEndpointsAndHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/account/character":
			_ = json.NewEncoder(w).Encode(AccountCharacter{
				CharacterID: "char-1",
				Name:        "Pilot One",
				Role:        "member",
				Wallet:      "0xabc123",
			})
		case "/api/worlds":
			_ = json.NewEncoder(w).Encode(WorldCatalog{
				ActiveWorldID: "stillness:c8",
				Version:       7,
				Items:         []WorldRecord{{ID: "stillness:c8", Server: "stillness", Active: true}},
			})
		case "/api/systems":
			if r.Header.Get("X-World-ID") != "stillness:c8" || r.Header.Get("X-World-Version") != "7" || r.Header.Get("Idempotency-Key") != "idem-1" {
				http.Error(w, `{"error":"world_changed"}`, http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"observations":[]}`))
		case "/api/intel/sitreps":
			if r.Header.Get("X-World-ID") != "stillness:c8" || r.Header.Get("Idempotency-Key") != "sitrep-1" {
				http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(SitrepReceipt{ID: "rep-1", ReportSeq: 4, WorldID: "stillness:c8", Status: "pending", Version: 1})
		case "/api/fittings":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(SavedFittingSummary{ID: "fit-1", Name: "Recon", Version: 1})
		case "/api/killboard/v4/submissions":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(KillmailSubmissionResponse{ID: "hash", Verification: "unverified", ArchiveStatus: "stored"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, staticToken("tok-123"), srv.Client())
	ctx := context.Background()

	acct, err := c.GetAccountCharacter(ctx)
	if err != nil || acct.Wallet != "0xabc123" || acct.Name != "Pilot One" {
		t.Fatalf("GetAccountCharacter = (%+v, %v)", acct, err)
	}
	worlds, err := c.GetWorlds(ctx)
	if err != nil || worlds.ActiveWorldID != "stillness:c8" || worlds.Version != 7 {
		t.Fatalf("GetWorlds = (%+v, %v)", worlds, err)
	}
	fence := WorldFence{WorldID: worlds.ActiveWorldID, Version: worlds.Version}
	if err := c.CreateSystems(ctx, fence, map[string]string{"SYS|001": "30000001"}, "idem-1"); err != nil {
		t.Fatalf("CreateSystems: %v", err)
	}
	receipt, err := c.SubmitSitrep(ctx, fence, SitrepSubmitRequest{ObservedFact: "Hostile spotted", ObservedAt: 1700000000000}, "sitrep-1")
	if err != nil || receipt.ID != "rep-1" {
		t.Fatalf("SubmitSitrep = (%+v, %v)", receipt, err)
	}
	fit, err := c.CreateFitting(ctx, FittingPayload{
		Name: "Recon", AssemblyID: "custom", AssemblyName: "Exclave General Root 02",
		SchemaVersion: 3, SourceBuild: "3849587",
		Layout: &FittingLayout{Sections: []FittingLayoutSection{{ID: "0", PartTypeID: 98357, Root: true}}},
	})
	if err != nil || fit.ID != "fit-1" {
		t.Fatalf("CreateFitting = (%+v, %v)", fit, err)
	}
	km, err := c.SubmitKillmail(ctx, KillmailSubmission{RawText: "2026.06.03 14:27:45\nVictim: A\n"})
	if err != nil || km.ID != "hash" {
		t.Fatalf("SubmitKillmail = (%+v, %v)", km, err)
	}
}

func TestGetWorldsNumericFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"stillness:c8","server":"stillness","era":2,"cycle":8,"active":1},{"id":"stillness:c7","server":"stillness","era":"1","cycle":"7","active":0}],"version":8,"activeWorldId":"stillness:c8"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, staticToken("tok-123"), srv.Client())
	worlds, err := c.GetWorlds(context.Background())
	if err != nil {
		t.Fatalf("GetWorlds: %v", err)
	}
	if len(worlds.Items) != 2 || !worlds.Items[0].Active || worlds.Items[1].Active || worlds.Items[0].Era != "2" || worlds.Items[0].Cycle != "8" {
		t.Fatalf("unexpected items: %+v", worlds.Items)
	}
}

func TestWorldCatalogActiveWorldName(t *testing.T) {
	const worldUUID = "550e8400-e29b-41d4-a716-446655440000"

	t.Run("prefers world_key for matching activeWorldId", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"items":[{"id":"` + worldUUID + `","world_key":"stillness:e2c8","server":"stillness","era":2,"cycle":8,"active":1}],"version":9,"activeWorldId":"` + worldUUID + `"}`))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, staticToken("tok-123"), srv.Client())
		worlds, err := c.GetWorlds(context.Background())
		if err != nil {
			t.Fatalf("GetWorlds: %v", err)
		}
		if worlds.Items[0].WorldKey != "stillness:e2c8" {
			t.Fatalf("WorldKey = %q, want %q", worlds.Items[0].WorldKey, "stillness:e2c8")
		}
		if got := worlds.ActiveWorldName(); got != "stillness:e2c8" {
			t.Fatalf("ActiveWorldName() = %q, want %q", got, "stillness:e2c8")
		}
	})

	t.Run("formats server era cycle when world_key missing and handles nulls", func(t *testing.T) {
		var worlds WorldCatalog
		raw := `{"items":[{"id":"` + worldUUID + `","server":"stillness","era":2,"cycle":8,"active":1},{"id":"other-id","server":null,"era":null,"cycle":null,"active":0}],"version":4,"activeWorldId":"` + worldUUID + `"}`
		if err := json.Unmarshal([]byte(raw), &worlds); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if got := worlds.ActiveWorldName(); got != "stillness:e2c8" {
			t.Fatalf("ActiveWorldName() = %q, want %q", got, "stillness:e2c8")
		}
		if got := worlds.Items[1].DisplayName(); got != "other-id" {
			t.Fatalf("Items[1].DisplayName() = %q, want %q", got, "other-id")
		}
	})

	t.Run("falls back to activeWorldId when item missing", func(t *testing.T) {
		worlds := WorldCatalog{
			ActiveWorldID: worldUUID,
			Items:         []WorldRecord{{ID: "different-id", WorldKey: "stillness:e2c7"}},
		}
		if got := worlds.ActiveWorldName(); got != worldUUID {
			t.Fatalf("ActiveWorldName() = %q, want %q", got, worldUUID)
		}
	})

	t.Run("empty activeWorldId returns empty string", func(t *testing.T) {
		worlds := WorldCatalog{
			Items: []WorldRecord{{ID: worldUUID, WorldKey: "stillness:e2c8"}},
		}
		if got := worlds.ActiveWorldName(); got != "" {
			t.Fatalf("ActiveWorldName() = %q, want empty string", got)
		}
	})
}

func TestAPIErrorIncludesRequestPayloadAndEndpoint(t *testing.T) {
	t.Run("includes endpoint and request payload on POST 400", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_infestation_index"}`))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, staticToken("tok-123"), srv.Client())
		umbra := 0.42
		infest := 99
		region := "Outer"
		req := SystemSurveyRequest{
			CrudeUmbra:       &umbra,
			InfestationIndex: &infest,
			RegionName:       &region,
		}
		wantBodyBytes, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		wantBody := string(wantBodyBytes)

		err = c.SubmitSystemSurvey(context.Background(), WorldFence{WorldID: "stillness:c8", Version: 7}, "sys-1", req, "idem-survey")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T: %v", err, err)
		}
		if apiErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("StatusCode = %d, want 400", apiErr.StatusCode)
		}
		if apiErr.Code != "invalid_infestation_index" {
			t.Fatalf("Code = %q, want invalid_infestation_index", apiErr.Code)
		}
		if apiErr.Method != http.MethodPost {
			t.Fatalf("Method = %q, want POST", apiErr.Method)
		}
		if apiErr.Path != "/api/systems/sys-1/surveys" {
			t.Fatalf("Path = %q, want /api/systems/sys-1/surveys", apiErr.Path)
		}
		if apiErr.RequestBody != wantBody {
			t.Fatalf("RequestBody = %q, want %q", apiErr.RequestBody, wantBody)
		}

		msg := err.Error()
		for _, substr := range []string{
			"reapers-arsenal API 400 (invalid_infestation_index)",
			"[POST /api/systems/sys-1/surveys]",
			`{"error":"invalid_infestation_index"}`,
			"(payload: " + wantBody + ")",
		} {
			if !strings.Contains(msg, substr) {
				t.Errorf("error string %q missing %q", msg, substr)
			}
		}
	})

	t.Run("GET request without body omits payload", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, staticToken("tok-123"), srv.Client())
		_, err := c.GetWorlds(context.Background())
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T: %v", err, err)
		}
		if apiErr.RequestBody != "" {
			t.Fatalf("RequestBody = %q, want empty", apiErr.RequestBody)
		}
		msg := err.Error()
		if !strings.Contains(msg, "[GET /api/worlds]") {
			t.Errorf("error string %q missing [GET /api/worlds]", msg)
		}
		if strings.Contains(msg, "(payload:") {
			t.Errorf("error string %q unexpectedly contains payload", msg)
		}
	})

	t.Run("large multi-byte payload preserved on struct and rune-truncated in Error()", func(t *testing.T) {
		longRegion := strings.Repeat("é", 1200)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
		}))
		defer srv.Close()

		c := NewClient(srv.URL, staticToken("tok-123"), srv.Client())
		err := c.SubmitSystemSurvey(context.Background(), WorldFence{WorldID: "w1", Version: 1}, "sys-2", SystemSurveyRequest{
			RegionName: &longRegion,
		}, "idem-long")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T", err)
		}
		if !strings.Contains(apiErr.RequestBody, longRegion) {
			t.Fatalf("expected full untruncated payload on APIError.RequestBody (len=%d)", len(apiErr.RequestBody))
		}
		msg := err.Error()
		if !utf8.ValidString(msg) {
			t.Fatalf("Error() produced invalid UTF-8: %q", msg)
		}
		idx := strings.Index(msg, "(payload: ")
		if idx < 0 {
			t.Fatalf("Error() missing (payload: ...): %q", msg)
		}
		payloadPart := strings.TrimSuffix(strings.TrimPrefix(msg[idx:], "(payload: "), ")")
		if gotRunes := utf8.RuneCountInString(payloadPart); gotRunes != maxAPIErrorPayloadRunes+1 {
			t.Fatalf("truncated payload rune count = %d, want %d (max + ellipsis)", gotRunes, maxAPIErrorPayloadRunes+1)
		}
		if !strings.HasSuffix(payloadPart, "…") {
			t.Errorf("truncated payload %q missing trailing ellipsis", payloadPart)
		}
	})

	t.Run("minimal APIError formatting omits empty brackets and payload", func(t *testing.T) {
		e1 := (&APIError{StatusCode: 500}).Error()
		if e1 != "reapers-arsenal API 500" {
			t.Errorf("got %q, want %q", e1, "reapers-arsenal API 500")
		}
		e2 := (&APIError{StatusCode: 400, Code: "bad", Raw: "msg"}).Error()
		if e2 != "reapers-arsenal API 400 (bad): msg" {
			t.Errorf("got %q, want %q", e2, "reapers-arsenal API 400 (bad): msg")
		}
	})
}

func TestTelemetryClientEndpoints(t *testing.T) {
	var gotPresence PresenceReportRequest
	var gotConsent map[string]string
	var gotError CollectionErrorRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-tel" {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/telemetry/presence":
			if err := json.NewDecoder(r.Body).Decode(&gotPresence); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(PresenceReportResponse{
				OK:         true,
				Status:     gotPresence.Status,
				ServerTime: 1700000000000,
				Proximity:  []ProximityPilot{{CharacterID: "c2", CharacterName: "Wingman", SolarSystemID: "3001"}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/telemetry/consent":
			if err := json.NewDecoder(r.Body).Decode(&gotConsent); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/telemetry/errors":
			if err := json.NewDecoder(r.Body).Decode(&gotError); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, staticToken("tok-tel"), srv.Client())
	ctx := context.Background()

	resp, err := c.ReportPresence(ctx, PresenceReportRequest{
		Status:          "online",
		SolarSystemID:   "3001",
		SolarSystemName: "SYS-A",
		HelperVersion:   "1.2.3",
	})
	if err != nil || !resp.OK || len(resp.Proximity) != 1 || gotPresence.HelperVersion != "1.2.3" {
		t.Fatalf("ReportPresence = (%+v, %v), gotReq=%+v", resp, err, gotPresence)
	}

	if err := c.RecordTelemetryConsent(ctx, "telemetry-v1"); err != nil || gotConsent["version"] != "telemetry-v1" {
		t.Fatalf("RecordTelemetryConsent err=%v body=%+v", err, gotConsent)
	}

	err = c.ReportCollectionError(ctx, CollectionErrorRequest{
		Category:      "killmail",
		ErrorCode:     "parse_failed",
		Summary:       "bad row",
		Detail:        map[string]any{"kind": "victim"},
		HelperVersion: "1.2.3",
		Platform:      "windows",
	})
	if err != nil || gotError.Category != "killmail" || gotError.ErrorCode != "parse_failed" {
		t.Fatalf("ReportCollectionError err=%v body=%+v", err, gotError)
	}
}

type refreshingTestToken struct {
	refreshCalls int
	narrowScopes bool
}

func (p *refreshingTestToken) AccessTokenHasScopes(token string, _ ...string) bool {
	return token == "old" || !p.narrowScopes
}

func (*refreshingTestToken) AccessToken(context.Context) (string, error) { return "old", nil }

func (p *refreshingTestToken) RefreshRejectedAccessToken(_ context.Context, token string) (string, error) {
	if token != "old" {
		return "", errors.New("unexpected rejected token")
	}
	p.refreshCalls++
	return "new", nil
}

func TestIsCharacterAccessDeniedInvalidToken(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantDesc string
		wantDeny bool
	}{
		{
			name:     "revoked character access",
			body:     `{"error":"invalid_token","error_description":"Character access is not currently authorized"}`,
			wantDesc: "Character access is not currently authorized",
			wantDeny: true,
		},
		{
			name:     "expired access token remains refreshable",
			body:     `{"error":"invalid_token","error_description":"Invalid or expired access token"}`,
			wantDesc: "Invalid or expired access token",
			wantDeny: false,
		},
		{
			name:     "invalid_token without description remains refreshable",
			body:     `{"error":"invalid_token"}`,
			wantDesc: "",
			wantDeny: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			tokens := &refreshingTestToken{}
			c := NewClient(srv.URL, tokens, srv.Client())
			_, err := c.ReportPresence(context.Background(), PresenceReportRequest{
				Status:          "online",
				SolarSystemID:   "30019794",
				SolarSystemName: "J51|221",
			})
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *APIError, got %v", err)
			}
			if apiErr.Code != "invalid_token" || apiErr.Description != tc.wantDesc {
				t.Fatalf("APIError code/description = (%q, %q), want (%q, %q)", apiErr.Code, apiErr.Description, "invalid_token", tc.wantDesc)
			}
			if got := IsCharacterAccessDenied(err); got != tc.wantDeny {
				t.Fatalf("IsCharacterAccessDenied() = %v, want %v (err=%v)", got, tc.wantDeny, err)
			}
			wantRefresh := 1
			if tc.wantDeny {
				wantRefresh = 0
			}
			if tokens.refreshCalls != wantRefresh {
				t.Fatalf("refresh attempts = %d, want %d", tokens.refreshCalls, wantRefresh)
			}
		})
	}

	// Fallback: direct APIError construction with Raw JSON and empty Description.
	rawErr := &APIError{
		StatusCode: http.StatusUnauthorized,
		Code:       "invalid_token",
		Raw:        `{"error":"invalid_token","error_description":"Character access is not currently authorized"}`,
	}
	if !IsCharacterAccessDenied(rawErr) {
		t.Fatal("expected IsCharacterAccessDenied to inspect error_description from Raw when Description is empty")
	}
}

func TestPresenceDoesNotReplayAfterScopeIsRemoved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer old" {
			t.Error("presence data was sent with a token lacking scopes")
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
	}))
	defer srv.Close()
	tokens := &refreshingTestToken{narrowScopes: true}
	client := NewClient(srv.URL, tokens, srv.Client())
	_, err := client.ReportPresence(context.Background(), PresenceReportRequest{
		Status: "online", SolarSystemID: "42", SolarSystemName: "Test system",
	})
	if err == nil || tokens.refreshCalls != 1 {
		t.Fatalf("expected scope loss to block retry after one refresh, got %v, %d refreshes", err, tokens.refreshCalls)
	}
}

func TestFittingShowInfoJSONContract(t *testing.T) {
	var gotBody map[string]any
	attrID := 5633
	itemID := "1000002216224"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/fittings":
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(SavedFittingSummary{ID: "fit-si", Name: "Live", Version: 1})
		case r.Method == http.MethodGet && r.URL.Path == "/api/fittings/fit-si":
			_, _ = w.Write([]byte(`{"id":"fit-si","name":"Live","schemaVersion":3,"shipShowInfo":{"title":"Assembly","typeId":95968,"itemId":"1000002216224","description":"","attributes":[{"attributeId":5633,"name":"Fuel Capacity","value":"1,997.8 units"},{"attributeId":null,"name":"Hull Class","value":"Modular Assembly"}]},"items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, staticToken("tok-fit"), srv.Client())
	_, err := c.CreateFitting(context.Background(), FittingPayload{
		Name: "Live", AssemblyID: "custom", AssemblyName: "Assembly",
		SchemaVersion: 3, SourceBuild: "3849587",
		ShipShowInfo: &FittingShowInfo{
			Title: "Assembly", TypeID: 95968, ItemID: &itemID, Description: "",
			Attributes: []FittingShowInfoAttribute{
				{AttributeID: &attrID, Name: "Fuel Capacity", Value: "1,997.8 units"},
				{AttributeID: nil, Name: "Hull Class", Value: "Modular Assembly"},
			},
		},
		Items: []FittingItem{},
	})
	if err != nil {
		t.Fatalf("CreateFitting: %v", err)
	}
	si, ok := gotBody["shipShowInfo"].(map[string]any)
	if !ok || si["typeId"] != float64(95968) || si["itemId"] != "1000002216224" {
		t.Fatalf("unexpected posted shipShowInfo: %+v", gotBody)
	}
	detail, err := c.GetFitting(context.Background(), "fit-si")
	if err != nil || detail.ShipShowInfo == nil || len(detail.ShipShowInfo.Attributes) != 2 || detail.ShipShowInfo.Attributes[1].AttributeID != nil {
		t.Fatalf("GetFitting = (%+v, %v)", detail, err)
	}
}

func TestSubmitKillmailAttributionAndFallback(t *testing.T) {
	t.Run("retries once without attribution on 400 unexpected_field", func(t *testing.T) {
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			bodies = append(bodies, b)
			if len(bodies) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"unexpected_field"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(KillmailSubmissionResponse{ID: "hash-fb", Verification: "unverified", ArchiveStatus: "stored"})
		}))
		defer srv.Close()

		c := NewClient(srv.URL, staticToken("tok"), srv.Client())
		res, err := c.SubmitKillmail(t.Context(), KillmailSubmission{
			RawText: "2026.12.28 23:37:25\nVictim: A\n",
			Attribution: &KillmailAttribution{
				Source:            "ghost_protocol",
				VictimCharacterID: "2001",
				Attackers:         []KillmailAttributionAttacker{{Seq: 0, CharacterID: "1001"}},
			},
		})
		if err != nil || res.ID != "hash-fb" {
			t.Fatalf("SubmitKillmail fallback = (%+v, %v)", res, err)
		}
		if len(bodies) != 2 || bodies[0]["attribution"] == nil || bodies[1]["attribution"] != nil {
			t.Fatalf("unexpected request sequence: %+v", bodies)
		}
	})

	t.Run("retries once without attribution on 400 invalid_killmail_attribution", func(t *testing.T) {
		var bodies []map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			bodies = append(bodies, b)
			if len(bodies) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_killmail_attribution"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(KillmailSubmissionResponse{ID: "hash-inv", Verification: "unverified", ArchiveStatus: "stored"})
		}))
		defer srv.Close()

		c := NewClient(srv.URL, staticToken("tok"), srv.Client())
		res, err := c.SubmitKillmail(t.Context(), KillmailSubmission{
			RawText:     "2026.12.28 23:37:25\nVictim: A\n",
			Attribution: &KillmailAttribution{Source: "ghost_protocol", VictimCharacterID: "2001"},
		})
		if err != nil || res.ID != "hash-inv" {
			t.Fatalf("SubmitKillmail fallback = (%+v, %v)", res, err)
		}
		if len(bodies) != 2 || bodies[0]["attribution"] == nil || bodies[1]["attribution"] != nil {
			t.Fatalf("unexpected request sequence: %+v", bodies)
		}
	})
}

func TestAPIErrorParsesRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("45", now); got != 45*time.Second {
		t.Fatalf("delta-seconds = %v, want 45s", got)
	}
	if got := parseRetryAfter("99999", now); got != maxRetryAfter {
		t.Fatalf("capped delta-seconds = %v, want %v", got, maxRetryAfter)
	}
	if got := parseRetryAfter("-5", now); got != 0 {
		t.Fatalf("negative delta-seconds = %v, want 0", got)
	}
	if got := parseRetryAfter("not-a-date", now); got != 0 {
		t.Fatalf("invalid header = %v, want 0", got)
	}
	httpDate := now.Add(30 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(httpDate, now); got != 30*time.Second {
		t.Fatalf("HTTP-date = %v, want 30s", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate_limited"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, staticToken("tok"), srv.Client())
	_, err := c.SubmitKillmail(t.Context(), KillmailSubmission{RawText: "raw"})
	if !IsRateLimited(err) {
		t.Fatalf("expected IsRateLimited=true, got err=%v", err)
	}
	if d, ok := RetryAfterDuration(err); !ok || d != 60*time.Second {
		t.Fatalf("RetryAfterDuration = (%v, %v), want (60s, true)", d, ok)
	}
}
