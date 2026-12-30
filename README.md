# LanDrop

A lightweight, production-grade, two-way **Windows ↔ iPhone LAN** file, link, and clipboard transfer utility. Designed to work over an Ethernet-connected Windows PC and Wi-Fi-connected iPhone with **zero extra hardware**, **zero cloud servers**, and **zero background iOS apps** required.

LanDrop compiles to a single standalone Windows `.exe` with zero runtime dependencies and runs silently in your system tray.

---

## Features & Architecture

- **iPhone → PC:** Pinned iOS Share Sheet Shortcut (`POST /api/upload`) streams files/videos directly to disk in `Downloads\LanDrop` (safe filename sanitization + collision auto-incrementing) or copies plain text/URLs straight to the Windows clipboard with a native toast notification.
- **PC → iPhone:** Right-click any file(s) in Explorer → **Send to → LanDrop (iPhone)** (or run `landrop.exe --send "path"`). Files are staged by reference (zero copying of huge files) with 24-hour expiring IDs and served to:
  - A dark-mode, mobile-first **Web Inbox** (`GET /inbox`) with PWA Home Screen support.
  - A companion **Receive from PC** iOS Shortcut (`GET /api/outbound` + `GET /api/download/{id}`).
  - Optional **`ntfy`** push notifications with a one-tap download URL.
- **Bidirectional Clipboard Sync:** `GET /api/clipboard` and `POST /api/clipboard`, plus one-tap copy in the Mobile Inbox (with reliable iOS Safari HTTP fallback).
- **Zero Hardcoded Details:** All IPs, ports, tokens, and paths are generated and stored automatically in `%APPDATA%\LanDrop\config.json` (or next to `landrop.exe` in portable mode).
- **Dynamic LAN IP Detection:** Automatically selects your primary physical IPv4 interface while skipping loopback, link-local (`169.254.x.x`), WSL, Docker, Hyper-V, VMware, and VPN/tunnel adapters.
- **Single-Instance IPC:** Invoking `landrop.exe --send` while LanDrop is already running forwards the files to the active instance over localhost (`127.0.0.1`).

---

## Quick Start (2 Steps)

1. Download `landrop-windows-amd64.exe` (or `landrop-windows-arm64.exe` for Windows on ARM) from GitHub Releases, or build it from source, and double-click it.
   - On first launch, LanDrop checks Windows Firewall and pops a single **Yes/No** confirmation followed by a Windows Administrator prompt to allow TCP port `8787` on **Private** networks (and, if your trusted home network is currently set to **Public**, switches it to **Private** in the same prompt).
   - It then runs silently in the system tray and opens `http://127.0.0.1:8787/setup` already showing **Firewall Ready**.
2. Scan the QR code with your iPhone Camera to open the **Mobile Inbox** in Safari. Optionally tap **Share → Add to Home Screen** to pin it like an app — no App Store download required.

*(If you clicked **No** on the first popup, you can still run the same single-prompt setup anytime from Step 1 on `/setup` or from the tray menu.)*

Right below the QR code, you can toggle **Explorer "Send to"** and **Start at Login** with one click. Everything else (iOS Shortcuts, auth token, raw API endpoints, and `ntfy` push notifications) is optional and tucked under **Advanced**.

### System Tray Menu

- Status & live LAN URL (e.g., `LanDrop — http://192.168.1.42:8787`)
- **Pair iPhone (QR Code / Setup Page)**
- **Open Received Folder**
- **Send File(s) to iPhone...**
- **Push Clipboard to iPhone**
- **Install / Remove Explorer "Send To" Shortcut**
- **Start at Login**
- **Configure Windows Firewall (Private)...**
- **Quit**

---

## Optional CLI Firewall Scripts (`Private` Profile Only)

The easiest way to configure Windows Firewall is the **Allow on Private Network** button on `/setup`. If you prefer running scripts manually from PowerShell (for example, in automated setups), run:

```powershell
powershell -ExecutionPolicy Bypass -File .\setup-firewall.ps1
```

- Reads the configured port from `%APPDATA%\LanDrop\config.json` (or portable `config.json` next to the script), defaulting to `8787`.
- Removes any stale `LanDrop` rules first.
- Creates an inbound TCP rule strictly scoped to **`-Profile Private`** (Public and Domain networks stay blocked).

> **Tip:** Verify your Windows Ethernet/Wi-Fi network is set to **Private** in **Settings → Network & internet → Properties**.

To remove the firewall rule at any time:

```powershell
powershell -ExecutionPolicy Bypass -File .\remove-firewall.ps1
```

