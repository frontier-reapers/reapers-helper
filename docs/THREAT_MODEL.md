# Threat Model

Lightweight, maintainer-reviewed model for a small friends-only user group. Repeat the review whenever authentication, telemetry, native bindings or the updater change (tracked in [issue #8](https://github.com/frontier-reapers/reapers-helper/issues/8)). Report vulnerabilities per [SECURITY.md](../SECURITY.md) (central process: [`frontier-reapers/reapers-security`](https://github.com/frontier-reapers/reapers-security)).

## Components and trust boundaries

| Component | Trust | Notes |
| --- | --- | --- |
| GhostProtocol CLI (game CLI) | Local, user-installed; output is untrusted data | Pairing is read-only (`--scopes observe`, default in `internal/config` and `internal/ghost`). Output includes player-authored strings. |
| WebView + Wails native bridge | Local UI; treated as semi-trusted | Only `frontend/dist` assets are served (no remote content). CSP in `index.html`; player data rendered with `textContent` only (enforced by `frontend_security_test.go`). |
| OS keychain | Trusted store | OAuth tokens only; no plaintext fallback (`internal/oauth` tests). |
| Reapers Arsenal API | Remote, authenticated, HTTPS | OAuth 2.1 + PKCE S256, state and issuer checks. Server-side controls are confirmed below and in [PRIVACY.md](PRIVACY.md). |
| Telemetry (presence, redacted error reports) | Opt-in / user-approved | Presence needs `telemetry:write` + `proximity:read` and current server-recorded consent (requested only on opt-in scope upgrade). Redacted error reports need only `telemetry:write` and per-report user approval. |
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
| Browser links | `OpenArsenal`, `OpenPrivacyNotice`, `OpenAccountConnections` | Zero-arg methods; validate configured origin via `config.ValidateOrigin` before opening `/`, `/privacy`, or `/account/connections` in the system browser. |
| Window / logs | `ShowWindow`, `Quit`, `SaveWindowState`, `OpenLogFolder`, `LogClientError` | Client log messages are length-capped and single-lined. `GetLogs` returns both raw and redacted views. |

## OAuth scope mapping

Helper requests the smallest scope set required for its active API calls (verified by `internal/oauth/scopes_test.go`). Unused read scopes (`killboard:read`, `intel:read`, `fittings:read`) are intentionally excluded.

### Default initial scopes

Exact value of `oauth.DefaultScopes`: `account:read map:read map:write killboard:write fittings:write intel:write industry:write`

| Scope | Required API operation(s) |
| --- | --- |
| `account:read` | `GET /api/account/character` (identity, role, telemetry eligibility & consent state) |
| `map:read` | `GET /api/worlds`, `GET /api/graph?kind=systems`, `GET /api/graph?kind=connections` |
| `map:write` | `POST /api/systems`, `POST /api/systems/{id}/surveys`, `POST /api/connections` |
| `killboard:write` | `POST /api/killboard/v4/submissions` |
| `fittings:write` | `POST /api/fittings` |
| `intel:write` | `POST /api/intel/sitreps` |
| `industry:write` | `POST /api/industry/ores`, `POST /api/industry/materials`, `POST /api/industry/schemas`, `POST /api/industry/yields` |

### Optional telemetry scopes (requested only on opt-in scope upgrade)

| Scope | Required API operation(s) |
| --- | --- |
| `telemetry:write` | `PUT /api/telemetry/presence`, `POST /api/telemetry/consent`, `POST /api/telemetry/errors` (approved redacted error reports require only `telemetry:write`) |
| `proximity:read` | Returns same-system online pilots from `PUT /api/telemetry/presence` (live presence is gated locally on holding *both* `telemetry:write` and `proximity:read` plus recorded consent) |

## Principal threats

1. **Malicious or tampered update**: mitigated by Ed25519 signature + checksum + HTTPS-only (loopback excepted), build provenance attestation, protected `release` environment ([RELEASE.md](RELEASE.md)).
2. **Token theft**: tokens only in the OS keychain; revoked on logout; refresh rotation serialized.
3. **Unconsented location disclosure**: presence needs eligibility, both scopes and current consent; all checked locally on every cycle and re-checked by the server (tests in `internal/telemetry/gating_test.go`).
4. **Player-authored content injection**: text-only rendering and CSP; no player strings executed.
5. **Sensitive data in diagnostics**: redaction to `## REDACTED ##` before leaving the host, user approval, de-duplication and rate limit, no recursive reports on failure.
6. **Cascading failure**: each loop has an isolated circuit breaker.
7. **Supply chain**: pinned Go modules, `govulncheck` (PR + weekly), pinned and reproduced frontend bundle, SBOMs and CBOM per release, SHA-pinned actions.

## Server-side controls (confirmed against Reapers Arsenal)

Confirmed from Reapers Arsenal's `worker/telemetry.ts`, `worker/member-api-policy.ts`, `worker/oauth-token.ts`, and published privacy notice ([`https://arsenal.reapers.win/privacy`](https://arsenal.reapers.win/privacy); summarized in [PRIVACY.md](PRIVACY.md)):

- **Presence & consent storage:** `character_telemetry_presence` stores one current-state row per character (no location history). Characters *appear* offline after 12 minutes without a heartbeat. Pausing hides live status in Admin APIs and proximity responses while keeping the last stored solar system in that row until overwritten, account deletion, or an operator DM deletion request.
- **Diagnostic error reports:** Accessible to SuperAdmin and specifically delegated triage tools. Addressed rows expire after 30 days and open rows after 90 days from last occurrence (logical access stops immediately at expiry; hourly bounded cleanup targets purge within 72 hours under normal load).
- **Revocation vs deletion:** Revoking an OAuth grant (via `/api/oauth/revoke` or `/account/connections`) stops future submissions from that client immediately without erasing the stored presence row. Account deletion or a private Discord DM to `scetrov` removes the stored presence row and resets consent.
- **Backups:** Cloudflare hosts Reapers Arsenal, D1, and R2 and manages provider recovery copies.
