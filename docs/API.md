# Omeluvo Zone API — keys & webhooks

Base URL: `https://zone.omeluvo.online/api/v1`

## API keys

Create keys in the panel: **Dashboard → Settings → API keys**. A key
looks like `oz_live_…` and is shown **once**; only its SHA-256 hash is
stored. Max 10 active keys per account; optional expiry (30/90/365
days); revoke any time from the same page.

```bash
curl https://zone.omeluvo.online/api/v1/apps \
  -H "Authorization: Bearer oz_live_..."
```

Scopes:

- `read` — GET endpoints only.
- `write` — read + create/update/delete apps, backups, cron, tickets…

API keys can **never**: manage API keys or webhooks, change password
or 2FA, check out / cancel billing, use host tools (VPS shell/exec),
rotate agent tokens, read storage/alert secrets, manage team members,
or reach admin endpoints. Those return `403 {"error":{"code":"api_key_forbidden",…}}`
and require a panel session.

Management endpoints (panel session only):

| Method | Path | Notes |
|---|---|---|
| POST | `/api-keys` | `{name, scopes: "read"\|"write", expires_in: "30d"\|"90d"\|"365d"}` → key shown once |
| GET | `/api-keys` | list (prefix, scope, last used, expiry) |
| DELETE | `/api-keys/{id}` | revoke |

## Webhooks

Register endpoints in **Dashboard → Settings → Webhooks** (max 10).
The signing secret (`whsec_…`) is shown once on create/rotate and
stored encrypted. URLs must be https with a public host (http allowed
only for localhost during development).

Events: `app.created`, `app.deleted`, `app.online`, `app.offline`,
`node.online`, `node.offline`, `backup.completed`, `backup.failed`,
`payment.succeeded`, `subscription.changed`. A `ping` event is sent by
the panel's "Send test" button.

Each delivery is a POST with JSON body:

```json
{"event":"app.created","created_at":"2026-12-23T12:00:00Z","data":{"app_id":"…","name":"blog","node_id":"…","template":"wordpress"}}
```

Headers:

- `X-Omeluvo-Event: app.created`
- `X-Omeluvo-Delivery: <delivery id>`
- `X-Omeluvo-Signature: sha256=<hex HMAC-SHA256 of the raw body, keyed with your secret>`

Verify before trusting (Node.js example):

```js
const crypto = require("crypto");
function verify(secret, rawBody, header) {
  const expected = "sha256=" + crypto.createHmac("sha256", secret).update(rawBody).digest("hex");
  return crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(header || ""));
}
```

Respond with any 2xx within 10 seconds. Non-2xx, timeouts and
connection errors retry after 1 minute, 5 minutes, then 30 minutes —
5 attempts total. Redirects are not followed. Delivery history (last
50) is under each webhook in Settings, or
`GET /api/v1/webhooks/{id}/deliveries` (panel session).

Management endpoints (panel session only): `POST/GET /webhooks`,
`PUT/DELETE /webhooks/{id}` (`{url, events, enabled}`),
`POST /webhooks/{id}/test`, `POST /webhooks/{id}/rotate-secret`.
