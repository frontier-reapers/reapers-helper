# Reapers Helper Privacy Notice

Reapers Helper is a lightweight desktop companion that connects EVE Frontier's local **GhostProtocol** CLI to **[Reapers Arsenal](https://arsenal.reapers.win)** (`https://arsenal.reapers.win`, or your configured `REAPERS_ARSENAL_ORIGIN`).

This notice summarizes what data Reapers Helper reads, stores locally, and sends off-device. For server-side details, legal basis, and rights, see the live [Reapers Arsenal Privacy Notice](https://arsenal.reapers.win/privacy).

## 1. Local data on your device

| Data | Where it lives | Retention & how to remove |
| --- | --- | --- |
| OAuth access & refresh tokens | Host OS keychain (Windows Credential Manager, macOS Keychain, Linux Secret Service). Never written to plaintext files or logs. | Removed when you click **Log Out** (unless the OS keychain reports an error, which is shown in the UI). |
| Settings & preferences (`preferences.json`) | `<user config dir>/reapers-helper/preferences.json` | Stores GhostProtocol CLI path, intervals, minimize-to-tray, window geometry, `Pause Sync`, `Pause Status` (timed or indefinite), and reminder/upgrade dismissals. Edit via **Settings** or remove the file after quitting. |
| Diagnostic logs (`reapers-helper.log` and rotated files) | `<user config dir>/reapers-helper/` (or `REAPERS_HELPER_LOG_FILE`) | Rotates at 00:00 UTC and at 2 MiB (at most one size backup per day). Keeps the current UTC day and the previous 6 UTC days (7 UTC days total). Click **Logs -> Open Folder** to inspect or manually delete files. |

Local logs are **never uploaded automatically**. They may contain character names and local file paths for troubleshooting. In the **Logs** dialog, use **Copy Redacted** (the default button) to scrub names, OS user paths, emails, wallet addresses, tokens, and IP addresses to `## REDACTED ##` before sharing; use the **Redacted** preview toggle to inspect before copying. **Copy Raw (Unredacted)** is labeled separately.

## 2. What leaves your device

### GhostProtocol (local only)

Reapers Helper pairs strictly read-only (`--scopes observe`) with the local EVE Frontier client. It never sends commands to pilot ships, touch cargo, or sign wallet transactions.

### Reapers Arsenal Member API (authenticated, HTTPS)

Each outbound feature has its own permissions and control:

| Feature | Data sent | Required OAuth scopes | Control / persistence |
| --- | --- | --- | --- |
| **Background Sync** | Discovered star-map systems, system surveys, stargate connections, supported kill reports, public industry catalog definitions, and mining yield gamelog lines (which may include your current solar system name when available). | `map:read`, `map:write`, `killboard:write`, `industry:write` (checked per action) | **Pause Sync** stops background gameplay uploads and **survives restart**. |
| **Manual Ship Fit submission** | Active ship sections, modules, links, and `show_info` attributes. | `fittings:write` | Sent only when you click **Submit Current Fit**. |
| **Manual Intel SITREP** | Fact text, optional subject/assembly/evidence, observed time, and current solar system record ID when available. | `intel:write` | Sent only when you click **Submit SITREP**. |
| **Live Presence & Proximity (opt-in)** | `online` / `offline` / `paused` status, current EVE Frontier solar system ID & name (never GPS or real-world location), optional `pausedUntil`, and Helper version. | **Both** `telemetry:write` and `proximity:read`, plus explicit server-recorded consent | **Pause Status** sends a `paused` status, stops live presence/proximity, and **survives restart** (auto-resumes when timed; stays paused until **Resume Status** when indefinite). |
| **Redacted Diagnostic Error Reports** | Error category, code, summary/detail scrubbed to `## REDACTED ##`, Helper version, and OS platform (up to 24/hour). | `telemetry:write` only (does **not** require `proximity:read` or presence consent) | Never auto-uploaded; requires clicking **Send** per report after inspecting **What will be sent**. |

> Closing the window minimizes Reapers Helper to the system tray by default (configurable in **Settings**). Background loops keep running while minimized; use **Quit** in the top bar or the tray menu to exit completely.

### GitHub Releases (update checks)

Eligible release builds automatically check `api.github.com` for the latest release of `frontier-reapers/reapers-helper` at most once every 4 hours (persisted across restarts, conditional `ETag`). The HTTP request includes the Helper version in the `User-Agent` header (`reapers-helper/<version>`).

- Click the version pill in the top bar to check immediately (debounced 5 seconds).
- Set `REAPERS_HELPER_AUTO_UPDATE=false` to disable automatic checks.
- Local `"dev"` builds skip automatic checks.
- Downloading, Ed25519 signature + SHA-256 verification, executable replacement, and restart occur **only** after you click **Accept & Update** (or **Update Now** in Microsoft Store installs).

## 3. Reapers Arsenal server-side handling

Confirmed against the Reapers Arsenal server implementation and published privacy notice (`https://arsenal.reapers.win/privacy`):

- **Presence visibility vs stored record:** Arsenal stores **one current-state row per character** (`character_telemetry_presence`), not a location history. After **12 minutes** without a heartbeat, you *appear* offline. Clicking **Pause Status** hides live status in Admin APIs and proximity responses, while the server **retains the last stored solar system** in that single row until overwritten, deleted with your account, or removed on request.
- **Diagnostic error reports:** Accessible only to SuperAdmin and specifically delegated triage tools. No dedicated reporter identity fields are stored, though redaction is not guaranteed anonymity. Addressed reports expire after **30 days** and open reports after **90 days** from last occurrence (logical access stops at expiry). An hourly bounded cleanup job purges expired rows, targeted within **72 hours** under normal load.
- **Hosting & backups:** Cloudflare hosts Reapers Arsenal, D1, and R2 and manages provider recovery copies. Immediate deletion from provider backups cannot be guaranteed.

## 4. Pause vs Log Out vs Consent Withdrawal & Deletion

| Action | What it does | What it does **not** do |
| --- | --- | --- |
| **Pause Sync** | Stops background map/killmail/industry/mining uploads (survives restart). | Does not pause live presence/proximity, revoke OAuth grants, or delete stored data. |
| **Pause Status** | Sends `paused`, stops live presence/proximity (timed or indefinite; survives restart). | Does not pause Background Sync, withdraw consent, or erase your last stored presence row. |
| **Log Out** | Clears the local session, deletes the OS keychain token, and sends RFC 7009 revocation for the refresh token (each outcome is reported separately in the UI). | Does not delete past gameplay submissions, any stored presence row, local logs, or `preferences.json`. |
| **Revoke OAuth Grant** | Stop future submissions from this Helper installation via [Connected Apps](https://arsenal.reapers.win/account/connections). | Does not erase already-submitted data or the stored presence row. |
| **Withdraw Consent / Delete Data** | Delete your account in Reapers Arsenal or contact the operator (`scetrov`) by **private Discord DM** to remove your stored presence row, reset consent, or request data erasure. | Cannot alter public blockchain history or guarantee immediate removal from provider recovery backups. |

## 5. Contact

For privacy questions, access, or deletion requests, send a **private Discord DM to `scetrov`** (do not post personal data, tokens, or real logs in public GitHub issues or Discord channels).

For security vulnerabilities, follow [SECURITY.md](../SECURITY.md).
