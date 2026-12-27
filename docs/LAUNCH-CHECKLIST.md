# Omeluvo Zone — launch checklist (owner actions)

Everything code cannot do for you. Ordered roughly by lead time —
merchant accounts and legal pages take longest, start those first.

## Money

- [ ] **Final prices approved.** Drafts in the panel/landing: Free
      1 VPS/3 apps; Pro ৳599 · $4.99, 3 VPS/15 apps; Team ৳1,499 ·
      $12.99, 10 VPS/50 apps. Confirm or change, then update plan rows
      (Admin → Plans) and landing copy together.
- [ ] **bKash merchant account** (tokenized checkout): apply with trade
      licence/NID/bank details; get username/password/app key/secret;
      sandbox test, then production keys into `.env.production`.
- [ ] **Nagad merchant account**: merchant ID + RSA key pair; our Nagad
      adapter is shape-complete but **never tested against Nagad's
      sandbox** — budget time to debug with their docs/support.
- [ ] **Stripe eligibility from Bangladesh**: verify whether you can
      hold a Stripe account and receive payouts. If not, pick a
      merchant-of-record fallback (**Paddle** or **Lemon Squeezy**) —
      the gateway adapter interface is ready for one more adapter.
- [ ] Decide refund policy numbers (below) before first charge.
- [ ] VAT/tax: confirm how BD VAT applies to SaaS subscriptions and
      whether prices are VAT-inclusive; invoices currently show no tax
      line.

## Legal pages (draft outlines — get them reviewed)

Publish at `zone.omeluvo.online/terms`, `/privacy`, `/refunds` before
taking money. Outlines:

- **Terms of Service**
  - Service = panel + agent software for managing *customer-owned* VPS;
    we do not provide hosting, bandwidth or hardware.
  - Customer responsibilities: VPS cost, OS updates outside the panel,
    content legality, domain ownership, backups of last resort.
  - Acceptable use: no spam, phishing, crypto-mining abuse, illegal
    content; suspension for abuse (panel already supports suspend —
    apps keep running, creation blocked).
  - Plan limits, 7-day grace, downgrade-not-delete behaviour.
  - Liability cap (e.g. fees paid in last 3 months), no warranty on
    customer hardware/network.
  - Termination + data export window.
- **Privacy Policy**
  - Data held: account email/name, connected VPS metadata (hostname,
    IP, capacity, metrics), app names/domains, encrypted app secrets,
    billing records. We never store VPS root passwords.
  - Agent telemetry: heartbeat capacity/metrics only; file contents
    transit the panel only when the customer uses file manager/backup
    download.
  - Cookies/storage: the panel session token is kept in browser
    localStorage (see Known limitations); no ad trackers on the panel.
  - Sub-processors: payment gateways, SMTP provider, panel VPS host.
  - Deletion on account close; retention of invoices per tax law.
- **Refund Policy**
  - e.g. 7-day money-back on first paid month; no refunds for partial
    months after that; gateway fees non-refundable where charged.
  - How to request (support email), processing time per gateway
    (bKash/Nagad reversals vs card).

## Support + operations

- [ ] Support email live (e.g. `support@omeluvo.online`) with mailbox
      monitored; SMTP sending domain has SPF/DKIM/DMARC so verification
      mail does not land in spam.
- [ ] Bangla + English help docs: connect-a-VPS guide, domain/SSL
      guide, backup/restore guide, billing FAQ. (Panel copy is English;
      docs are where Bangla support starts.)
- [ ] Uptime monitoring on `https://zone.omeluvo.online/healthz`
      (external checker, e.g. Uptime Kuma on another host).
- [ ] Panel DB backup cron + off-VPS copy + restore rehearsal
      (`docs/DEPLOY.md` §5).
- [ ] `.env.production` + `SECRET_ENCRYPTION_KEY` + agent CA key backed
      up offline (password manager / encrypted USB).
- [ ] Admin account 2FA enabled, recovery codes stored offline.

## Product decisions still open

- [ ] Final one-click catalog for launch (current 10 + custom image).
- [ ] Supported customer OS list confirmed: Ubuntu 20.04+, Debian
      11/12/13, RHEL/Rocky/AlmaLinux/CentOS Stream 8/9/10, Fedora 39+
      (installer enforces; EL10/Debian 13 Docker repos unverified live).
- [ ] Backup storage: customer S3 only, or offer Omeluvo bucket quota
      on paid plans (cost + abuse implications)?
- [ ] Beta invites: pick 5–10 friendly VPS owners, free Pro for
      feedback, before public launch.
- [ ] Git-deploy for Node.js apps (currently placeholder image) —
      post-launch roadmap item.

## Known limitations (issue #68 — documented, not launch blockers)

- **Bangla (BN) covers the shell, not the deep UI.** The `bn`
  dictionary in `apps/web/lib/i18n.tsx` translates every key that
  exists (nav, dashboard home, My VPS, apps list, billing headings,
  support/settings chrome), and missing keys fall back to English.
  But deep screens still hard-code English copy and never call
  `t()`: the admin panel, app-detail panels (console, domains, env,
  files/terminal/backups/cron), create-wizard and form labels,
  error/toast messages, and the public marketing pages. A BN user
  therefore gets a Bangla shell with English deep pages. Full BN
  deep-UI means extracting those strings into the dictionary —
  planned post-launch, not silently assumed done.
- **Panel session token also lives in `localStorage`.** The API
  already sets an httpOnly, SameSite=Lax `oz_session` cookie on
  login, but the web client additionally stores the returned token
  under `oz_token` in `localStorage` (`apps/web/lib/api.ts`) and
  sends it as a Bearer token. Trade-off: any XSS bug in the panel
  origin could read and exfiltrate that copy (the httpOnly cookie
  alone would not be readable from JS). Mitigations today: no
  third-party scripts/trackers in the panel, React escaping by
  default, 7-day default session TTL (`SESSION_TTL_HOURS`) with
  per-session revocation (Settings → Sessions), and API keys are
  separate scoped credentials that cannot reach
  billing/admin/host tools. Dropping the localStorage copy and
  relying on the cookie (with CSRF handling) is the known
  follow-up; until then, treat any XSS report as
  session-compromise severity.

## Launch sequence

1. Deploy per `docs/DEPLOY.md`, pass the real-VPS acceptance gate.
2. Merchant sandboxes green; one small live transaction per gateway.
3. Legal pages + support email live; final prices set.
4. Beta invites → fix what breaks → public launch post (QubitZen Page).
