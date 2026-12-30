# Security Policy

## Threat Model

LanDrop is designed strictly for **trusted local area networks (LANs)** — such as a home Ethernet/Wi-Fi router — between your own Windows PC and iPhone. It is **not** intended to be exposed directly to the public internet or untrusted public Wi-Fi networks.

### Built-in Protections

- **Bearer Token Authentication:** Every API endpoint (`/api/*`), download route, Web App Manifest, and Mobile Inbox (`/inbox`) requires a cryptographically random 32-byte (64-hex-character) token generated via `crypto/rand` on first run.
- **Constant-Time Verification:** Tokens are SHA-256 hashed and compared using `crypto/subtle.ConstantTimeCompare` to eliminate timing side-channels regardless of supplied token length.
- **Localhost-Only Pairing & IPC:**
  - `GET /setup` (which displays your token and QR code) and `/api/internal/*` strictly verify that **both** the TCP peer IP (`RemoteAddr`) is loopback (`127.0.0.1` or `::1`) **and** the HTTP `Host` header resolves to a loopback hostname (`127.0.0.1`, `localhost`, or `::1`), blocking DNS rebinding attacks.
  - Forwarded headers (`X-Forwarded-For`) are never trusted for access control.
  - `POST /api/internal/queue` (used for single-instance `--send` IPC) additionally requires `Authorization: Bearer <token>` so untrusted browser pages cannot queue local file paths via localhost CSRF.
  - Mutating `/setup` control endpoints (`/api/internal/firewall`, `/api/internal/send-to`, `/api/internal/autostart`, `/api/internal/open-network-settings`, `/api/internal/open-receive-dir`) require the custom `X-LanDrop-Setup: 1` header and validate any present `Origin` header against loopback hosts.
- **Scoped Windows Firewall Rule:** `setup-firewall.ps1` creates an inbound TCP rule restricted exclusively to `-Profile Private` — never `Public` or `Any`.
- **Path Traversal & Filename Hardening:**
  - Inbound uploads are streamed directly to disk (`MultipartReader`, no large in-memory buffering).
  - Filenames strip directory components, traversal segments (`..`), control characters, and invalid Windows characters, and neutralize reserved device names (`CON`, `PRN`, `AUX`, `NUL`, `COM0`–`COM9`, `LPT0`–`LPT9`).
  - Outbound files are referenced solely by opaque 16-byte random hex IDs; local filesystem paths are never exposed over the API.
- **Safe Serving:** Outbound downloads set `Content-Disposition: attachment` and `X-Content-Type-Options: nosniff` so uploaded/downloaded HTML or scripts cannot execute in the browser origin.

### Important Limitations

- **Plain HTTP on LAN:** Traffic between iPhone and PC uses unencrypted HTTP over your local network so zero TLS certificates or MDM profiles are required on iOS. Do **not** port-forward LanDrop on your router or run it on untrusted public Wi-Fi.
- **Token Protection:** Do not commit `config.json`, share `/setup` screenshots, or post `?token=` URLs publicly. To rotate your token, delete `"token"` from `config.json` (or remove `config.json`) and restart LanDrop.
- **Optional `ntfy` Push:** If you configure `ntfy_topic` on a public server (`https://ntfy.sh`), choose a long, unguessable random topic name (or self-host `ntfy` with `ntfy_token`).

## Reporting a Vulnerability

If you discover a security vulnerability in LanDrop, please **do not** open a public issue with exploit details.

Instead, report it privately via GitHub Security Advisories (**Security → Report a vulnerability** on the repository) or directly to the repository maintainer. Please include:

- Steps to reproduce
- Affected version / commit
- Potential impact

You can expect an initial acknowledgment promptly and a coordinated fix/disclosure once verified.
