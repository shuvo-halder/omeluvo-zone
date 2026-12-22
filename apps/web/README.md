# Omeluvo Zone — Web Panel (`apps/web`)

Phase 0 panel shell for **Omeluvo Zone**, a bring-your-own-server (BYOS)
freemium game-server panel. Customers connect their own VPS / dedicated
machine as a *node* and manage game servers on it. The public marketing
landing lives elsewhere — this app is only the authenticated panel plus
the admin shell.

Stack: Next.js 15 (App Router) + React 19 + TypeScript. No UI libraries,
no Tailwind — hand-written CSS in `app/globals.css` with brand variables
(dark navy `#07152E`, electric blue `#087BFF`, cyan `#00D4FF`).

## Run locally

Prerequisites: Node 20+ (developed against Node 22/24) and the Go API
running (default `http://localhost:8080`).

```bash
cd apps/web
cp .env.example .env.local   # set NEXT_PUBLIC_API_URL if the API is elsewhere
npm install
npm run dev                  # http://localhost:3000
```

> `NEXT_PUBLIC_API_URL` is inlined into the browser bundle at build time.
> After changing it, restart `npm run dev` / rebuild for production.

## Scripts

| Script              | What it does                                  |
| ------------------- | --------------------------------------------- |
| `npm run dev`       | Next.js dev server                            |
| `npm run build`     | Production build (standalone output)          |
| `npm run start`     | Serve the production build                    |
| `npm run lint`      | Type-check with `tsc --noEmit`                |
| `npm run typecheck` | Same as `lint`                                |

## Docker

```bash
docker build \
  --build-arg NEXT_PUBLIC_API_URL=https://api.zone.omeluvo.online \
  -t omeluvo-zone-web .
docker run -p 3000:3000 omeluvo-zone-web
```

## Routes

| Route                | Description                                             |
| -------------------- | ------------------------------------------------------- |
| `/`                  | Panel root stub — links to login / dashboard            |
| `/login`             | Log in (stores JWT in `localStorage` as `oz_token`)     |
| `/register`          | Create a free account                                   |
| `/dashboard`         | Plan usage cards (nodes / servers vs. limits)           |
| `/dashboard/nodes`   | My Nodes list + Add Node (join token → install command) |
| `/dashboard/servers` | Server list (creation arrives in Phase 1)               |
| `/dashboard/billing` | Current plan + plan table, USD/BDT (payments Phase 3)   |
| `/dashboard/settings`| Account info; 2FA + API keys marked Phase 2             |
| `/admin`             | Admin overview KPIs (admin role only)                   |
| `/admin/users`       | All users table                                         |
| `/admin/nodes` etc.  | Placeholder pages noting their phase                   |

## API contract

Base URL from `NEXT_PUBLIC_API_URL` (default `http://localhost:8080`).
JSON everywhere; errors are `{"error":{"code","message"}}`. The typed
client in `lib/api.ts` attaches `Authorization: Bearer <token>` and throws
`ApiError` (with `code` / `status`, plus `isPlanLimitExceeded` for the
403 `plan_limit_exceeded` case on node creation).

Endpoints used: `POST /api/v1/auth/register`, `POST /api/v1/auth/login`,
`GET /api/v1/me`, `GET /api/v1/plans`, `GET /api/v1/nodes`,
`POST /api/v1/nodes/join-token`, `GET /api/v1/servers`,
`GET /api/v1/admin/overview`, `GET /api/v1/admin/users`.

Auth guard: `app/dashboard/layout.tsx` and `app/admin/layout.tsx` fetch
`/me` on mount (via `lib/auth-context.tsx`); unauthenticated visitors are
redirected to `/login`, and non-admins see a forbidden message under
`/admin/*`. All `localStorage` access is guarded and data fetching happens
in `useEffect`, so `next build` prerendering never touches browser APIs.
