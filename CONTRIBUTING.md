# Contributing to Reapers Helper

Thank you for helping keep Reapers Helper lightweight, transparent, and trustworthy!

## Principles

- **Minimal scopes**: Keep GhostProtocol pairing read-only (`observe`) unless an explicit, reviewed opt-in workflow is approved.
- **Minimal resources**: Avoid polling when `exefile.exe` is closed and avoid heavy runtime dependencies.
- **Secrets in keychain only**: Never write tokens or credentials to disk or logs.
- **Testable without live game client**: All packages must be testable via mocks without invoking `ghostprotocol.exe` or external networks.

## Local Checks

```bash
go test -race ./...
go vet ./...
```

Sign commits and use Conventional Commits (`feat:`, `fix:`, `docs:`, `chore:`).
