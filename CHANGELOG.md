# Changelog

## Unreleased

### Added
- Cross-platform Wails v2 desktop helper for Windows, macOS, and Linux.
- OAuth 2.1 + PKCE S256 login/logout against Reapers Arsenal (`https://arsenal.reapers.win` by default, overridable via `REAPERS_ARSENAL_ORIGIN`), with OS keychain token storage and serialized refresh rotation.
- Minimal-resource `exefile.exe` process detection gating low-frequency background map and killmail sync.
- Read-only (`observe` scope) GhostProtocol CLI discovery, pairing, and telemetry reader.
- Submit Current Fit workflow with honest deferred diagnostics for unmapped hull/placement telemetry.
- Basic Intel SITREP submission form (submission-only, pre-linked to current solar system).
