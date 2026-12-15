package arsenal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type staticToken string

func (s staticToken) AccessToken(context.Context) (string, error) { return string(s), nil }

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
	km, err := c.SubmitKillmail(ctx, "2026.06.03 14:27:45\nVictim: A\n")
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
