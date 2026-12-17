# Architecture

MZInbox is structured as a modular, single-binary Go application following the
standard `cmd/` + `internal/` layout. All frontend assets and embedded datasets
are compiled into the binary via `embed.FS`, and SQLite runs in pure Go
(`modernc.org/sqlite`) so the release binary requires no CGO.

## Directory layout

```text
mzinbox/
├── cmd/
│   └── mzinbox/               # CLI entrypoint, signal handling, wiring, `reset-admin`
├── internal/
│   ├── config/                # Environment configuration loader (with legacy MZTEMP_* fallback)
│   ├── store/                 # SQLite schema, migrations, and all persistence queries
│   ├── app/                   # Core runtime state (atomic settings/domains, delivery, auth, key cache)
│   ├── backup/                # Encrypted S3 backups (R2/B2/S3/MinIO), scheduler, retention, atomic restore
│   ├── mail/                  # Pure email logic: MIME parser, OTP/link extractor, name generator, blocklist
│   │   └── data/              # Embedded names.json and blocklist.json
│   ├── smtp/                  # Receive-only inbound SMTP server (STARTTLS optional)
│   ├── mailout/               # Optional outbound mail sender (SMTP, Resend, Cloudflare Email Sending)
│   ├── mailbox/               # Connected mailbox syncer (IMAP IDLE + MZPanel REST), OAuth2 (Microsoft/Google), bulk import
│   ├── cloudflare/            # Cloudflare v4 REST client (Email Routing, DNS MX, Worker deployment)
│   ├── ratelimit/             # In-memory fixed-window rate limiter
│   ├── qr/                    # Server-side SVG QR code renderer
│   └── httpapi/               # HTTP router, middleware, public/user/mailbox/admin APIs, static hosting
├── web/                       # Embedded frontend (HTML, CSS, JS, fonts, i18n JSON locales)
│   ├── embed.go               # Exposes web.FS via //go:embed
│   ├── fonts/                 # Self-hosted WOFF2 fonts
│   └── i18n/                  # Localized UI dictionaries (en, vi, zh, ja, ko, es, fr, de)
├── docs/                      # Project documentation
├── Dockerfile                 # Multi-stage static Go build on distroless non-root
└── docker-compose.example.yml # Example deployment configuration
```

## Package dependency graph

Dependencies flow strictly downward with no circular imports:

```text
cmd/mzinbox
 ├── internal/config
 ├── internal/store
 ├── internal/app
 │    ├── internal/backup ──► internal/store
 │    ├── internal/config
 │    ├── internal/store
 │    ├── internal/mail ──► internal/store
 │    ├── internal/mailbox ──► internal/config, internal/mail, internal/store
 │    └── internal/ratelimit
 ├── internal/smtp ──► internal/app, internal/mail, internal/store
 └── internal/httpapi ──► internal/app, internal/backup, internal/store, internal/mail,
                          internal/mailbox, internal/cloudflare,
                          internal/mailout, internal/qr, internal/smtp, web
```

## Runtime data flow

1. **Inbound public mail** arrives either via `internal/smtp` (port 25 -> 2525)
   or via Cloudflare Email Routing Worker POSTing to `POST /api/ingest`. Both
   paths validate the recipient and sender rules in `app.App.Deliver`, parse the
   MIME payload with `internal/mail.ParseMessage` (extracting OTP codes and
   verification links), and persist the message in `internal/store`.
2. **Connected private mailboxes** are synchronized by `internal/mailbox.Syncer`:
   Gmail, Outlook, and generic IMAP accounts keep one read-only IMAP IDLE
   connection per active mailbox (fetching via `BODY.PEEK[]`), while MZPanel
   mailboxes poll the MZPanel REST API. Both providers feed raw RFC822 messages
   into the same parse/store path scoped by `mailbox_id`.
3. **Expiration** runs on a 1-minute ticker in `cmd/mzinbox/main.go`, pruning
   expired messages according to TTL, keep-latest, and pin retention rules, and
   pruning address logs hourly.
4. **HTTP & Web UI** are served by `internal/httpapi.Server`, which stamps
   static JS/CSS URLs with a content hash (`?v=...`) for immutable caching while
   keeping HTML pages `no-cache`.

## MZPanel source

MZInbox can pull every mailbox a user can access on an MZPanel fleet without
storing per-mailbox IMAP passwords.

### Creating a token

1. In MZPanel, open **Settings → API tokens** and create a token with the
   `mail:read` scope.
2. In MZInbox, open `/account` → **Mailboxes** → **Other ways** → **MZPanel**,
   paste the token (and optionally a self-hosted API base URL; default
   `https://api.mzpanel.com`), and click **Connect**.
3. MZInbox calls `GET /v1/servers/mail/all` to validate the token and list
   accessible mailboxes grouped by server (`user` / `shared` badges, offline
   servers marked). Select the desired mailboxes and click **Add selected**.

The token is stored once per `(owner_id, base_url)` in `mzpanel_tokens` and
shared by all mailboxes from that base URL. Disconnecting the last mailbox
referencing a token deletes the token automatically. Base URLs must use HTTPS
unless the host is `localhost`, `127.0.0.1`, or `::1`; tokens are never logged
and are redacted from all error strings.

### What is synced

