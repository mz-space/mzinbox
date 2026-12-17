# User Accounts — Design & Specification

Status: Implemented and live (accounts, recovery codes, connected mailboxes,
personal API keys, private addresses, and optional password reset by email).
There are no paid plans.

## Goals

- **Self sign-up, self-owned resources.** Users register at `/login`, connect
  their own Gmail, Outlook, or IMAP accounts, create personal API keys, and
  manage saved/private addresses. Users never see each other's resources.
- **Anonymous temp mail stays.** The public inbox and API continue to work
  without an account under per-IP rate limits. Signing in unlocks higher limits,
  cross-device address history, and private addresses.
- **Admin as operator.** Administrators manage users, rate limits, domains, and
  global settings. Admins see metadata (counts, last login) and never read the
  contents of other users' connected mailboxes or private addresses.
- **Server-side isolation.** Every user-scoped query enforces `owner_id` (or
  `user_id`), returning `404` instead of `403` to avoid leaking resource IDs.

## Data model

| Table | Key columns | Notes |
|---|---|---|
| `users` | `id`, `email` (unique), `name`, `pass_hash` (bcrypt), `role` (`user\|admin`), `status` (`active\|disabled`), `created_at`, `last_login_at` | Admins are users with `role = 'admin'` |
| `recovery_codes` | `user_id`, `code_hash`, `used_at` | 10 one-time codes generated at sign-up |
| `reset_tokens` | `token_hash`, `user_id`, `expires_at` | One-time password-reset links (email or admin-issued) |
| `mailboxes` | `id`, `owner_id`, `kind`, `email`, `auth`, `secret`, ... | Unique per `(owner_id, email)` |
| `api_keys` | `id`, `owner_id`, `name`, `hash`, `prefix`, `per_min`, `uses`, `last_used_at` | `owner_id = 0` for site keys created by admin |
| `user_addresses` | `user_id`, `address`, `private`, `created_at`, `last_used` | Saved addresses created while signed in or via personal key |

Sessions use stateless HMAC-signed `HttpOnly` cookies (`mzinbox_session`,
format `uid.exp.sig`) bound to `uid|exp|pass_hash`, so changing a password or
disabling an account invalidates all existing sessions immediately.

## Authentication flows

- **Sign up (`POST /api/auth/signup`):** Email + password (10–128 characters),
  rate-limited per IP. Can be disabled in Admin -> Users (*Open sign-ups*).
  Generates 10 one-time recovery codes shown once.
- **Sign in (`POST /api/auth/login`):** Per-IP and per-account rate limiting.
- **Password recovery (`POST /api/auth/recover`):** Accepts either email + one
  recovery code, or a one-time reset token (from an admin-issued link or an
  optional password-reset email).
- **Email reset (`POST /api/auth/forgot`):** Optional; enabled when an admin
  configures an outbound provider (SMTP, Resend, or Cloudflare Email Sending).
  Always returns `200 OK` regardless of whether the email exists.

## User API surface

```text
POST   /api/auth/signup | /api/auth/login | /api/auth/logout
POST   /api/auth/forgot | /api/auth/recover
GET    /api/me
PATCH  /api/me
PUT    /api/me/password
POST   /api/me/recovery-codes
GET|POST|PATCH|DELETE /api/me/mailboxes[/{id}]   (+ /bulk, /import, /sync, /mzpanel[/discover])
GET    /api/me/mailboxes/{mb}/inbox
GET|DELETE /api/me/mailboxes/{mb}/msg/{id}[/raw|/file/{n}|/pin]
GET|POST|DELETE /api/me/keys[/{id}]
GET|PATCH|DELETE /api/me/addresses[/{address}]
```

### Bulk mailbox import (`POST /api/me/mailboxes/bulk`)

Accepts `{ "text": "...", "dry_run": true|false }` (one account per line) and
reuses the shared line parser (`internal/mailbox/import.go`) under the caller's
ownership and `mailboxes_per_user` cap:

- Gmail OAuth: `email|client_id|client_secret|refresh_token`
- Outlook OAuth: `email|client_id|refresh_token`
- IMAP app password: `email:app_password` or `email|password|imap.host:993`
- MZPanel: `mzp_…` token line (optionally with a custom HTTPS base URL; returns
  `action: "pick_mzpanel"` so the client hands off to `/mzpanel/discover`)

Separators accepted: `|`, spaces, tabs, `,`, `;`, and `:`. `#` comments and
blank lines are skipped. `dry_run: true` validates format, provider, duplicates
(in-batch and already-connected), and `mailboxes_per_user` limits without
connecting.

## Admin user management

```text
GET|PATCH|DELETE /admin/api/users[/{id}]
POST   /admin/api/users/{id}/reset
GET|PUT /admin/api/mail-out
POST   /admin/api/mail-out/test
```
