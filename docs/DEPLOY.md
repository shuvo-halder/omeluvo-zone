# Deploying Omeluvo Zone to zone.omeluvo.online

Owner runbook. Nothing here has been run against a real VPS yet — the
first production deploy doubles as the acceptance gate at the bottom.
Work through it in order and tick each box.

## 1. Panel VPS

- [ ] Rent a VPS: **2 vCPU / 4 GB RAM / 40 GB SSD** minimum (API + web +
      Postgres + Caddy). Ubuntu 24.04 LTS.
- [ ] Point DNS: `zone.omeluvo.online` **A record → panel VPS IPv4**
      (add AAAA only if IPv6 is configured end-to-end).
- [ ] Firewall: allow `22` (SSH, key-only), `80`, `443`. Nothing else —
      Postgres/API/web are internal to the compose network.
- [ ] Install Docker Engine + compose plugin (official Docker apt repo,
      same as `scripts/install-agent.sh` does for customer VPS).

## 2. Code + environment

```bash
git clone https://github.com/shuvo-halder/omeluvo-zone.git /opt/omeluvo-zone
cd /opt/omeluvo-zone
cp .env.production.example .env.production
chmod 600 .env.production
```

- [ ] Fill **every** `CHANGE_ME` in `.env.production`. This is enforced:
      with `APP_ENV=production` the API refuses to start while any
      critical variable is a placeholder, `DATABASE_URL` is unset,
      `SECRET_ENCRYPTION_KEY` is unset/short (<32 random chars), or
      `ADMIN_PASSWORD` fails the password policy — the error names each
      offending variable, and the startup log states the
      secret-encryption mode. Secrets written by a dev instance without
      a key (`plain:`) are also rejected in production and must be
      re-entered in Settings.
  - `POSTGRES_PASSWORD` — `openssl rand -hex 24`
  - `ADMIN_EMAIL` / `ADMIN_PASSWORD` — first admin (10+ chars, letters+numbers)
  - `SECRET_ENCRYPTION_KEY` — `openssl rand -hex 32`. **Back this up
    offline.** It encrypts app secrets, TOTP secrets and stored
    S3/Telegram credentials; losing it loses them.
- [ ] Agent mTLS CA (recommended): generate a private CA and paste the
      PEMs into `AGENT_CA_CERT_PEM` / `AGENT_CA_KEY_PEM` with literal
      `\n` escapes:

```bash
openssl ecparam -genkey -name prime256v1 -noout -out agent-ca.key
openssl req -x509 -new -key agent-ca.key -days 3650 \
  -subj "/CN=Omeluvo Zone Agent CA" -out agent-ca.crt
# then in .env.production (one line each, \n-escaped):
# AGENT_CA_CERT_PEM=-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----
# AGENT_CA_KEY_PEM=-----BEGIN EC PRIVATE KEY-----\n...\n-----END EC PRIVATE KEY-----
```

  Keep `agent-ca.key` only in `.env.production` (chmod 600) + offline
  backup. Without a CA the panel still works — agents use bearer-token
  auth only and `/agent/cert/rotate` returns 503.
  **Also give Caddy the CA certificate** (public cert only): save
  `agent-ca.crt` on the panel VPS and set
  `AGENT_CA_CERT_HOST_FILE=/etc/omeluvo-zone/agent-ca.crt` in
  `.env.production`. Caddy verifies agent client certificates against
  it (`client_auth verify_if_given` in `deploy/Caddyfile`) and
  forwards the verified identity to the API, which only trusts it
  from Caddy (`TRUSTED_PROXIES`). If you enable the API CA but leave
  Caddy on the committed placeholder cert, agents presenting
  certificates are rejected at the TLS handshake.