- Each active MZPanel mailbox polls `INBOX` every 60 s by default (configured
  via `MZINBOX_MZPANEL_POLL`) using `GET /v1/mail/servers/{serverId}/mailboxes/{address}/messages?folder=INBOX&since=<last_uid+1>`.
- Initial connections and `uid_validity` changes resync the newest 200 messages
  via paginated listing (`pageSize=100`, `page=0..1`).
- New UIDs are fetched once via `GET .../messages/{uid}?folder=INBOX&format=raw`
  (capped at 10 MiB) and passed to `Syncer.Deliver` — the same MIME parser,
  OTP/link extractor, and SQLite storage path used by IMAP mailboxes.
- `401`/`403` responses mark the mailbox `needs_attention` in the UI with
  exponential backoff; `429` responses honour `Retry-After`; offline servers are
  skipped quietly and retried on the next poll cycle.

### Limitations (v1)

- **INBOX only:** Only the `INBOX` folder is synced in v1 (Junk/Spam and custom
  folders are not polled yet).
- **Read marks seen:** Calling MZPanel's `format=raw` message endpoint marks
  that message as seen on the mail server. MZInbox persists the UID cursor after
  each message so each UID is fetched once and never re-fetched.

## Backups

`internal/backup` provides scheduled and on-demand encrypted backups to
S3-compatible object storage, configured from `/admin` → **Account → Backup**.

### Storage & client

- Uses `aws-sdk-go-v2/service/s3` with static credentials and
  `WhenRequired` checksum settings for compatibility across providers.
- Provider presets: **Cloudflare R2** (default; derives
  `https://<account-id>.r2.cloudflarestorage.com`, region `auto`, path-style),
  **Backblaze B2** (`https://s3.<region>.backblazeb2.com`, path-style),
  **AWS S3** (regional endpoint; virtual-hosted style unless bucket has dots or
  path-style is enabled), and **Custom / MinIO** (explicit endpoint, path-style
  on by default).
- **Test connection** uploads, reads back (verifying bytes), and deletes a small
  probe object under the configured prefix.

### Snapshot, archive format & encryption

- While live traffic continues, `store.Store.Snapshot` runs SQLite `VACUUM INTO`
  into a temporary file to capture a consistent, defragmented copy of the
  database. MZInbox currently stores all messages, attachments, logos, and
  settings inside SQLite; if auxiliary `attachments/` or `blobs/` directories
  exist alongside the DB file, they are packed under `files/` as well.
- The snapshot is packed as `tar`, compressed with `gzip`, and encrypted using
  [`filippo.io/age`](https://filippo.io/age) with a passphrase scrypt recipient
  (`age.NewScryptRecipient`). Archives can also be decrypted offline using the
  standard `age -d` CLI.
- Uploaded object naming:
  `<prefix>/mzinbox-<host>-<UTC timestamp>-v<version>.tar.gz.age`, accompanied
  by a JSON manifest `<object>.json` containing `key`, `size`, `sha256`,
  `version`, `created_at`, `host`, and `format`.
- Both the S3 Secret Access Key and the backup passphrase are stored encrypted
  at rest in SQLite (`settings.backup_config`) using AES-256-GCM with an
  HKDF-SHA256 key derived from `session_secret`. Secrets are never returned to
  the browser (only `secret_last4` is shown). Losing the passphrase makes
  backups permanently unreadable.

### Scheduling, locking & retention

- An in-process scheduler (`Manager.StartScheduler`) evaluates `off`, `daily`,
  or `weekly` schedules at the configured hour in server local time.
- An atomic operation lock prevents manual backups, scheduled runs, and restores
  from overlapping; concurrent manual triggers return `409 Conflict` and
  scheduled ticks skip cleanly.
- After each successful backup, retention pruning keeps the newest `N` backups
  (default `14`) and deletes older `.tar.gz.age` objects and their companion
  `.json` manifests strictly under the configured prefix, leaving unrelated
  bucket objects untouched.

### Verification & atomic restore

- Restoring from a bucket object or an uploaded `.tar.gz.age` file requires
  re-entering the passphrase and typing `RESTORE`.
- Restore pipeline:
  1. Download (or read uploaded file) and verify SHA-256 against the manifest
     (aborting before touching live data on any mismatch).
  2. Decrypt with `age` scrypt and extract safely (rejecting path traversal,
     symlinks, and oversized archives).
  3. Validate the extracted SQLite file read-only via `PRAGMA integrity_check`
     and verify core MZInbox tables exist.
  4. Take a local safety snapshot (`VACUUM INTO`) in the same directory as the
     live DB (same filesystem for atomic `rename`).
  5. Stop active mailbox syncers, close the live SQLite pool, remove stale
     `-wal`/`-shm` files, atomically swap the DB file (and any auxiliary dirs),
     reopen and verify `PRAGMA integrity_check`, and reload runtime state
     (`App.ReloadAfterRestore`: settings, domains, session secret, API key
     cache, and mailbox syncers).
  6. On any failure during swap or reload, automatically roll back to the local
     safety snapshot and resume service.

## Local development

```sh
# Run the full test suite
go test ./...

# Run static analysis
go vet ./...

# Build the binary
go build -o mzinbox ./cmd/mzinbox

# Run locally
MZINBOX_DOMAINS=mail.example.test MZINBOX_DB=./dev.db ./mzinbox
```
