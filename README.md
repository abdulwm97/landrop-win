# LanDrop

A lightweight, production-grade, two-way **Windows ↔ iPhone LAN** file, link, and clipboard transfer utility. Designed to work over an Ethernet-connected Windows PC and Wi-Fi-connected iPhone with **zero extra hardware**, **zero cloud servers**, and **zero background iOS apps** required.

LanDrop compiles to a single standalone Windows `.exe` with zero runtime dependencies and runs silently in your system tray.

---

## Features & Architecture

- **iPhone → PC:** Pinned iOS Share Sheet Shortcut (`POST /api/upload`) streams files/videos directly to disk in `Downloads` (safe filename sanitization + collision auto-incrementing) or copies plain text/URLs straight to the Windows clipboard with a native toast notification.
- **PC → iPhone:** Right-click any file in Explorer → **Send to iPhone (LanDrop)** (*Shift+Right-click* on Windows 11), **Send to → LanDrop (iPhone)**, or run `landrop.exe --send "path"`. Files are staged by reference (zero copying of huge files) with 24-hour expiring IDs and served to:
  - A dark-mode, mobile-first **Web Inbox** (`GET /inbox`) with PWA Home Screen support and **live auto-refreshing PC clipboard** (every 2 seconds, no manual pushing required).
  - A companion **Receive from PC** iOS Shortcut (`GET /api/outbound` + `GET /api/download/{id}`).
  - Optional **`ntfy`** push notifications with a one-tap download URL.
- **Bidirectional Clipboard Sync:** `GET /api/clipboard` and `POST /api/clipboard`, plus one-tap copy in the Mobile Inbox (with reliable iOS Safari HTTP fallback).
- **Zero Hardcoded Details:** All IPs, ports, tokens, and paths are generated and stored automatically in `%APPDATA%\LanDrop\config.json` (or next to `landrop.exe` in portable mode).
- **Dynamic LAN IP Detection:** Automatically selects your primary physical IPv4 interface while skipping loopback, link-local (`169.254.x.x`), WSL, Docker, Hyper-V, VMware, and VPN/tunnel adapters.
- **Single-Instance IPC:** Invoking `landrop.exe --send` while LanDrop is already running forwards the files to the active instance over localhost (`127.0.0.1`).

---

## Quick Start (Golden Path)

1. Download `landrop-windows-amd64.exe` (or `landrop-windows-arm64.exe` for Windows on ARM) from GitHub Releases, or build it from source, and double-click it.
   - LanDrop automatically enables **Right-click → Send to iPhone (LanDrop)** (reversible anytime on `/setup` or tray), asks once via a standard Windows Yes/No + Administrator prompt to allow TCP port `8787` on **Private** networks (and optionally switch a trusted **Public** home network to **Private**), and opens `http://127.0.0.1:8787/setup`.
   - Give your PC a friendly **PC Name** (optional — defaults to your Windows hostname; super helpful if you use multiple PCs).
2. **Pair once:** Scan the QR code on `/setup` with your iPhone Camera to open the **Mobile Inbox**. Inside that page, tap **Setup on This iPhone** at the bottom to copy your `ntfy` topic and Shortcut URL in 1 tap (no typing!).
3. **Set up your two Golden Paths right on `/setup`:**
   - **PC → iPhone (`ntfy`):** Click **Generate Topic** → open free **ntfy** on iPhone → `+` → Paste → **Subscribe** → click **Send Test Notification**. From then on, right-clicking any file on Windows sends a Lock Screen banner straight to your iPhone.
   - **iPhone → PC (`Send to <PC>` Share Sheet Shortcut):** Paste the single ready-to-use Upload URL (`?token=...` — no Headers needed!), switch `GET → POST`, tap blue `JSON → Form`, and add `File` field `file` = `Repeat Item`.

All power-user options (`Authorization: Bearer` headers, raw API endpoints, optional *Receive from PC* and *Copy to PC* Shortcuts, and router DHCP tips) stay tucked inside the collapsed **Advanced** section on `/setup`.

### System Tray Menu

- Status & live LAN URL (e.g., `LanDrop — http://192.168.1.42:8787`)
- **Pair iPhone (QR Code / Setup Page)**
- **Open Received Folder**
- **Send File(s) to iPhone...**
- **Push Clipboard to iPhone**
- **Install / Remove Explorer Right-Click ("Send to iPhone")**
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

You don't need Shortcuts to use LanDrop — scanning the QR code for the **Mobile Inbox** already gives you full two-way file and live clipboard transfer. For power users who want Share Sheet integration, your exact LAN URL and copyable `Authorization` header are inside the collapsed **Advanced** section on `/setup`.

### Shortcut 1: Send to PC (Files, Photos & Videos)