---

## Optional: iOS Shortcuts Setup

You don't need Shortcuts to use LanDrop — scanning the QR code for the **Mobile Inbox** already gives you full two-way file and clipboard transfer. For power users who want Share Sheet integration, your exact LAN URL and auth token are inside the collapsed **Advanced** section on `/setup`.

### Shortcut 1: Send to PC (iPhone → PC)

1. Open the **Shortcuts** app on iPhone and tap **+**.
2. Rename the shortcut to **Send to PC**.
3. Tap the info (**i**) icon → enable **Show in Share Sheet**.
4. Tap **Receive** → select **Any** (or Images, Media, Files, URLs, Text).
5. Add **Get Contents of URL**:
   - **URL:** `http://<PC-LAN-IP>:8787/api/upload`
   - **Method:** `POST`
   - **Headers:** Add `Authorization` with value `Bearer <your-token>`
   - **Request Body:** `Form`
   - Add a **File** field named `file` and set its value to **Shortcut Input**
6. *(Optional text/URL clipboard handling)*: Add an **If** action checking whether Shortcut Input is a URL or Text. Inside that branch, use **Get Contents of URL** with **Method:** `POST`, **Headers:** `Authorization: Bearer <your-token>` and `Content-Type: text/plain`, **Request Body:** `File` set to **Shortcut Input**. LanDrop copies it directly to your Windows clipboard and shows a clickable toast notification.

### Shortcut 2: Receive from PC (PC → iPhone)

1. Open the **Shortcuts** app and create a new Shortcut named **Receive from PC**.
2. Add **Get Contents of URL**:
   - **URL:** `http://<PC-LAN-IP>:8787/api/outbound`
   - **Method:** `GET`
   - **Headers:** `Authorization` = `Bearer <your-token>`
3. Add **Get Dictionary Value** → key: `items`.
4. Add **Get Item from List** → **First Item**.
5. Add **Get Dictionary Value** → key: `download_url`.
6. Add **Get Contents of URL**:
   - **URL:** **Dictionary Value** (from step 5)
   - **Method:** `GET`
   - **Headers:** `Authorization` = `Bearer <your-token>`
7. Add **Save File** (or **Quick Look**) to save or preview the file immediately.

---

## Optional: Keep Your PC's LAN IP Stable (DHCP Reservation)

If your PC's IP changes after a router reboot, your iOS Shortcuts would need their URL updated. To avoid that, log into your router's admin page and assign a **DHCP Reservation** (static lease) to your Windows PC's MAC address so it always keeps the same LAN IP.

---

## Configuration & Portable Mode

By default, configuration is stored at:

```text
%APPDATA%\LanDrop\config.json
```

To run in **portable mode**, place an empty `portable.txt` (or your `config.json`) in the same folder as `landrop.exe`.

Example `config.json` fields:

```json
{
  "port": 8787,
  "token": "<auto-generated-64-char-hex>",
  "receive_dir": "C:\\Users\\You\\Downloads\\LanDrop",
  "expiry_hours": 24,
  "ntfy_topic": "",
  "ntfy_server": "https://ntfy.sh",
  "ntfy_token": "",
  "first_run_completed": true
}
```

- **`ntfy_topic`** *(optional)*: When set, queuing a file sends a push notification via `ntfy_server` containing a direct one-tap download link (`http://<PC-LAN-IP>:8787/api/download/<id>?token=<token>`). Use a long, random topic name if using the public `https://ntfy.sh` server.

---

## Verification & SmartScreen

LanDrop release binaries are **unsigned** and built directly from this public source code via GitHub Actions (`.github/workflows/release.yml`). Because unsigned open-source executables are not EV-code-signed, Windows SmartScreen may show a *"Windows protected your PC"* prompt on first launch.

Always verify the downloaded executable's SHA-256 checksum against `SHA256SUMS.txt` from the same GitHub Release:

```powershell
Get-FileHash .\landrop-windows-amd64.exe -Algorithm SHA256
Get-Content .\SHA256SUMS.txt
```

Confirm the printed hash matches the entry for `landrop-windows-amd64.exe` (or `landrop-windows-arm64.exe`) exactly.

---

## Building from Source

Requires Go 1.27.x (no C compiler / CGO required):

```powershell
$env:CGO_ENABLED = "0"
go mod tidy
go vet ./...
go test ./...
go build -trimpath -ldflags="-s -w -H=windowsgui" -o landrop.exe ./cmd/landrop
```

---

## License

MIT — see [LICENSE](LICENSE).
