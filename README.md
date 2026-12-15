![Reapers Helper — Lightweight EVE Frontier GhostProtocol desktop companion for Reapers Arsenal](docs/assets/social-banner.png)

# Reapers Helper

Lightweight, open-source desktop helper connecting EVE Frontier's local **GhostProtocol** CLI to the **[Reapers Arsenal](https://arsenal.reapers.win)** Member API.

Built with **Go** and **Wails v2** (native OS WebView: WebView2 on Windows, WKWebView on macOS, WebKitGTK on Linux — no bundled Chromium).

## What It Does

- **Minimal GhostProtocol permissions (`observe` only)**: Pairs read-only with the local EVE Frontier client. It cannot fly your ship, touch your cargo, or sign wallet transactions.
- **Minimal resource footprint**: Monitors whether `exefile.exe` (or `EVE Frontier` on macOS) is running using native OS process inspection. When the game is closed, Reapers Helper stays idle and never invokes GhostProtocol. When open, it syncs on a low-frequency background timer (default 45s) with in-memory deduplication.
- **Transparent OAuth 2.1 + PKCE sign-in**: Authenticates via your system browser against [Reapers Arsenal](https://arsenal.reapers.win) (`https://arsenal.reapers.win`, overridable via `REAPERS_ARSENAL_ORIGIN` for local dev), displays the connected EVE Frontier wallet and submission character, and stores all OAuth tokens exclusively in your **OS keychain** (Windows Credential Manager, macOS Keychain, Linux Secret Service).
- **Background Map & Killmail Sync**: Syncs discovered star-map systems, system survey metadata, stargate connections, and (where documented) kill reports to Reapers Arsenal.
- **Basic Helper Actions**:
  - **Submit Current Fit**: Reads active ship sections, modules, and links via GhostProtocol (`list_sections`, `list_modules`, `list_module_links`), maps arbitrary composite hulls against the embedded Stillness static catalog (`v3` schema), previews them on demand in a 3D Three.js modal (**Preview**), and submits to Reapers Arsenal.
  - **Submit Intel SITREP**: Basic submission-only form (no SITREP viewer) pre-linked to your current solar system.
- **Automatic Self-Updates**: Release builds check official GitHub Releases for `frontier-reapers/reapers-helper` at most once every 4 hours (persisted across restarts, using conditional `ETag` requests), verify the downloaded binary's SHA-256 checksum against the release checksum asset, replace the executable, and relaunch automatically. Local `"dev"` builds skip auto-update checks.

## Security & Transparency

- **Zero hidden telemetry**: Reapers Helper talks only to your local `ghostprotocol` CLI, the configured Reapers Arsenal origin, and (at most once every 4 hours in release builds, unless disabled) GitHub Releases (`api.github.com` / `github.com` / `*.githubusercontent.com`) to check for and verify application updates.
- **OS Keychain only**: Refresh and access tokens are never written to plaintext files or logs.
- **Logging out revokes access**: Clicking **Log Out** sends RFC 7009 token revocation to `/api/oauth/revoke` and deletes the keychain entry.
- **Exact OAuth scopes requested**: `account:read map:read map:write killboard:read killboard:write fittings:read fittings:write intel:read intel:write` (you can inspect and narrow scopes on the Reapers Arsenal consent screen).

## Environment Variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `REAPERS_ARSENAL_ORIGIN` | `https://arsenal.reapers.win` | Reapers Arsenal origin (`https://` required; `http://` allowed only for loopback dev hosts). |
| `GHOSTPROTOCOL_CLI` | Auto-detected | Explicit path to `ghostprotocol.exe` / `ghostprotocol`. |
| `EVE_FRONTIER_SERVER` | `stillness` | EVE Frontier server directory (`stillness` or `liminality`). |
| `REAPERS_HELPER_POLL_SECONDS` | `45` | Background sync cadence in seconds when the game client is open (minimum `15`). |
| `REAPERS_HELPER_CLIENT_CHECK_SECONDS` | `15` | Cadence in seconds for checking whether `exefile.exe` is running (minimum `5`). |
| `REAPERS_HELPER_AUTO_UPDATE` | `true` | Enable/disable automatic GitHub Releases self-updates (`true`/`false`, `1`/`0`). |
| `REAPERS_HELPER_UPDATE_INTERVAL_SECONDS` | `14400` | Cadence in seconds between GitHub Releases update checks (enforced minimum `14400` / 4 hours). |
| `REAPERS_HELPER_UPDATE_REPO` | `frontier-reapers/reapers-helper` | GitHub `owner/repo` checked for official releases. |

## Building from Source

### Prerequisites

- **Go 1.26+**
- **Wails v2** (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.2`) — or `go build` directly with OS WebView headers:
  - **Windows**: WebView2 runtime (pre-installed on Windows 10/11)
  - **macOS**: Xcode Command Line Tools (WKWebView)
  - **Linux**: `gcc`, `pkg-config`, `gtk3`, and `webkit2gtk-4.1` (build with `-tags webkit2_41`) or `webkit2gtk-4.0`

### Commands

```bash
# Run unit tests (never contacts ghostprotocol.exe)
go test -race ./...

# Build desktop binary (Linux with WebKitGTK 4.1)
go build -tags "desktop,production,webkit2_41" -ldflags "-s -w" -o dist/reapers-helper .

# Or build via Wails CLI
wails build
```

### Prebuilt Releases

Prebuilt Windows, macOS, and Linux binaries on GitHub Releases are currently unsigned, so Windows SmartScreen or macOS Gatekeeper may prompt on first launch. Verify downloads using the attached `SHA256SUMS.txt` or per-artifact `.sha256` checksum files.

## Deferred Features

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#deferred-features) for capabilities intentionally deferred until upstream GhostProtocol schemas or write-scope testing are available (e.g. pushing fittings into the EVE Frontier client, unmapped live fitting cell geometry, and undocumented kill-report fields).

## Community & Policies

- [Contributing Guide](CONTRIBUTING.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)
- [Accessibility Statement](ACCESSIBILITY.md)
- [Security Policy](SECURITY.md)

## License

[MIT](LICENSE)
