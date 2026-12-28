# Architecture & Security Model

## Component Overview

```text
+---------------------------------------------------------------+
|  Reapers Helper (Wails v2 Native OS WebView Desktop App)      |
|                                                               |
|  frontend/dist/ (embedded static HTML/CSS/JS, zero CDN deps)  |
|       |  Wails Go<->JS bindings + state:updated events        |
|  app.go (App controller)                                      |
|   ├── internal/config      Env validation (HTTPS / loopback)  |
|   ├── internal/singleinstance Single-instance lock & focus IPC  |
|   ├── internal/keychain    OS Keychain (go-keyring)           |
|   ├── internal/oauth       OAuth 2.1 + PKCE S256 + DCR        |
|   ├── internal/arsenal     Reapers Arsenal Member API client  |
|   ├── internal/procwatch   Native exefile.exe process check   |
|   ├── internal/ghost       Read-only GhostProtocol CLI client |
|   ├── internal/fitting     Live ship -> v3 fitting mapper     |
|   ├── internal/killmail    Kill report -> Carbon converter    |
|   ├── internal/syncer      Client-gated background syncer     |
|   ├── internal/telemetry   Isolated presence, proximity & errors|
|   ├── internal/version     Build-time release semver tag      |
|   └── internal/updater     4h GitHub Releases self-updater    |
+---------------------------------------------------------------+
```

## Resource & Rate-Limit Design

1. **Client-gated polling**: `internal/procwatch` inspects OS processes directly (`/proc` on Linux, `CreateToolhelp32Snapshot` on Windows, bounded `ps` on macOS). When `exefile.exe` is not running, `ghostprotocol` is never spawned.
2. **Low-frequency sync + deduplication**: When `exefile.exe` is running and paired, `internal/syncer` polls every 45s (configurable, minimum 15s), caches known world systems/connections per world ID, and sends deterministic `Idempotency-Key` headers on writes.
3. **Serialized refresh rotation**: `internal/oauth.Manager` holds a mutex across access-token expiry checks and `refresh_token` rotation so concurrent requests never replay a rotated refresh token.
4. **Single-instance enforcement & serialized CLI execution**: `internal/singleinstance` acquires a per-user OS lock (`Local\` mutex + user-scoped named pipe on Windows; `flock` + Unix domain socket on Linux/macOS) before starting Wails or background sync. Secondary launches signal the primary instance to restore/focus its window and exit cleanly. Within the active instance, `internal/ghost.Client` serializes `ghostprotocol` subprocess invocations.
5. **Exponential backoff & circuit breaker**: `internal/syncer.Syncer` applies exponential backoff (`5s → 10s → 20s → 40s`, capped at `60s`) on consecutive GhostProtocol or sync failures and trips an open circuit breaker after 5 consecutive failures, halting further `ghostprotocol` calls until the user clicks **Re-arm** in the UI.
6. **Rate-limited, user-confirmed self-updates**: `internal/updater` persists the last GitHub Releases check timestamp (`updater-state.json` under the user config directory) so checks happen at most once every 4 hours even across restarts, uses conditional `ETag` headers, skips drafts/prereleases, and surfaces an `"available"` notification in the UI. Only when the user clicks **Accept & Update** (`App.ApplyUpdate`) does it download from allowed GitHub HTTPS origins, verify the release `.sha256` / `SHA256SUMS.txt` checksum, stage and replace the executable, and perform a PID-monitored relaunch (cleaning up `.old` backups on Windows startup).

## Data Flow & Privacy Boundaries

- **GhostProtocol scope**: Pairing requests `--scopes observe` only. No ship flight, combat, cargo, build, or wallet commands are issued.
- **Secrets**: OAuth access tokens, refresh tokens, and client registration metadata are stored solely in the host OS keychain (`service="reapers-helper"`, keyed by origin).
- **Character attribution**: Reapers Arsenal enforces character identity server-side from the OAuth grant. If the user selects a different local EVE Frontier client character than their Reapers Arsenal OAuth character, the GUI displays an explicit mismatch warning.
- **Industry catalog contributions**: The regular sync pass, while signed in, paired and unpaused with `industry:write`, reads `list_industry`, `list_recipes`, and (best-effort) `list_modules` to resolve fitted facility type IDs, and uses `show_info` for public type metadata. Facility instance IDs may select a local read but are never uploaded, and arbitrary facility display names are not used. Schemas contain only allowlisted recipe inputs and outputs; ore definitions require public reprocessing metadata, and materials are discovered from mass-based recipe items and qualifying types. A separate catalog cooldown backs off failing scans or uploads for 5–40 minutes without counting failures against other sync work. Batches respect Arsenal’s 50-record and 64 KiB limits. Acknowledged payload hashes are kept in memory for the current Helper run; Arsenal keeps the first definition per ID, even when a changed definition is submitted.
- **No SITREP viewer**: Per scope, Reapers Helper only provides a basic form to submit SITREPs (`POST /api/intel/sitreps`) and never fetches or renders SITREP feeds.

## Deferred Features

The following capabilities are intentionally deferred and do not block core operation:

1. **Pushing fittings into the EVE Frontier client**: Requires write GhostProtocol scopes (`ship`, `build`, `cargo`) and live client verification. Full reconfiguration metadata (`layout` joints/connectors, `gpAnchor`, `gpOrientation`, `quarterTurns`, `port` mounts, `links`, `online`, `chargeTypeId`, `shipPowered`) is captured in `schemaVersion: 3` payloads ready for future write-scope reconfiguration.
2. **Unmapped custom module placements**: If `list_sections` omits `type_id` or `list_modules` omits placement coordinates/cells, Reapers Helper reports the exact gap rather than submitting invalid payloads.
3. **Unrecognized `list_kill_reports` response schemas**: `internal/killmail` accepts either direct Carbon `raw_text` or structured kill-report fields. Entries missing required fields (or client-side `list_kill_reports` caching caveats) are skipped cleanly with a status note and do not interrupt map syncing.
