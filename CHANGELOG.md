# Changelog

## Unreleased

### Added
- Cross-platform Wails v2 desktop helper for Windows, macOS, and Linux.
- OAuth 2.1 + PKCE S256 login/logout against Reapers Arsenal (`https://arsenal.reapers.win` by default, overridable via `REAPERS_ARSENAL_ORIGIN`), with OS keychain token storage and serialized refresh rotation.
- Minimal-resource `exefile.exe` process detection gating low-frequency background map and killmail sync.
- Read-only (`observe` scope) GhostProtocol CLI discovery, pairing, and telemetry reader.
- Automatic GhostProtocol CLI discovery from the running `exefile.exe` / `EVE Frontier` process path and Windows fixed-drive scans (`[C-Z]:\CCP\EVE Frontier\` and `[C-Z]:\Games\CCP\EVE Frontier\`).
- Local `preferences.json` persistence (under the OS user config directory) with a cross-platform **Browse…** file picker in the UI for custom GhostProtocol executable locations.
- Submit Current Fit workflow supporting arbitrary composite multi-section Cycle 8 hulls (`schemaVersion: 3`), lossless GhostProtocol interior/exterior/port/link telemetry, and an on-demand Three.js 3D Preview modal.
- Basic Intel SITREP submission form (submission-only, pre-linked to current solar system).
