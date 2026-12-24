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

Install the Git hook once per clone with [pre-commit](https://pre-commit.com/#install) and Go on your PATH:

```bash
pre-commit install
pre-commit run --all-files
```

The hook runs Gitleaks secret scanning, `go test -count=1 ./...`, `go vet ./...`, and a pinned `govulncheck` scan of the full Go module graph. The scan uses Go 1.27.5 or a newer toolchain selected by Go, and may need network access to download the toolchain, scanner, or vulnerability data.

Sign commits and use Conventional Commits (`feat:`, `fix:`, `docs:`, `chore:`).

## Rebuilding the 3D preview bundle

`frontend/dist/fitting-preview.bundle.js` is generated from pinned inputs (`frontend/package.json` + `package-lock.json`, Three.js `0.187.0`). Rebuild with `cd frontend && npm ci --ignore-scripts && npm run build:preview` and commit the result; CI (`frontend-bundle.yml`) fails if the committed bundle differs. Update `THIRD_PARTY_NOTICES.md` when bumping Three.js.
