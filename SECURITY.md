# Security Policy

## Supported Versions

Only the latest release on `main` receives security fixes.

## Security Guarantees

- Reapers Helper requests only the read-only `observe` scope from GhostProtocol.
- All OAuth tokens are stored in the host operating system keychain and never written to plaintext files or logs.
- Remote API origins must use HTTPS; plaintext HTTP is restricted strictly to loopback addresses (`127.0.0.1`, `[::1]`, `localhost`) for local development.
- Presence/location telemetry is opt-in. `telemetry:write` and `proximity:read` are requested only when you enable it, and presence is reported only while both are granted and explicit consent is recorded server-side.
- Self-updates are applied only after an Ed25519-signed `SHA256SUMS.txt` verifies against the key embedded in the app, then the binary SHA-256 matches ([docs/RELEASE.md](docs/RELEASE.md)).
- Each release publishes CycloneDX SBOMs (Go and bundled frontend) and a cryptographic BOM ([docs/cbom.cdx.json](docs/cbom.cdx.json)).
- Reapers Helper never executes untrusted player-authored strings from EVE Frontier telemetry.

## Reporting a Vulnerability

Reapers Helper follows the central Reapers disclosure and triage process in [`frontier-reapers/reapers-security`](https://github.com/frontier-reapers/reapers-security/blob/main/SECURITY.md). Please do not open public GitHub issues, pull requests, discussions or Discord posts for vulnerabilities.

- **Report privately (preferred):** https://github.com/frontier-reapers/reapers-security/security/advisories/new
- **Alternatives:** DM `scetrov` on Discord, or send an encrypted report per the [encrypted contact guide](https://github.com/frontier-reapers/reapers-security/blob/main/docs/encrypted-contact.md).
- Advisories already opened on this repository are still accepted: https://github.com/frontier-reapers/reapers-helper/security/advisories/new

Include reproduction steps, affected version or commit SHA, and potential impact. Never include real tokens, logs or player data.

## Triage

The maintainer (`@scetrov`) triages reports and advisories from `reapers-security`, `govulncheck` scheduled-scan failures and Dependabot alerts. Targets for this small, friends-only project: acknowledge within 3 days, assess severity within 7 days, and ship or document a mitigation for confirmed high/critical issues within 30 days. See the [threat model](docs/THREAT_MODEL.md). Non-sensitive hardening work is tracked in [issue #8](https://github.com/frontier-reapers/reapers-helper/issues/8).