- [ ] SMTP for email verification, password reset, team invites,
      alerts and billing reminders. Without it, links only appear in
      the API log (dev only). Easiest: log in as admin and set it in
      **Admin → Settings → Email (SMTP)** (preset buttons for
      Gmail/Brevo/Resend, password stored AES-256-GCM encrypted,
      "Send test email" button to verify; panel settings override
      env and apply immediately, no restart). Alternatively set in
      `.env.production` and restart the API container:

      ```ini
      SMTP_HOST=smtp-relay.brevo.com
      SMTP_PORT=587
      SMTP_USER=<provider login>
      SMTP_PASSWORD=<provider SMTP key / app password>
      SMTP_FROM=no-reply@omeluvo.online
      ```

      Provider examples (any standard SMTP relay works; port 465 =
      implicit TLS, 587 = STARTTLS — credentials are never sent in
      cleartext to a remote relay):

      | Provider | SMTP_HOST | Port | SMTP_USER |
      |---|---|---|---|
      | Brevo | `smtp-relay.brevo.com` | 587 | account login email; password = SMTP key |
      | Gmail / Workspace | `smtp.gmail.com` | 587 | mailbox address; password = App Password (2FA required) |
      | Resend | `smtp.resend.com` | 465 | literal `resend`; password = API key |

      DNS for the sending domain (`omeluvo.online`) is required or
      mail lands in spam / is rejected: add the provider's **SPF**
      TXT record, **DKIM** CNAME/TXT records, and a **DMARC** TXT
      record at `_dmarc` (start with `v=DMARC1; p=none;` and tighten
      to `p=quarantine`/`p=reject` once aligned). `SMTP_FROM` must be
      an address the provider lets you send from (verified domain /
      sender). Verify after restart: `GET /healthz` shows
      `"smtp_configured": true`, then as admin
      `POST /api/v1/admin/test-email {"to":"you@example.com"}`
      (audited; returns the relay error verbatim on failure).
- [ ] Payment gateway keys — only for merchant accounts you actually
      have (see `docs/LAUNCH-CHECKLIST.md`). Empty = gateway disabled.
      Merchant-of-record fallback if Stripe is unavailable from BD:
      `LEMONSQUEEZY_*` / `PADDLE_*` (setup + webhook URLs in
      `docs/PHASE4.md`; both untested against real sandbox accounts).

## 3. Start the stack

```bash
docker compose -f docker-compose.prod.yml --env-file .env.production up -d --build
docker compose -f docker-compose.prod.yml ps
curl -s https://zone.omeluvo.online/healthz
```

- [ ] All five services up; `api` and `postgres` report `(healthy)`.
- [ ] `/healthz` returns `{"status":"ok","database":"ok",...}` over
      HTTPS with a valid Let's Encrypt certificate (Caddy issues it on
      first request once DNS resolves).
- [ ] Landing page loads at `https://zone.omeluvo.online/`.
- [ ] Log in with `ADMIN_EMAIL` / `ADMIN_PASSWORD`, then immediately
      enable **2FA** in Dashboard → Settings and save the recovery codes.
- [ ] Register a test customer account; verification email arrives.

## 4. Agent release (needed before customers can connect a VPS)

The install script downloads the agent from GitHub Releases:

```bash
git tag v0.6.0 && git push origin v0.6.0   # release.yml builds + publishes
```

- [ ] Release `v0.6.0` exists with `zone-agent-linux-amd64`,
      `zone-agent-linux-arm64`, `sha256sums.txt`.
- [ ] `curl -sSL https://zone.omeluvo.online/install-agent.sh | head`
      shows the script with the real panel URL templated in.

### Agent auto-update

After publishing a release, set `AGENT_LATEST_VERSION=vX.Y.Z` in
`.env.production` and restart the API. Nodes running an older agent
then show **agent update available**; the owner (My VPS → **Update
agent**) or platform admin (Admin → VPS & Apps) triggers the update.
The panel derives the asset URL by node arch
(`zone-agent-linux-amd64`/`arm64`) and fetches the checksum from the
release `sha256sums.txt`; the agent downloads over https, verifies
the SHA-256 (mismatch = refused, current binary untouched), keeps the
old binary as `/usr/local/bin/zone-agent.bak`, swaps atomically and
exits — systemd `Restart=always` starts the new binary, which
reconnects and reports the new version. Apps keep running throughout.
Progress/failures land in the API log + audit (`agent.update_status`).

