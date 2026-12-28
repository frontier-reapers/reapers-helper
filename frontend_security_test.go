package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The WebView renders player-authored strings, so the shell must stay CSP-compatible and
// app code must render them as text (see docs/THREAT_MODEL.md).
func TestFrontendShellIsCSPCompatibleAndTextOnly(t *testing.T) {
	htmlRaw, err := os.ReadFile("frontend/dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlRaw)
	for _, want := range []string{"Content-Security-Policy", "default-src 'self'", "script-src 'self'", "object-src 'none'", "base-uri 'none'"} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html CSP missing %q", want)
		}
	}
	if strings.Contains(html, "unsafe-inline") || strings.Contains(html, "unsafe-eval") {
		t.Error("CSP must not allow unsafe-inline or unsafe-eval")
	}
	if regexp.MustCompile(`<script(?:\s[^>]*)?>\s*[^<\s]`).MatchString(html) {
		t.Error("index.html must not contain inline scripts")
	}
	if regexp.MustCompile(`(?i)\s(on[a-z]+|style)\s*=`).MatchString(html) {
		t.Error("index.html must not contain inline event handlers or style attributes")
	}

	appRaw, err := os.ReadFile("frontend/dist/app.js")
	if err != nil {
		t.Fatal(err)
	}
	app := string(appRaw)
	for _, banned := range []string{"outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function("} {
		if strings.Contains(app, banned) {
			t.Errorf("app.js must not use %s", banned)
		}
	}
	if regexp.MustCompile(`innerHTML\s*=\s*[^"\s;]|innerHTML\s*=\s*"[^"]`).MatchString(app) {
		t.Error(`app.js may assign innerHTML only to "" (clearing); render data with textContent`)
	}
}

func TestFrontendPrivacyAndLogTransparencyContracts(t *testing.T) {
	htmlRaw, err := os.ReadFile("frontend/dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlRaw)
	if strings.Contains(html, "Nothing is shared") {
		t.Error("index.html must not claim 'Nothing is shared' broadly in the telemetry dialog")
	}
	for _, want := range []string{
		`id="privacy-modal"`,
		`id="btn-privacy"`,
		`id="btn-logs-view-raw"`,
		`id="btn-logs-view-redacted"`,
		`id="btn-logs-copy-redacted"`,
		`id="btn-logs-copy-raw"`,
		"Copy Redacted",
		"Copy Raw (Unredacted)",
		"7 UTC days",
		"survives restart",
		"REAPERS_HELPER_AUTO_UPDATE=false",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html missing required privacy/transparency element or text %q", want)
		}
	}

	appRaw, err := os.ReadFile("frontend/dist/app.js")
	if err != nil {
		t.Fatal(err)
	}
	app := string(appRaw)
	if strings.Contains(app, "opt out, click 'Pause Status'") {
		t.Error("app.js must not describe Pause Status as an opt-out")
	}
	for _, want := range []string{
		"lastLogout",
		"OS keychain token removed",
		"Server OAuth grant revoked",
		"OpenPrivacyNotice",
		"OpenAccountConnections",
		"formatLogText(latestLogsView, true)",
		"formatLogText(latestLogsView, false)",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js missing required privacy/logout/log handling %q", want)
		}
	}
}
