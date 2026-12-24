# Threat Model

Lightweight, maintainer-reviewed model for a small friends-only user group. Repeat the review whenever authentication, telemetry, native bindings or the updater change (tracked in [issue #8](https://github.com/frontier-reapers/reapers-helper/issues/8)). Report vulnerabilities per [SECURITY.md](../SECURITY.md) (central process: [`frontier-reapers/reapers-security`](https://github.com/frontier-reapers/reapers-security)).

## Components and trust boundaries

| Component | Trust | Notes |
| --- | --- | --- |
| GhostProtocol CLI (game CLI) | Local, user-installed; output is untrusted data | Pairing is read-only (`--scopes observe`, default in `internal/config` and `internal/ghost`). Output includes player-authored strings. |
| WebView + Wails native bridge | Local UI; treated as semi-trusted | Only `frontend/dist` assets are served (no remote content). CSP in `index.html`; player data rendered with `textContent` only (enforced by `frontend_security_test.go`). |
| OS keychain | Trusted store | OAuth tokens only; no plaintext fallback (`internal/oauth` tests). |
| Reapers Arsenal API | Remote, authenticated, HTTPS | OAuth 2.1 + PKCE S256, state and issuer checks. Server-side consent, retention and access controls are **out of scope here** (see below). |
| Telemetry (presence, redacted error reports) | Opt-in | Needs `telemetry:write` + `proximity:read` (presence) and current server-recorded consent. Scopes are requested only on opt-in (scope upgrade). |
| Update service (GitHub Releases) | Untrusted transport | Updates apply only after an Ed25519-signed `SHA256SUMS.txt` verifies against the embedded release key, then the binary SHA-256 matches. |

## Wails native API surface

Every exported method on `App` is callable from the WebView. Inputs are validated in Go; the UI is not trusted to enforce rules.

| Group | Methods | Input validation / effect |
| --- | --- | --- |
| State | `GetState`, `GetSettings`, `GetLogs`, `GetFittingCatalog`, `GetSitrepSuggestion` | Read-only. |
| Auth | `Login`, `CancelLogin`, `Logout` | No caller-supplied URLs; scopes fixed in Go. |
| Telemetry | `PauseTelemetryStatus`, `ResumeTelemetryStatus`, `DismissTelemetryWarning`, `AcceptTelemetryUpgrade`, `DismissTelemetryUpgrade`, `RearmTelemetry`, `RearmErrorReporting`, `SendPendingErrorReport`, `IgnorePendingErrorReport`, `SendAllPendingErrorReports`, `IgnoreAllPendingErrorReports` | Duration whitelist; consent is recorded only after both scopes are granted; error reports are redacted server-bound payloads built in Go. |
| Sync / pairing | `PairGhostProtocol`, `SelectGameCharacter`, `SetSyncPaused`, `SyncNow`, `RearmSync` | Selection state only; no paths or URLs accepted. |
| GhostProtocol path | `ChooseGhostCLI`, `SetGhostCLI`, `ResetGhostCLI` | Path must exist, be a regular file and be named `ghostprotocol` or `ghostprotocol.exe`. **Residual risk:** a compromised WebView could still point the helper at any file with that name; mitigated by CSP, no remote content and text-only rendering. |
| Content | `InspectCurrentFit`, `SubmitCurrentFit`, `SubmitSitrep` | Structured inputs; submitted to the authenticated Arsenal API (server-side validation applies). |
| Settings | `SaveSettings`, `ResetSettings` | `Settings.Validate()`. |
| Updater | `CheckForUpdate`, `ApplyUpdate`, `OpenUpdateRelease`, `OpenUpdateStore` | No caller URLs; external links come from validated release metadata. |
| Window / logs | `ShowWindow`, `Quit`, `SaveWindowState`, `OpenLogFolder`, `LogClientError` | Client log messages are length-capped and single-lined. |

## Principal threats

1. **Malicious or tampered update**: mitigated by Ed25519 signature + checksum + HTTPS-only (loopback excepted), build provenance attestation, protected `release` environment ([RELEASE.md](RELEASE.md)).
2. **Token theft**: tokens only in the OS keychain; revoked on logout; refresh rotation serialized.
3. **Unconsented location disclosure**: presence needs eligibility, both scopes and current consent; all checked locally on every cycle and re-checked by the server (tests in `internal/telemetry/gating_test.go`).
4. **Player-authored content injection**: text-only rendering and CSP; no player strings executed.
5. **Sensitive data in diagnostics**: redaction to `## REDACTED ##` before leaving the host, user approval, de-duplication and rate limit, no recursive reports on failure.
6. **Cascading failure**: each loop has an isolated circuit breaker.
7. **Supply chain**: pinned Go modules, `govulncheck` (PR + weekly), pinned and reproduced frontend bundle, SBOMs and CBOM per release, SHA-pinned actions.

## Needs separate confirmation (server side, Reapers Arsenal)

- Consent record retention, withdrawal and audit trail.
- Access control on presence and proximity data (who can read whom).
- Retention period for presence/location and diagnostic reports.
- Revocation semantics of OAuth grants when scopes are narrowed.
