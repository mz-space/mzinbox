<div align="center">

# MZInbox

**Self-hosted disposable email inbox — one static Go binary, SQLite storage, ~10 MB container image.**

Receive mail for **any address** on your domains via direct SMTP or Cloudflare Email Routing (no port 25 required), grab extracted OTP codes and confirmation links in one tap, read connected Gmail / Outlook / IMAP / MZPanel mailboxes privately, and automate E2E tests with a clean JSON API.

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Container Image](https://img.shields.io/badge/GHCR-ghcr.io%2Fmz--space%2Fmzinbox-2ea44f?logo=docker&logoColor=white)](https://github.com/mz-space/mzinbox/pkgs/container/mzinbox)
[![Deploy on MZPanel](https://img.shields.io/badge/Deploy_on-MZPanel-0b1f4a?labelColor=ffc20e)](https://app.mzpanel.com/marketplace?app=mzinbox)

<br />

<img src="docs/screenshots/inbox.png" alt="MZInbox Web UI — disposable inbox with one-tap OTP codes and confirmation links" width="100%" />

</div>

---

## Highlights

- **Receive-only & auto-expiring** — no outbound mail by default; messages delete themselves after your configured TTL.
- **Two ingest modes** — direct catch-all **SMTP** (`:2525`) or **Cloudflare Email Routing** via an auto-deployed Email Worker over HTTPS (works on any VPS even when port 25 is blocked or used by another mail server).
- **One-tap codes & links** — verification codes (`code`) and confirmation links (`link`) are extracted automatically and surfaced as copy/open chips right in the inbox list and JSON API.
- **Sandboxed HTML reader** — renders HTML email inside a script-less sandbox with safe attachment previews and `.eml` downloads.
- **Connected private mailboxes** — signed-in users can connect their own **Gmail**, **Outlook / Microsoft 365** (OAuth2), **IMAP**, or **MZPanel** mailboxes (single or bulk import) and read them privately via IMAP `BODY.PEEK[]`.
- **Developer-friendly JSON API** — zero-SDK HTTP API with anonymous, account, and API-key rate-limit tiers for CI and end-to-end tests.
- **Built-in Admin & Encrypted Backups** — live stats, domain & Cloudflare token pool management, sender allow/block lists, and scheduled `age`-encrypted backups to Cloudflare R2, Backblaze B2, AWS S3, or MinIO.
- **8 languages + Light & Dark themes** — English, Vietnamese, French, German, Spanish, Japanese, Korean, and Chinese.
- **Tiny footprint** — single static Go binary on distroless non-root image, SQLite storage, zero external database needed.

<details>
<summary><b>Screenshot: Sandboxed message reader</b></summary>
<br />
<img src="docs/screenshots/reader.png" alt="MZInbox message reader showing sandboxed HTML email and verification code chip" width="100%" />
</details>

---

## Quick Start

### Option 1: 1-Click Deploy on MZPanel (Recommended)

Deploy MZInbox with automatic HTTPS, persistent storage, and **1-click updates** directly from the [MZPanel Marketplace](https://app.mzpanel.com/marketplace?app=mzinbox):

1. Open **Marketplace → MZInbox** on [MZPanel](https://mzpanel.com) (`https://app.mzpanel.com/marketplace?app=mzinbox`).
2. Pick your server and domain — MZPanel pre-fills the public URL and generates a strong admin password automatically.
3. Click **Deploy stack**, open `/admin`, and connect Cloudflare Email Routing (no port 25 needed) or add domains.

When a new release is pushed to `ghcr.io/mz-space/mzinbox:latest`, MZPanel detects it automatically and lets you update in one click while keeping your database and settings intact.

### Option 2: Docker Compose

```yaml
services:
  mzinbox:
    image: ghcr.io/mz-space/mzinbox:latest
    restart: unless-stopped
    environment:
      MZINBOX_DOMAINS: mail.example.com
      MZINBOX_PUBLIC_URL: https://inbox.example.com
      MZINBOX_TTL: 24h
      # Optional: set initial admin password (otherwise a one-time setup token is printed in logs)
      # MZINBOX_ADMIN_PASSWORD: change-me-strong-password
    ports:
      # Remove "25:2525" if you use Cloudflare Email Routing instead of direct SMTP
      - "25:2525"
      - "127.0.0.1:8080:8080"
    volumes:
      - mzinbox-data:/data

volumes:
  mzinbox-data:
```

Or run the included example:

```sh
docker compose -f docker-compose.example.yml up -d
```

### Option 3: Build from source

```sh
go build -o mzinbox ./cmd/mzinbox
MZINBOX_DOMAINS=mail.example.com MZINBOX_DB=./mzinbox.db ./mzinbox
```

---

## How it fits together

```text
Direct SMTP:
  sender ──SMTP:25──► MZInbox :2525 (catch-all, size/rate caps)
                           │ SQLite (/data), expiry every minute
  browser ──HTTPS──► reverse proxy ──► MZInbox :8080 (UI + /api)

Cloudflare Email Routing (no port 25 needed):
  sender ──MX──► Cloudflare Email Worker ──HTTPS POST /api/ingest──► MZInbox :8080
```

For direct SMTP per domain, point DNS at your server:

| Record | Name | Value |
|---|---|---|
| `A` | `mail.example.com` | Your server IP (DNS only / not proxied) |
| `MX` | `mail.example.com` | `mail.example.com`, priority `10` |

Addresses then work immediately as `anything@mail.example.com`.

> **Tip:** If you use direct SMTP, port 25 must be free on the host (no Postfix/Exim). If your server already runs a mail server or your cloud provider blocks port 25, use **Cloudflare Email Routing** in `/admin` instead.

---

## Documentation

- [Architecture & Project Layout](docs/architecture.md)
- [User Accounts & Isolation](docs/users.md)
- [Internationalization (i18n)](docs/i18n.md)

---

## Settings (environment)

| Variable | Default | Meaning |
|---|---|---|
| `MZINBOX_DOMAINS` | — (required on first start) | Comma-separated domains to accept mail for |
| `MZINBOX_TTL` | `24h` | How long messages live |
| `MZINBOX_BRAND` | `MZInbox` | Name shown in the UI |
| `MZINBOX_ADMIN_PASSWORD` | — | Initial admin password (omit to print a one-time setup token in logs) |
| `MZINBOX_PUBLIC_URL` | from request | Base URL used in QR codes and Cloudflare Worker ingest |
| `MZINBOX_PUBLIC_IP` | — | Server's non-proxied public IP(s) for direct-MX DNS hints (comma-separated) |
| `MZINBOX_MAX_SIZE_MB` | `10` | Largest accepted message |
| `MZINBOX_PER_INBOX` | `50` | Messages kept per address |
| `MZINBOX_NEW_PER_HOUR` | `30` | New addresses per client IP per hour |
| `MZINBOX_READS_PER_MIN` | `120` | API reads per client IP per minute |
| `MZINBOX_SMTP_PER_MIN` | `60` | Messages per sending IP per minute |
| `MZINBOX_TLS_CERT` / `MZINBOX_TLS_KEY` | — | PEM files to offer STARTTLS on SMTP |
| `MZINBOX_TRUST_PROXY` | `1` | Trust `X-Real-IP` / `X-Forwarded-For` for client IPs |
| `MZINBOX_SMTP_ADDR` / `MZINBOX_HTTP_ADDR` | `:2525` / `:8080` | Listen addresses |
| `MZINBOX_DB` | `/data/mzinbox.db` | SQLite database file |
| `MZINBOX_MS_CLIENT_ID` / `MZINBOX_MS_CLIENT_SECRET` | — | Azure App credentials for Outlook OAuth2 (`MZINBOX_MS_TENANT`, default `common`) |
| `MZINBOX_MZPANEL_POLL` | `60s` | Poll interval for MZPanel connected mailboxes |

> Environment variables only seed settings and domains on first start; subsequent changes are managed live from `/admin` and stored in SQLite.

---

## Connected mailboxes (private inboxes)

Besides the public disposable inbox, signed-in users can connect real accounts they own (`/account` → **Mailboxes**) and read them privately at `/private`. It is strictly read-only: messages are fetched with IMAP `BODY.PEEK[]` (never marked read, moved, or deleted) and nothing is ever sent.

- **Gmail:** email + app password (or OAuth refresh token via bulk import).
- **Outlook.com / Microsoft 365:** OAuth2 ("Sign in with Microsoft") or refresh-token connect. Register an Azure App with delegated Microsoft Graph permissions `IMAP.AccessAsUser.All`, `offline_access`, `openid`, `email` and configure `MZINBOX_MS_CLIENT_ID` / `MZINBOX_MS_CLIENT_SECRET`.
- **Any IMAP:** host, port (SSL/TLS `993`), and password/app password.
- **MZPanel:** create an API token in **MZPanel → Settings → API tokens** with the `mail:read` scope, paste it in `/account` → Mailboxes → **Other ways → MZPanel**, and select the mailboxes to sync.

Each mailbox belongs strictly to the account that connected it — nobody else can list, read, or modify it (including the admin). Secrets are stored in SQLite under `/data`; protect `/data` as a credential store.

---

## Accounts & Privacy

- Anyone can register at `/login` (toggleable in `/admin` → Users → *Open sign-ups*).
- Because MZInbox never sends mail by default, sign-up issues **10 one-time recovery codes** for password recovery (admins can also configure optional password-reset email via SMTP, Resend, or Cloudflare Email Sending).
- Signed-in users can mark any disposable address **Private** so it only answers to their session or personal API key (`mzt_…`).
- See [docs/users.md](docs/users.md) for the full account isolation design.

---

## Admin (`/admin`)

Set `MZINBOX_ADMIN_PASSWORD`, or omit it to get a one-time **setup token** printed in the startup logs. Forgot your password? Run `docker exec <container> /mzinbox reset-admin`.

- **Overview:** addresses created, messages received/refused, daily chart (7 days to 1 year).
- **Domains & Cloudflare Email Routing:** add/toggle public or hidden domains, live MX check, and a shared pool of Cloudflare API tokens that automatically deploy the `mzinbox-ingest` Email Worker with zero port 25 needed.
  - Required Cloudflare custom token permissions: Account (`Workers Scripts: Edit`, `Email Routing Addresses: Edit`) and Zone (`Zone: Read`, `Zone Settings: Edit`, `DNS: Edit`, `Email Routing Rules: Edit`).
- **Settings:** retention TTL, message limits, attachment allowlist, name rules, rate limits, branding & footer note.
- **Senders & Messages:** allow/block sender rules, search and delete stored mail.
- **Encrypted S3 Backups:** on-demand or scheduled (`daily`/`weekly`) consistent SQLite snapshots (`VACUUM INTO`), packed as `.tar.gz` and encrypted with [`age`](https://filippo.io/age) (scrypt passphrase) to Cloudflare R2, Backblaze B2, AWS S3, or MinIO, with one-click restore and automatic rollback on failure.

---

## JSON API

```text
GET    /api/config                         brand, domains, ttl_seconds, limits
POST   /api/address {domain?, name?}       {address, private, ttl_seconds}
GET    /api/inbox/{address}                {messages:[{id,from,subject,snippet,code,link,received_at,…}]}
GET    /api/inbox/{address}/{id}           full message (text, html, files, code, link)
GET    /api/inbox/{address}/{id}/raw       .eml download
GET    /api/inbox/{address}/qr.svg         QR code linking to this inbox
GET    /api/inbox/{address}/{id}/file/{n}  attachment download
DELETE /api/inbox/{address}/{id}           delete message
POST   /api/me/mailboxes/bulk              validate (dry_run: true) or bulk-connect mailboxes
GET    /healthz                            health check
```

Every message in the inbox list includes pre-extracted `code` (one-time verification code) and `link` (confirmation / sign-in link) fields when detected. Full interactive documentation is served on every instance at `/developers`.

---

## Built by MZ Space

MZInbox is developed and maintained by [**MZ Space**](https://github.com/mz-space).

Looking for an effortless way to run MZInbox and your other self-hosted apps? Check out [**MZPanel**](https://mzpanel.com) — our modern server & Docker control panel with 1-click Marketplace deploys, automatic HTTPS, databases, backups, and AI assistance.

## License

Licensed under the [MIT License](LICENSE).