- Manual rollback on the VPS: `systemctl stop zone-agent && mv
  /usr/local/bin/zone-agent.bak /usr/local/bin/zone-agent &&
  systemctl start zone-agent`.
- Agents installed before this feature have a unit whose
  `ProtectSystem=full` mounts `/usr` read-only, so the swap fails
  with a clear error. Fix once per VPS (or re-run the install
  script): add `/usr/local/bin` to `ReadWritePaths=` in
  `/etc/systemd/system/zone-agent.service`, then
  `systemctl daemon-reload && systemctl restart zone-agent`.
- No release published yet = the panel returns a clear
  `release_unavailable` error and nothing is sent to the agent.

## 5. Panel database backups

```bash
crontab -e
# 15 3 * * *  cd /opt/omeluvo-zone && scripts/backup-panel-db.sh /var/backups/omeluvo-zone
```

- [ ] Cron installed; first backup file written.
- [ ] Backups copied **off** the VPS (rclone to S3/B2, or scp home).
- [ ] Restore rehearsed once on a scratch stack:

```bash
gunzip -c omeluvo-zone-YYYYMMDD-HHMMSS.sql.gz | \
  docker compose -f docker-compose.prod.yml --env-file .env.production \
  exec -T postgres psql -U omeluvo omeluvo_zone
```

## 6. First real-VPS acceptance gate (do not skip)

Use a throwaway customer VPS (Ubuntu 24.04, 2 GB+ RAM). This is the
first time real Docker/Caddy/Let's Encrypt run — every earlier phase
was verified with fakes because the build VM has no Docker daemon.

- [ ] Create join token in panel → run the curl install command on the
      test VPS → `systemctl status zone-agent` active, VPS shows
      **online** in My VPS with correct CPU/RAM/disk.
- [ ] If mTLS CA configured: agent log shows certificate issued; state
      file `/var/lib/omeluvo-zone/agent.json` contains `cert_pem`, and
      the API log shows `agent connected ... auth=mtls-forwarded`
      (not `auth=token-only`). Rotate the agent token from My VPS →
      agent disconnects, old token rejected; put the new token in the
      state file, restart `zone-agent` → back online. Revoke → agent
      stays blocked until rotate/re-join.
- [ ] Install **WordPress** one-click → container stack boots, site
      answers on its host port, credentials shown once work.
- [ ] Install **n8n** → UI loads, data survives app restart.
- [ ] Attach a real domain (A record → test VPS) to WordPress →
      HTTPS certificate issued, site loads over `https://`, HTTP
      redirects.
- [ ] File manager: upload/edit/download a file in the WordPress volume.
- [ ] Web terminal opens into the WordPress container.
- [ ] VPS Console: enable Host tools on the VPS page (owner), Connect
      console → root shell prompt; `top`/`vim` work, resize works,
      Disconnect closes the session. Member/viewer cannot open it.
- [ ] Manual backup → delete a file → restore → file is back.
- [ ] Scheduled backup + retention behave; S3 backup to a real bucket
      if you offer it.
- [ ] Kill the agent (`systemctl stop zone-agent`) → VPS offline alert
      arrives (Telegram/email); start it → back online, domains still
      routed.
- [ ] Re-run the install command (upgrade path) → agent restarts, same
      node, apps untouched. `--uninstall` removes cleanly.
- [ ] Payment sandbox: bKash sandbox checkout end-to-end; Stripe test
      checkout + webhook; then one small live transaction per gateway
      you launch with.

Only after this gate passes is the panel ready for beta customers.

## Private GitHub repo deploys

Node.js git-deploy apps can clone private GitHub repositories with a
per-app fine-grained personal access token:

1. GitHub → Settings → Developer settings → Fine-grained tokens →
   Generate: repository access = only the app repo, permission
   **Contents: Read-only**.
2. In the panel, paste it in the Git deploy form (create) or the app
   page Git deploy section (replace/remove later). It is stored
   AES-256-GCM encrypted, never shown again, and sent to the agent
   only for clone (credential-helper env var, not in the URL/logs).
3. Rotate by replacing the token in the panel, then revoke the old
   one on GitHub. Redeploys reuse the saved token.
