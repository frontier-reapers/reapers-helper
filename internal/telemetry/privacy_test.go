package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func newPrivacyReporter(sink *fakeErrorSink, now *time.Time) *ErrorReporter {
	rep := NewErrorReporter(ErrorReporterOptions{
		Sink:          sink,
		Scopes:        fakeScopes{allow: map[string]bool{"telemetry:write": true}},
		HelperVersion: "1.0.0",
		Platform:      "linux",
		Now:           func() time.Time { return *now },
	})
	rep.Redactor().SetKnownNames([]string{"Scetrov"})
	rep.SetAuthenticated(true)
	return rep
}

func TestOutboundErrorReportsScrubNestedDetailsAndRequireApproval(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	sink := &fakeErrorSink{}
	rep := newPrivacyReporter(sink, &now)

	secrets := []string{"Scetrov", `C:\Users\alice\AppData`, "/home/bob/.config", "carol@example.com", "10.1.2.3", "0x" + strings.Repeat("b", 64), "Bearer abc.def.ghi"}
	rep.Report(ErrorReport{
		Category:  "location",
		ErrorCode: "list_ships_failed",
		Summary:   "pilot Scetrov at " + secrets[1] + " via " + secrets[4],
		Detail: map[string]any{
			"path": secrets[2],
			"nested": map[string]any{
				"email":  secrets[3],
				"deeper": []any{secrets[5], map[string]any{"auth": secrets[6]}},
			},
		},
	})

	if len(sink.reports) != 0 {
		t.Fatal("reports must be staged for user approval, not uploaded automatically")
	}
	if sent, err := rep.SendPending(context.Background(), ""); err != nil || !sent {
		t.Fatalf("approved send failed: sent=%v err=%v", sent, err)
	}
	raw, _ := json.Marshal(sink.reports)
	out := string(raw)
	if !strings.Contains(out, RedactedMarker) {
		t.Fatalf("outbound report must contain %q: %s", RedactedMarker, out)
	}
	for _, s := range secrets {
		if strings.Contains(strings.ToLower(out), strings.ToLower(s)) {
			t.Fatalf("outbound report leaks %q: %s", s, out)
		}
	}
}

func TestFailedUploadNeverEnqueuesAnotherReport(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	sink := &fakeErrorSink{err: errors.New("upload failed for Scetrov")}
	rep := newPrivacyReporter(sink, &now)

	rep.Report(ErrorReport{Category: "map", ErrorCode: "x", Summary: "first"})
	if _, err := rep.SendPending(context.Background(), ""); err == nil {
		t.Fatal("expected upload error")
	}
	if got := len(rep.Pending()); got != 1 {
		t.Fatalf("failed upload must leave exactly the original report pending, got %d", got)
	}
	if got := len(sink.reports); got != 1 {
		t.Fatalf("failed upload must not trigger additional uploads, got %d", got)
	}
}

func TestRedactorScrubsKillmailSubmissionAPIErrorPayload(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	sink := &fakeErrorSink{}
	rep := newPrivacyReporter(sink, &now)

	body, err := json.Marshal(map[string]any{
		"rawText": "2026.12.28 23:37:25\nVictim: Herkules\nDestroyed: Reiver\nSystem: J51|221\nDamage Taken: 100\nInvolved parties:\nName: Morgoth (laid the final blow)\nDamage Done: 60\nName: WingmanAlpha\nDamage Done: 40\n",
		"attribution": map[string]any{
			"source":            "ghost_protocol",
			"victimCharacterId": "2112120207",
			"attackers": []map[string]any{
				{"seq": 0, "characterId": "2112120508"},
				{"seq": 1, "characterId": "0xdeadbeef01"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	summary := `reapers-arsenal API 400 (bad_request) [POST /api/killboard/v4/submissions]: {"error":"bad"} (payload: ` + string(body) + `)`
	rep.Report(ErrorReport{
		Category:  "killmail",
		ErrorCode: "killmail_upload_failed",
		Summary:   summary,
		Detail: map[string]any{
			"victimCharacterId": "2112120207",
			"character_id":      "0xdeadbeef01",
			"victim_id":         2001,
		},
	})
	if sent, sendErr := rep.SendPending(context.Background(), ""); sendErr != nil || !sent {
		t.Fatalf("send failed: sent=%v err=%v", sent, sendErr)
	}
	raw, _ := json.Marshal(sink.reports)
	out := string(raw)
	for _, secret := range []string{"Herkules", "Morgoth", "WingmanAlpha", "2112120207", "2112120508", "0xdeadbeef01", "2001"} {
		if strings.Contains(out, secret) {
			t.Fatalf("redacted telemetry leaked %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, RedactedMarker) {
		t.Fatalf("expected %q in scrubbed output: %s", RedactedMarker, out)
	}
}
