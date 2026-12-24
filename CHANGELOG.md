# Changelog

## Unreleased

### Security
- Telemetry scopes (`telemetry:write`, `proximity:read`) are no longer requested at sign-in; they are requested through an opt-in scope upgrade, and consent is recorded only after both are granted. Presence now requires both scopes (previously only `telemetry:write`).
- Self-updates require an Ed25519-signed `SHA256SUMS.txt` (unsigned per-asset `.sha256` files are no longer accepted).
- Releases publish CycloneDX SBOMs and a cryptographic BOM, run in a protected `release` environment, and attest `SHA256SUMS.txt`.
- Added `govulncheck` workflow, pinned/reproducible Three.js bundle (`frontend/`), a Content Security Policy, and threat model / release documentation. Security reports now follow `frontier-reapers/reapers-security`.

### Added
- Cross-platform Wails v2 desktop helper for Windows, macOS, and Linux.
- OAuth 2.1 + PKCE S256 login/logout against Reapers Arsenal (`https://arsenal.reapers.win` by default, overridable via `REAPERS_ARSENAL_ORIGIN`), with OS keychain token storage and serialized refresh rotation.
- Minimal-resource `exefile.exe` process detection gating low-frequency background map and killmail sync.
- Read-only (`observe` scope) GhostProtocol CLI discovery, pairing, and telemetry reader.
- Automatic GhostProtocol CLI discovery from the running `exefile.exe` / `EVE Frontier` process path and Windows fixed-drive scans (`[C-Z]:\CCP\EVE Frontier\` and `[C-Z]:\Games\CCP\EVE Frontier\`).
- Local `preferences.json` persistence (under the OS user config directory) with a cross-platform **Browse…** file picker in the UI for custom GhostProtocol executable locations.
- Submit Current Fit workflow supporting arbitrary composite multi-section Cycle 8 hulls (`schemaVersion: 3`), lossless GhostProtocol interior/exterior/port/link telemetry, and an on-demand Three.js 3D Preview modal.
- Basic Intel SITREP submission form (submission-only, pre-linked to current solar system).
- Single-instance enforcement across Windows, macOS, and Linux (focusing and restoring the existing window when a secondary launch is attempted, then exiting cleanly).
- Serialized GhostProtocol CLI execution with exponential backoff, automatic retry, and an open circuit breaker after repeated failures—complete with a prominent UI error banner and **Re-arm** button.
