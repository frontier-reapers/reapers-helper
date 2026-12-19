# Agent Instructions: Reapers Helper

## Architecture & Reliability Rules

- **Isolated circuit breakers:** Every background polling or reporting loop (`syncer`, presence/proximity telemetry, redacted error reporting) must use its own isolated circuit breaker and backoff state so failures in one subsystem never trip or halt unrelated loops.
- **Error-reporting safety:** Never allow a failed collection-error upload to enqueue another collection-error report. Scrub plausible names, OS user paths, emails, wallet addresses, tokens, and IPv4 addresses with `## REDACTED ##` before leaving the host.
- **Privacy & consent:** Telemetry presence/location reporting is strictly opt-in (`telemetry:write`, `proximity:read`, explicit consent recorded server-side). Disambiguate **Pause Sync** from **Pause Status**.
- **GhostProtocol scope:** Keep GhostProtocol pairing strictly read-only (`--scopes observe`).
