-- 0008_team_members.sql (audit #11)
-- Account team members/subusers: one owner account grants another panel
-- account a role (admin/member/viewer) over all of the owner's VPS/apps.
-- Invites are hashed, single-use and expiring; the invitee must accept
-- while logged in with the invited email. The legacy per-server
-- `subusers` table from 0001 was never used by the API and is left as-is.
-- Idempotent: safe to re-run.

CREATE TABLE IF NOT EXISTS team_members (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       text NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_id, user_id),
    CHECK (owner_id <> user_id)
);
CREATE INDEX IF NOT EXISTS idx_team_members_owner_id ON team_members (owner_id);
CREATE INDEX IF NOT EXISTS idx_team_members_user_id  ON team_members (user_id);

CREATE TABLE IF NOT EXISTS team_invites (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email       text NOT NULL, -- invitee email, lowercased by the API
    role        text NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
    token_hash  text NOT NULL UNIQUE, -- SHA-256 of the invite token
    invited_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    expires_at  timestamptz NOT NULL,
    accepted_at timestamptz, -- NULL = pending; set once, token then dead
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_team_invites_owner_id ON team_invites (owner_id);
CREATE INDEX IF NOT EXISTS idx_team_invites_email    ON team_invites (lower(email));
