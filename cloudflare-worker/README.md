# Zero-Knowledge E2EE Cloud Sync Worker (Cloudflare Workers + KV)

Multi-account, multi-device zero-knowledge encrypted cloud backup & restore backend for **Android USB Gateway**, with Admin invite-code management.

## Security Model

- **Zero-Knowledge End-to-End Encryption**: All snapshots are gzipped and encrypted locally on the Android gateway with **AES-256-GCM** using a key derived via `PBKDF2-HMAC-SHA256` from the user's password + random salt.
- **Dual-Derivation Auth**: Registration & login derive an authentication hash separately from the encryption key. The Cloudflare Worker only stores `SHA-256(auth_hash + server_salt)` and **never** sees the plaintext password or encryption key.
- **Account & Device Isolation**: 3-level KV isolation (`user -> device profile -> up to 15 snapshots`). Even an Admin cannot decrypt another user's snapshots.
- **Brute-Force Protection**: 5 consecutive failed logins/registrations trigger a 10-minute rate limit lock.

## Deployment

1. Copy the example config and fill in your Cloudflare Account ID, custom domain, KV namespace ID, and admin username(s):

```bash
cd cloudflare-worker
cp wrangler.toml.example wrangler.toml
```

2. Create a KV namespace (if you don't have one yet):

```bash
npx wrangler kv namespace create S8_SYNC_KV
```

3. Deploy to Cloudflare Workers:

```bash
npx wrangler deploy
```

4. Bootstrap the first invite code (optional via Cloudflare Worker secret `BOOTSTRAP_INVITE`, or register the configured `ADMIN_USERS` account first) and manage dynamic invite codes directly in the gateway Web Panel (`http://192.168.42.129:8090` → **云端备份与恢复** → **管理员：邀请码与账号管理**).

## KV Layout

- `user:<username>` — `{ username, role, salt, verifier, invite_used, created_at }`
- `admin:invites` — dynamic invite codes (`code`, `note`, `max_uses`, `used_count`, `used_by`, `enabled`, `expires_at`)
- `admin:users` — registered accounts metadata index
- `u:<username>:profiles` — device profile index belonging exclusively to `<username>`
- `u:<username>:p:<profile>:index` — up to 15 newest snapshot metadata items
- `u:<username>:p:<profile>:snap:<id>` — AES-256-GCM encrypted & gzipped snapshot
- `rl:<scope>:<id>` — rate-limit counter

## API Endpoints

- `GET /health` — public health check
- `POST /auth/register` — register new account (requires valid invite code)
- `POST /auth/login` — verify `(username, auth_hash)` and return `is_admin` + device profiles
- `POST /auth/change-password` — update account auth verifier
- `GET|POST /admin/invites`, `PATCH|DELETE /admin/invites/:code` — admin-only invite-code management
- `GET /admin/users` — admin-only registered users metadata list
- `GET /profiles`, `GET|PUT /snapshots`, `GET|DELETE /snapshots/:id` — authenticated user's isolated snapshots
