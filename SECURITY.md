# Security Policy

## Supported Versions

Only the latest release on `main` receives security fixes.

## Security Guarantees

- Reapers Helper requests only the read-only `observe` scope from GhostProtocol.
- All OAuth tokens are stored in the host operating system keychain and never written to plaintext files or logs.
- Remote API origins must use HTTPS; plaintext HTTP is restricted strictly to loopback addresses (`127.0.0.1`, `[::1]`, `localhost`) for local development.
- Reapers Helper never executes untrusted player-authored strings from EVE Frontier telemetry.

## Reporting a Vulnerability

Please do not open public GitHub issues for security vulnerabilities. Report vulnerabilities privately via GitHub Security Advisories on `frontier-reapers/reapers-helper`:

- **Report privately:** https://github.com/frontier-reapers/reapers-helper/security/advisories/new

Include reproduction steps, affected version or commit SHA, and potential impact.
