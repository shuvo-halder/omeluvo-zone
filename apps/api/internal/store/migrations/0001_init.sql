-- Omeluvo Zone — 0001_init.sql
-- Full PostgreSQL 16 schema for the BYOS freemium panel.
-- Phase 0 API runs on an in-memory store; this schema is ready for the
-- Phase 1 Postgres store swap. Safe to re-run: CREATE ... IF NOT EXISTS
-- everywhere and plan seeds use ON CONFLICT DO NOTHING.
--
-- Conventions:
--   * Primary keys are UUIDs (gen_random_uuid via pgcrypto).
--   * Tokens / API keys / passwords are stored HASHED only (*_hash columns).
--     The raw value is shown once and never persisted.
--   * Money is stored in minor units (amount_minor): cents for USD,
--     paisa for BDT. Never floats.
--   * The panel NEVER stores a customer's VPS root password. There is
--     deliberately no column for it anywhere in this schema.
--   * Timestamps are timestamptz, defaulting to now().

CREATE EXTENSION IF NOT EXISTS pgcrypto;
-- citext gives case-insensitive email uniqueness without lower() indexes.
CREATE EXTENSION IF NOT EXISTS citext;

-- ---------------------------------------------------------------------------
-- Plans (freemium tiers). Seeded below; prices are DRAFTS.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS plans (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug             text NOT NULL UNIQUE,          -- free | pro | team
    name             text NOT NULL,
    node_limit       integer NOT NULL CHECK (node_limit >= 0),
    server_limit     integer NOT NULL CHECK (server_limit >= 0),
    subuser_limit    integer NOT NULL CHECK (subuser_limit >= 0),
    backup_quota_mb  integer NOT NULL DEFAULT 0 CHECK (backup_quota_mb >= 0),
    price_usd_cents  integer NOT NULL DEFAULT 0 CHECK (price_usd_cents >= 0),
    price_bdt_paisa  integer NOT NULL DEFAULT 0 CHECK (price_bdt_paisa >= 0),
    is_active        boolean NOT NULL DEFAULT true,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- Draft pricing: Pro $4.99 / 599 BDT, Team $12.99 / 1499 BDT (unapproved).
INSERT INTO plans (slug, name, node_limit, server_limit, subuser_limit,
                   backup_quota_mb, price_usd_cents, price_bdt_paisa)
VALUES
    ('free', 'Free', 1,  3,  2,  1024,  0,    0),
    ('pro',  'Pro',  3,  15, 10, 10240, 499,  59900),
    ('team', 'Team', 10, 50, 50, 51200, 1299, 149900)
ON CONFLICT (slug) DO NOTHING;

-- ---------------------------------------------------------------------------
-- Users & sessions
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS users (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email             citext NOT NULL UNIQUE,
    password_hash     text NOT NULL,                -- bcrypt/argon2, never plaintext
    name              text NOT NULL DEFAULT '',
    role              text NOT NULL DEFAULT 'customer'
                      CHECK (role IN ('customer', 'admin')),
    plan_id           uuid REFERENCES plans (id) ON DELETE SET NULL,
    email_verified_at timestamptz,                  -- NULL = unverified (enforced Phase 4)
    totp_secret       text,                         -- encrypted at rest in app layer; NULL = 2FA off
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_users_plan_id ON users (plan_id);
CREATE INDEX IF NOT EXISTS idx_users_role    ON users (role);

CREATE TABLE IF NOT EXISTS sessions (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    token_hash text NOT NULL UNIQUE,                -- SHA-256 of the raw session token
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    ip         inet,
    user_agent text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id    ON sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions (expires_at);

-- ---------------------------------------------------------------------------
-- Billing (Phase 3: bKash/Nagad BDT + Stripe USD; schema only for now)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS subscriptions (
    id                      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                 uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    plan_id                 uuid NOT NULL REFERENCES plans (id) ON DELETE RESTRICT,
    status                  text NOT NULL DEFAULT 'trialing'
                            CHECK (status IN ('trialing', 'active', 'past_due', 'canceled', 'expired')),
    gateway                 text NOT NULL DEFAULT 'manual'
                            CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual')),
    currency                text NOT NULL DEFAULT 'BDT'
                            CHECK (currency IN ('BDT', 'USD')),
    gateway_customer_id     text,
    gateway_subscription_id text,
    current_period_start    timestamptz,
    current_period_end      timestamptz,
    cancel_at_period_end    boolean NOT NULL DEFAULT false,
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_subscriptions_user_id ON subscriptions (user_id);
CREATE INDEX IF NOT EXISTS idx_subscriptions_plan_id ON subscriptions (plan_id);
CREATE INDEX IF NOT EXISTS idx_subscriptions_status  ON subscriptions (status);

CREATE TABLE IF NOT EXISTS invoices (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id            uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    subscription_id    uuid REFERENCES subscriptions (id) ON DELETE SET NULL,
    amount_minor       integer NOT NULL CHECK (amount_minor >= 0),  -- cents (USD) / paisa (BDT)
    currency           text NOT NULL CHECK (currency IN ('BDT', 'USD')),
    status             text NOT NULL DEFAULT 'draft'
                       CHECK (status IN ('draft', 'open', 'paid', 'failed', 'refunded', 'void')),
    gateway            text CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual')),
    gateway_invoice_id text,
    due_at             timestamptz,
    paid_at            timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_invoices_user_id         ON invoices (user_id);
CREATE INDEX IF NOT EXISTS idx_invoices_subscription_id ON invoices (subscription_id);
CREATE INDEX IF NOT EXISTS idx_invoices_status          ON invoices (status);

CREATE TABLE IF NOT EXISTS payments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    invoice_id     uuid NOT NULL REFERENCES invoices (id) ON DELETE RESTRICT,
    user_id        uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    gateway        text NOT NULL CHECK (gateway IN ('bkash', 'nagad', 'stripe', 'manual')),
    currency       text NOT NULL CHECK (currency IN ('BDT', 'USD')),
    amount_minor   integer NOT NULL CHECK (amount_minor >= 0),
    status         text NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'paid', 'failed', 'refunded')),
    gateway_txn_id text UNIQUE,                     -- gateway transaction id; NULL until known
    raw_payload    jsonb NOT NULL DEFAULT '{}'::jsonb,  -- webhook payload, for audit/replay
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payments_invoice_id ON payments (invoice_id);
CREATE INDEX IF NOT EXISTS idx_payments_user_id    ON payments (user_id);
CREATE INDEX IF NOT EXISTS idx_payments_status     ON payments (status);

-- ---------------------------------------------------------------------------
-- Nodes (customer VPSs running the agent) & join tokens
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS nodes (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id          uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name              text NOT NULL,
    status            text NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'online', 'offline', 'suspended')),
    hostname          text NOT NULL DEFAULT '',
    os                text NOT NULL DEFAULT '',
    arch              text NOT NULL DEFAULT '',
    agent_version     text NOT NULL DEFAULT '',
    agent_token_hash  text UNIQUE,                  -- hashed long-lived agent credential
    capacity          jsonb NOT NULL DEFAULT '{}'::jsonb,  -- agent-reported capacity detail
    cpu_cores         integer NOT NULL DEFAULT 0 CHECK (cpu_cores >= 0),
    memory_mb         integer NOT NULL DEFAULT 0 CHECK (memory_mb >= 0),
    disk_mb           integer NOT NULL DEFAULT 0 CHECK (disk_mb >= 0),
    last_heartbeat_at timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_nodes_owner_id ON nodes (owner_id);
CREATE INDEX IF NOT EXISTS idx_nodes_status   ON nodes (status);

CREATE TABLE IF NOT EXISTS node_join_tokens (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_name  text NOT NULL DEFAULT '',
    token_hash text NOT NULL UNIQUE,                -- one-time; raw token shown once
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,                         -- set when the agent joins
    created_ip inet,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_node_join_tokens_user_id    ON node_join_tokens (user_id);
CREATE INDEX IF NOT EXISTS idx_node_join_tokens_expires_at ON node_join_tokens (expires_at);

-- ---------------------------------------------------------------------------
-- Templates (server types: Minecraft, etc.) & their variables
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS templates (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug            text NOT NULL UNIQUE,           -- e.g. minecraft-java
    name            text NOT NULL,
    description     text NOT NULL DEFAULT '',
    docker_image    text NOT NULL,
    startup_command text NOT NULL DEFAULT '',
    install_script  text NOT NULL DEFAULT '',
    default_port    integer CHECK (default_port BETWEEN 1 AND 65535),
    plan_min_slug   text,                           -- minimum plan slug, NULL = all plans
    is_public       boolean NOT NULL DEFAULT true,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS template_variables (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    template_id   uuid NOT NULL REFERENCES templates (id) ON DELETE CASCADE,
    key           text NOT NULL,                    -- env var name, e.g. SERVER_JARFILE
    label         text NOT NULL DEFAULT '',
    default_value text NOT NULL DEFAULT '',
    is_secret     boolean NOT NULL DEFAULT false,   -- mask in UI / logs
    rules         text NOT NULL DEFAULT '',         -- validation rules, e.g. required|string|max:64
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (template_id, key)
);
CREATE INDEX IF NOT EXISTS idx_template_variables_template_id ON template_variables (template_id);

-- ---------------------------------------------------------------------------
-- Servers, allocations, subusers
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS servers (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id              uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id               uuid NOT NULL REFERENCES nodes (id) ON DELETE RESTRICT,
    template_id           uuid NOT NULL REFERENCES templates (id) ON DELETE RESTRICT,
    name                  text NOT NULL,
    status                text NOT NULL DEFAULT 'installing'
                          CHECK (status IN ('installing', 'starting', 'online',
                                            'stopping', 'offline', 'suspended', 'error')),
    cpu_limit             integer NOT NULL DEFAULT 100 CHECK (cpu_limit >= 0),  -- percent of one core
    memory_mb             integer NOT NULL DEFAULT 1024 CHECK (memory_mb >= 0),
    disk_mb               integer NOT NULL DEFAULT 5120 CHECK (disk_mb >= 0),
    container_id          text NOT NULL DEFAULT '', -- Docker container id on the node
    primary_allocation_id uuid,                     -- FK added below (allocations reference servers)
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_servers_owner_id    ON servers (owner_id);
CREATE INDEX IF NOT EXISTS idx_servers_node_id     ON servers (node_id);
CREATE INDEX IF NOT EXISTS idx_servers_template_id ON servers (template_id);
CREATE INDEX IF NOT EXISTS idx_servers_status      ON servers (status);

CREATE TABLE IF NOT EXISTS server_allocations (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    node_id    uuid NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    server_id  uuid REFERENCES servers (id) ON DELETE SET NULL,  -- NULL = free allocation
    ip         inet NOT NULL,
    port       integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
    protocol   text NOT NULL DEFAULT 'tcp' CHECK (protocol IN ('tcp', 'udp')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (node_id, ip, port, protocol)
);
CREATE INDEX IF NOT EXISTS idx_server_allocations_node_id   ON server_allocations (node_id);
CREATE INDEX IF NOT EXISTS idx_server_allocations_server_id ON server_allocations (server_id);

-- Deferred FK: servers.primary_allocation_id -> server_allocations.id.
-- Guarded so re-running this migration does not error.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_servers_primary_allocation'
    ) THEN
        ALTER TABLE servers
            ADD CONSTRAINT fk_servers_primary_allocation
            FOREIGN KEY (primary_allocation_id)
            REFERENCES server_allocations (id) ON DELETE SET NULL;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS subusers (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id   uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    permissions jsonb NOT NULL DEFAULT '[]'::jsonb,  -- e.g. ["console.read","files.write"]
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (server_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_subusers_server_id ON subusers (server_id);
CREATE INDEX IF NOT EXISTS idx_subusers_user_id   ON subusers (user_id);

-- ---------------------------------------------------------------------------
-- Server extras: backups, databases, schedules
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS backups (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id  uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    name       text NOT NULL DEFAULT '',
    size_mb    integer NOT NULL DEFAULT 0 CHECK (size_mb >= 0),
    storage    text NOT NULL DEFAULT 'local' CHECK (storage IN ('local', 's3')),
    path       text NOT NULL DEFAULT '',            -- path/key on the node or in S3
    status     text NOT NULL DEFAULT 'pending'
               CHECK (status IN ('pending', 'running', 'completed', 'failed')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_backups_server_id ON backups (server_id);
CREATE INDEX IF NOT EXISTS idx_backups_status    ON backups (status);

CREATE TABLE IF NOT EXISTS databases (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id     uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    name          text NOT NULL,
    username      text NOT NULL,
    -- Store an ENCRYPTED password (app-layer envelope encryption), never
    -- plaintext: the panel must be able to show/reveal it to the owner.
    password_hash text NOT NULL,
    host          text NOT NULL DEFAULT '',
    port          integer NOT NULL DEFAULT 3306 CHECK (port BETWEEN 1 AND 65535),
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_databases_server_id ON databases (server_id);

CREATE TABLE IF NOT EXISTS schedules (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    server_id  uuid NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    cron       text NOT NULL,                       -- 5-field cron expression
    action     text NOT NULL,                       -- e.g. restart | backup | command
    payload    jsonb NOT NULL DEFAULT '{}'::jsonb,
    is_active  boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_schedules_server_id ON schedules (server_id);

-- ---------------------------------------------------------------------------
-- API keys, audit logs
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS api_keys (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL DEFAULT '',
    key_hash     text NOT NULL UNIQUE,              -- raw key shown once at creation
    scopes       jsonb NOT NULL DEFAULT '[]'::jsonb,
    last_used_at timestamptz,
    expires_at   timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_api_keys_user_id ON api_keys (user_id);

CREATE TABLE IF NOT EXISTS audit_logs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_id    uuid REFERENCES users (id) ON DELETE SET NULL,  -- NULL = system/agent
    action      text NOT NULL,                      -- e.g. node.join, server.create
    target_type text NOT NULL DEFAULT '',           -- e.g. node, server, user
    target_id   uuid,
    ip          inet,
    metadata    jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_id   ON audit_logs (actor_id);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_target     ON audit_logs (target_type, target_id);

-- ---------------------------------------------------------------------------
-- Support tickets, announcements, settings
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS tickets (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    subject    text NOT NULL,
    status     text NOT NULL DEFAULT 'open'
               CHECK (status IN ('open', 'pending', 'answered', 'closed')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_tickets_user_id ON tickets (user_id);
CREATE INDEX IF NOT EXISTS idx_tickets_status  ON tickets (status);

CREATE TABLE IF NOT EXISTS ticket_replies (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ticket_id  uuid NOT NULL REFERENCES tickets (id) ON DELETE CASCADE,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    body       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_ticket_replies_ticket_id ON ticket_replies (ticket_id);

CREATE TABLE IF NOT EXISTS announcements (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    title      text NOT NULL,
    body       text NOT NULL DEFAULT '',
    is_active  boolean NOT NULL DEFAULT true,
    starts_at  timestamptz,
    ends_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_announcements_is_active ON announcements (is_active);

CREATE TABLE IF NOT EXISTS settings (
    key        text PRIMARY KEY,                    -- e.g. site.name, billing.enabled
    value      jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at timestamptz NOT NULL DEFAULT now()
);