1. Open the **Shortcuts** app on iPhone and tap **+** (top right).
2. Tap the title at the top (**New Shortcut ▾**) → **Rename** → name it **Send to PC**.
3. Tap the info (**i**) icon at the bottom → turn on **Show in Share Sheet** → tap **Done**. (This adds *Receive Any input from Share Sheet* at the top.)
4. Search for and add **Repeat with Each**. **Important:** Tap the blue **Items** slot in *Repeat with each item in Items* → select **Shortcut Input** (it does not always link automatically).
5. Search for and add **Get Contents of URL**. *If it appears below **End Repeat**, drag it between **Repeat with Each** and **End Repeat**.*
6. Configure **Get Contents of URL**:
   - If **Repeat Item** was auto-filled into the URL slot, tap **Repeat Item** → **Clear** (or delete it), then paste `http://<PC-LAN-IP>:8787/api/upload`
   - Tap the **`(∨)`** chevron next to the URL to expand options
   - Tap **Method** (currently `GET`) → select **`POST`** (*Request Body appears after switching to `POST`*)
   - **Headers:** Tap **+ Add new header** → Key: `Authorization`, Text: `Bearer <your-token>`
   - **Request Body:** Tap the blue **`JSON`** label on the right → select **`Form`**
   - **Add new field** → choose **File** (not Text) → Key: `file` → tap **File** value → choose **Repeat Item**
7. Tap **Done**. Share any photo, video, or file from Photos/Files → **Send to PC**.

> **Multiple PCs? Use one shortcut:** Add a **Dictionary** (one *Text* row per PC: Key = PC name, Text = its Upload URL `?token=...`) + **Choose from List** right above **Repeat with Each**, then set the URL in **Get Contents of URL** to **Chosen Item**. iOS shows an AirDrop-style picker for all your PCs (and to add a 3rd PC later, just add one Dictionary row).

### Shortcut 2: Receive from PC (PC → iPhone)

1. Open **Shortcuts** → tap **+** → rename to **Receive from PC**.
2. Add **Get Contents of URL**:
   - **URL:** `http://<PC-LAN-IP>:8787/api/outbound`
   - Tap the **`(∨)`** chevron → leave **Method** as `GET`
   - **Headers:** Tap **+ Add new header** → Key: `Authorization`, Text: `Bearer <your-token>`
3. Add **Get Dictionary Value** → set **Key** to `items` (leaves *in* linked to **Contents of URL**).
4. Add **Get Item from List** → leave as **First Item** (from **Dictionary Value**).
5. Add **Get Dictionary Value** → set **Key** to `download_url`, tap **in** → choose **Item from List** (from step 4).
6. Add a second **Get Contents of URL**:
   - Tap **URL** → if something was auto-filled, clear it first, then choose **Dictionary Value** (the `download_url` from step 5)
   - Tap the **`(∨)`** chevron → **Headers** → **+ Add new header** → Key: `Authorization`, Text: `Bearer <your-token>`
7. Add **Save File** (auto-links to **Contents of URL** from step 6). Optional: tap the **`(∨)`** chevron on **Save File** to turn off *Ask Where to Save* so it saves straight to **Files → Downloads**.
8. Tap **Done**. *(If no file is queued on your PC, running it shows a "No URL specified" message.)*

### Shortcut 3: Copy to PC (Links & Text)

1. Open **Shortcuts** → tap **+** → rename to **Copy to PC**.
2. Tap the info (**i**) icon → turn on **Show in Share Sheet** → tap **Done**. Optionally restrict *Receive* to **URLs** and **Text**.
3. Add **Get Contents of URL**:
   - If **Shortcut Input** was auto-filled into the URL slot, tap it → **Clear** (or delete it), then paste `http://<PC-LAN-IP>:8787/api/clipboard`
   - Tap the **`(∨)`** chevron → tap **Method** (currently `GET`) → select **`POST`** (*Request Body appears after switching to `POST`*)
   - **Headers:** Tap **+ Add new header** → `Authorization` = `Bearer <your-token>`, and tap **+ Add new header** again → `Content-Type` = `text/plain`
   - **Request Body:** `File` → tap **Choose Variable** → select **Shortcut Input**
4. Tap **Done**. Sharing any link or selected text → **Copy to PC** copies it straight to your Windows clipboard.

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
  "receive_dir": "C:\\Users\\You\\Downloads",
  "expiry_hours": 24,
  "ntfy_topic": "",
  "ntfy_server": "https://ntfy.sh",
  "ntfy_token": "",
  "first_run_completed": true
}
```

- **`ntfy_topic`** *(optional)*: Can be configured with one click directly on `/setup` (auto-generates a random topic name and includes a **Send Test Notification** button — no manual editing needed). When set, queuing a file sends a free push notification via `ntfy_server` (works even with Safari and the `ntfy` app closed) containing a direct one-tap download link (`http://<PC-LAN-IP>:8787/api/download/<id>?token=<token>`).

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
