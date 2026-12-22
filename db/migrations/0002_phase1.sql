-- Omeluvo Zone — 0002_phase1.sql
-- Phase 1: Postgres store, Minecraft template seed, server env/allocation.
-- Idempotent / safe to re-run (IF NOT EXISTS + ON CONFLICT upserts).

-- Sessions: Phase 0 API revokes sessions; 0001 had no revoked marker.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS revoked_at timestamptz;

-- Servers: resolved template env vars (JSON object of strings) so the agent
-- can recreate the container exactly after a panel restart.
ALTER TABLE servers ADD COLUMN IF NOT EXISTS env jsonb NOT NULL DEFAULT '{}'::jsonb;
-- Denormalised host port/protocol for the primary allocation (the canonical
-- row also lives in server_allocations; this keeps list queries join-light).
ALTER TABLE servers ADD COLUMN IF NOT EXISTS allocation_port integer
    CHECK (allocation_port BETWEEN 1 AND 65535);
ALTER TABLE servers ADD COLUMN IF NOT EXISTS allocation_protocol text NOT NULL DEFAULT 'tcp'
    CHECK (allocation_protocol IN ('tcp', 'udp'));

CREATE INDEX IF NOT EXISTS idx_servers_node_port ON servers (node_id, allocation_port);

-- Seed: Minecraft (Java) template — itzg/minecraft-server.
-- EULA=TRUE accepts the Minecraft EULA (required by the image), TYPE picks
-- the flavour, MEMORY (set by the agent from the server limit) sizes the JVM
-- heap, /data is the persistent volume, 25565/tcp is the game port.
INSERT INTO templates (id, slug, name, description, docker_image, default_port)
VALUES (
    '00000000-0000-4000-8000-000000000001',
    'minecraft-java',
    'Minecraft (Java)',
    'Minecraft Java Edition server (itzg/minecraft-server). Vanilla/Paper/Spigot via TYPE.',
    'itzg/minecraft-server:latest',
    25565
)
ON CONFLICT (slug) DO UPDATE SET
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    docker_image = EXCLUDED.docker_image,
    default_port = EXCLUDED.default_port,
    updated_at = now();

INSERT INTO template_variables (template_id, key, label, default_value, rules)
VALUES
    ('00000000-0000-4000-8000-000000000001', 'EULA',        'Accept Minecraft EULA',              'TRUE',    'required'),
    ('00000000-0000-4000-8000-000000000001', 'TYPE',        'Server type (VANILLA, PAPER, SPIGOT)', 'PAPER', ''),
    ('00000000-0000-4000-8000-000000000001', 'VERSION',     'Minecraft version',                  'LATEST',  ''),
    ('00000000-0000-4000-8000-000000000001', 'MOTD',        'Message of the day',                 'A Minecraft Server on Omeluvo Zone', ''),
    ('00000000-0000-4000-8000-000000000001', 'MAX_PLAYERS', 'Max players',                        '20',      ''),
    ('00000000-0000-4000-8000-000000000001', 'DIFFICULTY',  'Difficulty',                         'normal',  ''),
    ('00000000-0000-4000-8000-000000000001', 'MODE',        'Game mode',                          'survival','')
ON CONFLICT (template_id, key) DO UPDATE SET
    label = EXCLUDED.label,
    default_value = EXCLUDED.default_value,
    rules = EXCLUDED.rules;
