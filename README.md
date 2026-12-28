![Reapers Helper — Lightweight EVE Frontier GhostProtocol desktop companion for Reapers Arsenal](docs/assets/social-banner.png)

# Reapers Helper

Lightweight, open-source desktop helper connecting EVE Frontier's local **GhostProtocol** CLI to the **[Reapers Arsenal](https://arsenal.reapers.win)** Member API.

Built with **Go** and **Wails v2** (native OS WebView: WebView2 on Windows, WKWebView on macOS, WebKitGTK on Linux — no bundled Chromium).

## What It Does

- **Minimal GhostProtocol permissions (`observe` only)**: Pairs read-only with the local EVE Frontier client. It cannot fly your ship, touch your cargo, or sign wallet transactions.
- **Minimal resource footprint**: Monitors whether `exefile.exe` (or `EVE Frontier` on macOS) is running using native OS process inspection. When the game is closed, Reapers Helper stays idle and never invokes GhostProtocol. When open, it syncs on a low-frequency background timer (default 45s) with in-memory deduplication.
- **Minimize to system tray on close**: Closing the window hides Reapers Helper to the system tray by default (`REAPERS_HELPER_MINIMIZE_TO_TRAY=true`) so background syncing keeps running. Use the tray icon menu (**Show Reapers Helper** / **Quit Reapers Helper**) or the **Quit** button in the top bar to exit completely.
- **Transparent OAuth 2.1 + PKCE sign-in**: Authenticates via your system browser against [Reapers Arsenal](https://arsenal.reapers.win) (`https://arsenal.reapers.win`, overridable via `REAPERS_ARSENAL_ORIGIN` for local dev), displays the connected EVE Frontier wallet and submission character, and stores all OAuth tokens exclusively in your **OS keychain** (Windows Credential Manager, macOS Keychain, Linux Secret Service).
- **Background Map & Killmail Sync**: Syncs discovered star-map systems, system survey metadata, stargate connections, and (where documented) kill reports to Reapers Arsenal.
- **Industry catalog sync**: With `industry:write`, Helper uses read-only `list_industry`, `list_recipes`, and `show_info` to contribute public print/refine definitions and available ore/material metadata. It excludes inventory, jobs, and facility instance identifiers, and retries catalog failures separately from normal sync. Arsenal keeps the first definition per ID; these reports do not replace the bundled Industry views.
- **Industry mining sync**: With the `industry:write` scope, new `You mined N units of <ore>` messages from the in-game log (`list_game_messages`) are pushed to the Reapers Arsenal Industry yield log as `(mining)` gamelog lines. Re-sent lines are deduplicated server-side.
- **Unmapped kill reports**: Kill reports the helper cannot convert to a killmail are listed under **Background Sync -> Unmapped kill reports** with the reason, field names and a size-bounded JSON sample (copyable) so the schema can be mapped.
- **Logs**: Reapers Helper writes to `<user config dir>/reapers-helper/reapers-helper.log` (override with `REAPERS_HELPER_LOG_FILE`). Logs rotate at midnight UTC and at 2 MiB, with at most one size backup per day. The current UTC day and the previous six are kept (7 UTC days total). Click **Logs** in the top bar to view local logs (raw by default, with a **Redacted** preview toggle). **Copy Redacted** (default) replaces names, OS user paths, emails, wallets, tokens, and IPs with `## REDACTED ##`; **Copy Raw (Unredacted)** is labeled separately. Click **Open Folder** to inspect or manually delete local log files.
- **Settings**: The **Settings** button edits SITREP pre-fill refresh, background sync interval, and minimize-to-tray. Values are saved to `preferences.json` in the same folder as the log file.
- **Window memory**: The window size, position and maximised state are restored on startup (the position is relative to the monitor the window opens on and is clamped to stay visible).
- **Basic Helper Actions**:
  - **Submit Current Fit**: Reads active ship sections, modules, and links via GhostProtocol (`list_sections`, `list_modules`, `list_module_links`), maps arbitrary composite hulls against the embedded Stillness static catalog (`v3` schema), previews them on demand in a 3D Three.js modal (**Preview**), and submits to Reapers Arsenal.
  - **Submit Intel SITREP**: Basic submission-only form (no SITREP viewer) pre-linked to your current solar system. While the panel is open, the observed time and a suggested observed fact (from `list_nearby` and `list_visible_structures`) refresh automatically, reading GhostProtocol at most once per minute; anything you have typed is never overwritten.
- **Automatic Update Checks (Manual Installation)**: Eligible release builds default to checking official GitHub Releases for `frontier-reapers/reapers-helper` automatically at most once every 4 hours (persisted across restarts, conditional `ETag` requests; the HTTP request includes the Helper version in `User-Agent`). Click the version number in the top bar to check GitHub immediately (debounced for 5 seconds). Set `REAPERS_HELPER_AUTO_UPDATE=false` to disable automatic checks; local `"dev"` builds skip automatic checks. Downloading, Ed25519 signature + SHA-256 verification, executable replacement, and relaunching only occur when you explicitly click **Accept & Update** (or **Update Now** in Microsoft Store installs).

## Installation & Setup

### 1. Download from GitHub Releases

Download the binary for your operating system from the [latest GitHub Release](https://github.com/frontier-reapers/reapers-helper/releases/latest):

| Platform | Architecture | Release Asset | SHA-256 |
| --- | --- | --- | --- |
| Windows | x64 (`amd64`) | [`reapers-helper-windows-amd64.exe`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-windows-amd64.exe) | [`.sha256`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-windows-amd64.exe.sha256) |
| Windows (MSIX) | x64 (`amd64`) | [`reapers-helper-windows-amd64.msix`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-windows-amd64.msix) | [`.sha256`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-windows-amd64.msix.sha256) |
| macOS | Apple Silicon (`arm64`) | [`reapers-helper-darwin-arm64`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-darwin-arm64) | [`.sha256`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-darwin-arm64.sha256) |
| Linux | x64 (`amd64`) | [`reapers-helper-linux-amd64`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-linux-amd64) | [`.sha256`](https://github.com/frontier-reapers/reapers-helper/releases/latest/download/reapers-helper-linux-amd64.sha256) |

Each release also attaches `SHA256SUMS.txt` and per-artifact `.sha256` checksum files. Prebuilt binaries are currently unsigned, so Windows SmartScreen or macOS Gatekeeper may prompt on first launch.

#### Windows

1. Download `reapers-helper-windows-amd64.exe` (and optionally `reapers-helper-windows-amd64.exe.sha256`).
2. Move the executable to a permanent, user-writable folder (for example `%LOCALAPPDATA%\ReapersHelper\reapers-helper.exe`) so automatic self-updates can replace it cleanly.
3. *(Optional)* Verify the SHA-256 checksum in PowerShell:
   ```powershell
   Get-FileHash .\reapers-helper-windows-amd64.exe -Algorithm SHA256
   Get-Content .\reapers-helper-windows-amd64.exe.sha256
   ```
4. Double-click the executable to launch it (Windows 10/11 includes the required WebView2 runtime). If Windows SmartScreen appears because the binary is unsigned, choose **More info** -> **Run anyway**.

#### macOS (Apple Silicon)

1. Download `reapers-helper-darwin-arm64` (and optionally `reapers-helper-darwin-arm64.sha256`) into a user-writable folder such as `~/Applications/ReapersHelper/`.
2. *(Optional)* Verify the checksum and make the binary executable:
   ```bash
   shasum -a 256 -c reapers-helper-darwin-arm64.sha256
   chmod +x ./reapers-helper-darwin-arm64
   ```
3. If macOS Gatekeeper blocks the unsigned binary on first launch, clear the quarantine attribute or allow it in **System Settings -> Privacy & Security -> Open Anyway**:
   ```bash
   xattr -d com.apple.quarantine ./reapers-helper-darwin-arm64
   ./reapers-helper-darwin-arm64
   ```

#### Linux (x64)

1. Ensure runtime dependencies are installed: `gtk3` and `webkit2gtk-4.1` (for example `libgtk-3-0` and `libwebkit2gtk-4.1-0` on Debian/Ubuntu), a Secret Service keyring daemon (for OS keychain token storage), and StatusNotifier tray support if using minimize-to-tray.
2. Download `reapers-helper-linux-amd64` (and optionally `reapers-helper-linux-amd64.sha256`) into a user-writable directory such as `~/.local/bin/` so automatic self-updates can replace it.
3. *(Optional)* Verify the checksum, make the binary executable, and launch it:
   ```bash
   sha256sum -c reapers-helper-linux-amd64.sha256
   chmod +x ./reapers-helper-linux-amd64
   ./reapers-helper-linux-amd64
   ```
4. **Lutris / Wine / GE-Proton**: Reapers Helper automatically discovers EVE Frontier prefixes from running `exefile.exe` processes, Lutris game configs (`~/.local/share/lutris/games/`), `~/Games/eve-frontier`, and `~/.wine`, and invokes `ghostprotocol.exe` using the matching Wine/GE-Proton binary from the running `wineserver` (avoiding Wine protocol version mismatches). Set `WINEPREFIX`, `REAPERS_HELPER_WINE`, or `GHOSTPROTOCOL_CLI` only if you need to override auto-detection.

### 2. Enable Ghost Protocol in the EVE Frontier Client

Reapers Helper reads ship and star-map telemetry exclusively through the local `ghostprotocol` CLI installed alongside EVE Frontier. That CLI only responds when external programs are enabled inside the game client:

1. Launch **EVE Frontier** and log in to your character.
2. Open the in-game **Settings** menu (press `Esc`).
3. Navigate to **Ghost Protocol**.
4. Enable **Allow External Programs**.

> [!NOTE]
> Reapers Helper automatically discovers `ghostprotocol` from the running EVE Frontier process (`exefile.exe`) when open, scans fixed Windows drives (`[C-Z]:\CCP\EVE Frontier\` and `[C-Z]:\Games\CCP\EVE Frontier\`), and lets you click **Browse…** in **Connection & Identity -> GhostProtocol CLI** to pick a custom executable path (persisted in `preferences.json` under your OS user config directory). You can still set `EVE_FRONTIER_SERVER` (`stillness` by default, or `liminality`) or `GHOSTPROTOCOL_CLI` to override discovery.

### 3. Sign In & Pair

1. Launch **Reapers Helper**.
2. Click **Log In** in the top bar to authenticate in your browser with [Reapers Arsenal](https://arsenal.reapers.win) via OAuth 2.1 + PKCE (you can inspect and narrow the requested scopes on the consent screen).
3. With EVE Frontier running and logged into a character, select your local character under **Connection & Identity -> GhostProtocol (observe)**.
4. Click **Pair (observe)**, then approve the read-only (`observe`) pairing prompt inside the EVE Frontier client.
5. Once paired, **Background Sync** automatically syncs discovered star-map systems, surveys, stargate connections, and supported kill reports while the client is open. Closing the window minimizes Reapers Helper to the system tray; use the tray icon menu or the top-bar **Quit** button to exit completely.

## Security & Transparency

- **Zero hidden telemetry**: Reapers Helper talks only to your local `ghostprotocol` CLI, the configured Reapers Arsenal origin, and (at most once every 4 hours in eligible release builds, unless `REAPERS_HELPER_AUTO_UPDATE=false`) GitHub Releases (`api.github.com` / `github.com` / `*.githubusercontent.com`) to check for and verify application updates.
- **OS Keychain only**: Refresh and access tokens are never written to plaintext files or logs.
- **Separate pause, logout, and withdrawal controls**: **Pause Sync** stops background gameplay uploads (survives restart); **Pause Status** sends a paused status and stops live presence/proximity (survives restart) without withdrawing consent or erasing stored records. Clicking **Log Out** clears the local session, deletes the OS keychain token, and sends RFC 7009 token revocation to `/api/oauth/revoke` (reporting each outcome separately); it does not remove past submissions, any stored presence row, or local logs/preferences. See [docs/PRIVACY.md](docs/PRIVACY.md) and the [Reapers Arsenal Privacy Notice](https://arsenal.reapers.win/privacy).
- **Exact OAuth scopes requested at sign-in**: `account:read map:read map:write killboard:write fittings:write intel:write industry:write` (you can inspect and narrow scopes on the Reapers Arsenal consent screen). Unused read scopes (`killboard:read`, `intel:read`, `fittings:read`) are not requested.
- **Optional telemetry scopes**: `telemetry:write` and `proximity:read` are requested only when you enable presence/location reporting (a second consent screen). Granted scopes are not consent: presence is reported only while both scopes are granted *and* explicit consent is recorded server-side. Redacted error reports need only `telemetry:write` and your per-report approval. `internal/oauth` tests keep this list in sync with the code.

## Environment Variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `REAPERS_ARSENAL_ORIGIN` | `https://arsenal.reapers.win` | Reapers Arsenal origin (`https://` required; `http://` allowed only for loopback dev hosts). |
| `GHOSTPROTOCOL_CLI` | Auto-detected | Explicit path override to `ghostprotocol.exe` / `ghostprotocol` (takes precedence over `preferences.json` and auto-detection). |
| `WINEPREFIX` | Auto-detected (Linux) | Wine/Lutris/Proton prefix containing EVE Frontier (`drive_c/CCP/EVE Frontier/...`). |
| `REAPERS_HELPER_WINE` | Auto-detected (Linux) | Explicit Wine/Proton `wine` binary to invoke `ghostprotocol.exe` (overrides live `wineserver`/GE-Proton detection). |
| `EVE_FRONTIER_SERVER` | `stillness` | EVE Frontier server directory (`stillness` or `liminality`). |
| `REAPERS_HELPER_POLL_SECONDS` | `45` | Background sync cadence in seconds when the game client is open (minimum `15`). |
| `REAPERS_HELPER_CLIENT_CHECK_SECONDS` | `15` | Cadence in seconds for checking whether `exefile.exe` is running (minimum `5`). |
| `REAPERS_HELPER_AUTO_UPDATE` | `true` | Enable/disable automatic GitHub Releases self-updates (`true`/`false`, `1`/`0`). |
| `REAPERS_HELPER_UPDATE_INTERVAL_SECONDS` | `14400` | Cadence in seconds between GitHub Releases update checks (enforced minimum `14400` / 4 hours). |
| `REAPERS_HELPER_UPDATE_REPO` | `frontier-reapers/reapers-helper` | GitHub `owner/repo` checked for official releases. |
| `REAPERS_HELPER_MINIMIZE_TO_TRAY` | `true` | Hide the window to the system tray on close instead of exiting (`true`/`false`, `1`/`0`). |

## Building from Source

### Prerequisites

- **Go 1.27.5+**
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

## Deferred Features

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#deferred-features) for capabilities intentionally deferred until upstream GhostProtocol schemas or write-scope testing are available (e.g. pushing fittings into the EVE Frontier client, unmapped live fitting cell geometry, and undocumented kill-report fields).

## Community & Policies

- [Contributing Guide](CONTRIBUTING.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)
- [Accessibility Statement](ACCESSIBILITY.md)
- [Security Policy](SECURITY.md) · [Privacy Notice](docs/PRIVACY.md) · [Threat model](docs/THREAT_MODEL.md) · [Release, signing and recovery](docs/RELEASE.md) · [CBOM](docs/cbom.cdx.json)

## License

[MIT](LICENSE)
