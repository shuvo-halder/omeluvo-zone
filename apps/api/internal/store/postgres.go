package store

// PostgreSQL-backed Store (Phase 1). Selected when DATABASE_URL is set;
// otherwise the API falls back to MemoryStore for dev/tests.
//
// Migrations are embedded copies of db/migrations/*.sql (kept in sync by
// TestEmbeddedMigrationsMatchRepo) and applied idempotently at startup,
// tracked in schema_migrations. Plans/templates are seeded with upserts.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver "pgx"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// PostgresStore implements Store on PostgreSQL via database/sql + pgx.
type PostgresStore struct {
	db     *sql.DB
	logger *log.Logger
}

// OpenPostgres connects, pings, runs migrations and seeds plans/templates.
func OpenPostgres(databaseURL string, logger *log.Logger) (*PostgresStore, error) {
	if logger == nil {
		logger = log.Default()
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	db.SetMaxOpenConns(10)
	db.SetConnMaxLifetime(30 * time.Minute)
	s := &PostgresStore{db: db, logger: logger}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := db.Ping(); err == nil {
			break
		} else if time.Now().After(deadline) {
			return nil, fmt.Errorf("ping postgres: %w", err)
		}
		time.Sleep(time.Second)
	}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	if err := s.seed(); err != nil {
		return nil, err
	}
	return s, nil
}

// Close releases the connection pool.
func (s *PostgresStore) Close() error { return s.db.Close() }

// migrationAdvisoryLockKey serializes migration runs across API
// instances starting concurrently (audit #69).
const migrationAdvisoryLockKey int64 = 0x6f7a3639 // "oz69"

type migrationAction int

const (
	migrationApply migrationAction = iota
	migrationSkip
	migrationBackfillChecksum
	migrationChecksumMismatch
)

// decideMigration is the pure checksum policy (audit #69): an applied
// migration whose stored checksum differs from the embedded file is
// a hard failure (the file was edited after release); an applied
// migration with no checksum (database created before checksums
// existed) is backfilled with the current file checksum on first run
// instead of failing.
func decideMigration(applied bool, storedChecksum, fileChecksum string) migrationAction {
	if !applied {
		return migrationApply
	}
	if storedChecksum == "" {
		return migrationBackfillChecksum
	}
	if storedChecksum != fileChecksum {
		return migrationChecksumMismatch
	}
	return migrationSkip
}

func migrationChecksum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (s *PostgresStore) migrate() error {
	ctx := context.Background()
	// One dedicated connection holds the advisory lock for the whole
	// run; concurrent instances block here instead of racing DDL.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrationAdvisoryLockKey); err != nil {
		return fmt.Errorf("migration advisory lock: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, migrationAdvisoryLockKey)
	}()
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now(),
		checksum text NOT NULL DEFAULT '')`); err != nil {
		return fmt.Errorf("schema_migrations: %w", err)
	}
	// Databases created before checksums: add the column (existing
	// rows backfill below, they do not fail verification).
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum text NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("schema_migrations checksum column: %w", err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		body, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		checksum := migrationChecksum(body)
		var stored string
		err = conn.QueryRowContext(ctx,
			`SELECT checksum FROM schema_migrations WHERE name=$1`, name).Scan(&stored)
		applied := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		switch decideMigration(applied, stored, checksum) {
		case migrationSkip:
			continue
		case migrationBackfillChecksum:
			if _, err := conn.ExecContext(ctx,
				`UPDATE schema_migrations SET checksum=$2 WHERE name=$1`, name, checksum); err != nil {
				return fmt.Errorf("backfill checksum %s: %w", name, err)
			}
			s.logger.Printf("backfilled checksum for already-applied migration %s", name)
			continue
		case migrationChecksumMismatch:
			return fmt.Errorf("migration %s checksum mismatch: database has %s, embedded file has %s; "+
				"an applied migration was modified after release — restore the original file or repair schema_migrations manually",
				name, stored, checksum)
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations(name, checksum) VALUES($1,$2)`, name, checksum); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		s.logger.Printf("applied migration %s", name)
	}
	return nil
}

// seed upserts plans and templates idempotently (safe on every boot).
func (s *PostgresStore) seed() error {
	for _, p := range SeedPlans() {
		// DO NOTHING: admin plan edits (Phase 4 CRUD) must survive restarts.
		if _, err := s.db.Exec(`INSERT INTO plans(slug,name,node_limit,server_limit,subuser_limit,backup_limit,price_usd_cents,price_bdt_paisa)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT(slug) DO NOTHING`,
			p.Slug, p.Name, p.NodeLimit, p.ServerLimit, p.SubuserLimit, p.BackupLimit, p.PriceUSDCents, p.PriceBDTPaisa); err != nil {
			return fmt.Errorf("seed plan %s: %w", p.Slug, err)
		}
	}
	for _, t := range SeedTemplates() {
		stackJSON, _ := json.Marshal(t.Stack)
		if _, err := s.db.Exec(`INSERT INTO templates(id,slug,name,description,docker_image,startup_command,default_port,
			category,is_public,needs_domain,default_memory_mb,stack)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
			ON CONFLICT(slug) DO UPDATE SET name=EXCLUDED.name,description=EXCLUDED.description,
			docker_image=EXCLUDED.docker_image,default_port=EXCLUDED.default_port,
			category=EXCLUDED.category,needs_domain=EXCLUDED.needs_domain,
			default_memory_mb=EXCLUDED.default_memory_mb,stack=EXCLUDED.stack,updated_at=now()`,
			t.ID, t.Slug, t.Name, t.Description, t.DockerImage, t.StartupCommand, t.DefaultPort,
			t.Category, t.Active, t.NeedsDomain, t.DefaultMemoryMB, stackJSON); err != nil {
			return fmt.Errorf("seed template %s: %w", t.Slug, err)
		}
		for _, v := range t.Variables {
			if _, err := s.db.Exec(`INSERT INTO template_variables(template_id,key,label,default_value,is_secret,rules,is_generated)
				VALUES($1,$2,$3,$4,$5,$6,$7)
				ON CONFLICT(template_id,key) DO UPDATE SET label=EXCLUDED.label,
				default_value=EXCLUDED.default_value,is_secret=EXCLUDED.is_secret,rules=EXCLUDED.rules,
				is_generated=EXCLUDED.is_generated`,
				t.ID, v.Key, v.Label, v.DefaultValue, v.IsSecret, v.Rules, v.Generated); err != nil {
				return fmt.Errorf("seed template variable %s: %w", v.Key, err)
			}
		}
	}
	return nil
}

func (s *PostgresStore) logErr(op string, err error) {
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.logger.Printf("postgres %s: %v", op, err)
	}
}

// --- Plans -----------------------------------------------------------------

func (s *PostgresStore) Plans() []Plan {
	rows, err := s.db.Query(`SELECT slug,name,node_limit,server_limit,subuser_limit,backup_limit,price_usd_cents,price_bdt_paisa,is_active
		FROM plans WHERE is_active ORDER BY price_usd_cents, slug`)
	if err != nil {
		s.logErr("Plans", err)
		return nil
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		var p Plan
		if err := rows.Scan(&p.Slug, &p.Name, &p.NodeLimit, &p.ServerLimit, &p.SubuserLimit, &p.BackupLimit, &p.PriceUSDCents, &p.PriceBDTPaisa, &p.IsActive); err == nil {
			out = append(out, p)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("Plans", err)
	}
	return out
}

func (s *PostgresStore) PlanBySlug(slug string) (Plan, bool) {
	var p Plan
	err := s.db.QueryRow(`SELECT slug,name,node_limit,server_limit,subuser_limit,backup_limit,price_usd_cents,price_bdt_paisa,is_active
		FROM plans WHERE slug=$1`, slug).
		Scan(&p.Slug, &p.Name, &p.NodeLimit, &p.ServerLimit, &p.SubuserLimit, &p.BackupLimit, &p.PriceUSDCents, &p.PriceBDTPaisa, &p.IsActive)
	if err != nil {
		s.logErr("PlanBySlug", err)
		return Plan{}, false
	}
	return p, true
}

// --- Users -----------------------------------------------------------------

const userCols = `u.id::text,u.email::text,u.name,u.password_hash,u.role,COALESCE(p.slug,'free'),u.created_at,u.suspended_at,u.suspension_reason,u.email_verified_at,COALESCE(u.totp_secret,''),u.totp_enabled,u.totp_last_used_step,u.recovery_code_hashes`
const userJoin = `FROM users u LEFT JOIN plans p ON p.id=u.plan_id`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var suspendedAt, verifiedAt sql.NullTime
	var recoveryJSON []byte
	err := row.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.Role, &u.PlanSlug, &u.CreatedAt, &suspendedAt, &u.SuspensionReason, &verifiedAt, &u.TOTPSecret, &u.TOTPEnabled, &u.TOTPLastUsedStep, &recoveryJSON)
	if suspendedAt.Valid {
		u.SuspendedAt = &suspendedAt.Time
	}
	if verifiedAt.Valid {
		u.EmailVerifiedAt = &verifiedAt.Time
	}
	_ = json.Unmarshal(recoveryJSON, &u.RecoveryCodeHashes)
	return u, err
}

func (s *PostgresStore) CreateUser(u User) error {
	recoveryJSON, _ := json.Marshal(u.RecoveryCodeHashes)
	if u.RecoveryCodeHashes == nil {
		recoveryJSON = []byte("[]")
	}
	_, err := s.db.Exec(`INSERT INTO users(id,email,password_hash,name,role,plan_id,created_at,email_verified_at,totp_secret,totp_enabled,recovery_code_hashes)
		VALUES($1,$2,$3,$4,$5,(SELECT id FROM plans WHERE slug=$6),$7,$8,NULLIF($9,''),$10,$11)`,
		u.ID, u.Email, u.PasswordHash, u.Name, u.Role, u.PlanSlug, u.CreatedAt, u.EmailVerifiedAt, u.TOTPSecret, u.TOTPEnabled, recoveryJSON)
	if err != nil {
		if strings.Contains(err.Error(), "users_email_key") || strings.Contains(err.Error(), "duplicate key") {
			return ErrEmailTaken
		}
		return err
	}
	return nil
}

func (s *PostgresStore) UserByEmail(email string) (User, bool) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` `+userJoin+` WHERE u.email=$1`, email))
	if err != nil {
		s.logErr("UserByEmail", err)
		return User{}, false
	}
	return u, true
}

func (s *PostgresStore) UserByID(id string) (User, bool) {
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` `+userJoin+` WHERE u.id=$1`, id))
	if err != nil {
		s.logErr("UserByID", err)
		return User{}, false
	}
	return u, true
}

func (s *PostgresStore) ListUsers() []User {
	rows, err := s.db.Query(`SELECT ` + userCols + ` ` + userJoin + ` ORDER BY u.created_at`)
	if err != nil {
		s.logErr("ListUsers", err)
		return nil
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		if u, err := scanUser(rows); err == nil {
			out = append(out, u)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListUsers", err)
	}
	return out
}

// --- Sessions --------------------------------------------------------------

func (s *PostgresStore) CreateSession(sess Session) error {
	_, err := s.db.Exec(`INSERT INTO sessions(id,token_hash,user_id,expires_at,created_at,ip,user_agent)
		VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::inet,$7)`,
		sess.ID, sess.TokenHash, sess.UserID, sess.ExpiresAt, sess.CreatedAt, sess.IP, sess.UserAgent)
	return err
}

func (s *PostgresStore) SessionByTokenHash(hash string) (Session, bool) {
	var sess Session
	var revokedAt sql.NullTime
	err := s.db.QueryRow(`SELECT id::text,user_id::text,token_hash,created_at,expires_at,revoked_at,
		COALESCE(host(ip),''),user_agent
		FROM sessions WHERE token_hash=$1`, hash).
		Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.CreatedAt, &sess.ExpiresAt, &revokedAt, &sess.IP, &sess.UserAgent)
	if err != nil {
		s.logErr("SessionByTokenHash", err)
		return Session{}, false
	}
	sess.Revoked = revokedAt.Valid
	return sess, true
}

func (s *PostgresStore) RevokeSessionByTokenHash(hash string) error {
	res, err := s.db.Exec(`UPDATE sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL`, hash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Nodes -----------------------------------------------------------------

const nodeCols = `id::text,owner_id::text,name,status,hostname,os,arch,agent_version,
	COALESCE(agent_token_hash,''),cpu_cores,memory_mb,disk_mb,last_heartbeat_at,created_at,public_ip,
	cert_serial,cert_expires_at,host_tools_enabled`

func scanNode(row interface{ Scan(...any) error }) (Node, error) {
	var n Node
	var hb, certExp sql.NullTime
	err := row.Scan(&n.ID, &n.OwnerID, &n.Name, &n.Status, &n.Hostname, &n.OS, &n.Arch,
		&n.AgentVersion, &n.AgentTokenHash, &n.Capacity.CPUCores, &n.Capacity.MemoryMB,
		&n.Capacity.DiskMB, &hb, &n.CreatedAt, &n.PublicIP, &n.CertSerial, &certExp, &n.HostToolsEnabled)
	if hb.Valid {
		n.LastHeartbeatAt = &hb.Time
	}
	if certExp.Valid {
		n.CertExpiresAt = &certExp.Time
	}
	return n, err
}

func (s *PostgresStore) CountNodesByOwner(ownerID string) int {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM nodes WHERE owner_id=$1`, ownerID).Scan(&n); err != nil {
		s.logErr("CountNodesByOwner", err)
	}
	return n
}

func (s *PostgresStore) ListNodesByOwner(ownerID string) []Node {
	rows, err := s.db.Query(`SELECT `+nodeCols+` FROM nodes WHERE owner_id=$1 ORDER BY created_at`, ownerID)
	if err != nil {
		s.logErr("ListNodesByOwner", err)
		return nil
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		if n, err := scanNode(rows); err == nil {
			out = append(out, n)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListNodesByOwner", err)
	}
	return out
}

func (s *PostgresStore) CreateNode(n Node) error {
	_, err := s.db.Exec(`INSERT INTO nodes(id,owner_id,name,status,hostname,os,arch,agent_version,
		agent_token_hash,cpu_cores,memory_mb,disk_mb,last_heartbeat_at,created_at,public_ip)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,NULLIF($9,''),$10,$11,$12,$13,$14,$15)`,
		n.ID, n.OwnerID, n.Name, n.Status, n.Hostname, n.OS, n.Arch, n.AgentVersion,
		n.AgentTokenHash, n.Capacity.CPUCores, n.Capacity.MemoryMB, n.Capacity.DiskMB,
		n.LastHeartbeatAt, n.CreatedAt, n.PublicIP)
	return err
}

func (s *PostgresStore) NodeByAgentTokenHash(hash string) (Node, bool) {
	if hash == "" {
		return Node{}, false // revoked nodes store NULL/empty hash
	}
	n, err := scanNode(s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE agent_token_hash=$1`, hash))
	if err != nil {
		s.logErr("NodeByAgentTokenHash", err)
		return Node{}, false
	}
	return n, true
}

func (s *PostgresStore) NodeByID(id string) (Node, bool) {
	n, err := scanNode(s.db.QueryRow(`SELECT `+nodeCols+` FROM nodes WHERE id=$1`, id))
	if err != nil {
		s.logErr("NodeByID", err)
		return Node{}, false
	}
	return n, true
}

func (s *PostgresStore) SetNodeStatus(nodeID, status string) error {
	res, err := s.db.Exec(`UPDATE nodes SET status=$2,updated_at=now() WHERE id=$1`, nodeID, status)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpdateNodeHeartbeat(nodeID, agentVersion string, capacity Capacity, now time.Time) error {
	res, err := s.db.Exec(`UPDATE nodes SET status='online',last_heartbeat_at=$2,updated_at=now(),
		agent_version=CASE WHEN $3<>'' THEN $3 ELSE agent_version END,
		cpu_cores=CASE WHEN $4>0 THEN $4 ELSE cpu_cores END,
		memory_mb=CASE WHEN $5>0 THEN $5 ELSE memory_mb END,
		disk_mb=CASE WHEN $6>0 THEN $6 ELSE disk_mb END
		WHERE id=$1`, nodeID, now, agentVersion, capacity.CPUCores, capacity.MemoryMB, capacity.DiskMB)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateNodeOS: see Store interface.
func (s *PostgresStore) UpdateNodeOS(nodeID, hostname, osName, arch string) error {
	res, err := s.db.Exec(`UPDATE nodes SET updated_at=now(),
		hostname=CASE WHEN $2<>'' THEN $2 ELSE hostname END,
		os=CASE WHEN $3<>'' THEN $3 ELSE os END,
		arch=CASE WHEN $4<>'' THEN $4 ELSE arch END
		WHERE id=$1`, nodeID, hostname, osName, arch)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Join tokens -----------------------------------------------------------

func (s *PostgresStore) CreateJoinToken(t JoinToken) error {
	_, err := s.db.Exec(`INSERT INTO node_join_tokens(id,user_id,node_name,token_hash,expires_at,created_at)
		VALUES($1,$2,$3,$4,$5,$6)`, t.ID, t.OwnerID, t.NodeName, t.TokenHash, t.ExpiresAt, t.CreatedAt)
	return err
}

func (s *PostgresStore) ConsumeJoinToken(tokenHash string, now time.Time) (JoinToken, error) {
	var t JoinToken
	err := s.db.QueryRow(`UPDATE node_join_tokens SET used_at=$2
		WHERE token_hash=$1 AND used_at IS NULL AND expires_at>$2
		RETURNING id::text,user_id::text,node_name,token_hash,created_at,expires_at,used_at`,
		tokenHash, now).Scan(&t.ID, &t.OwnerID, &t.NodeName, &t.TokenHash, &t.CreatedAt, &t.ExpiresAt, &t.UsedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JoinToken{}, ErrInvalidJoinToken
		}
		return JoinToken{}, err
	}
	return t, nil
}

// RegisterNodeFromJoinToken: see Store interface. One transaction:
// lock the token row, lock the owner row (serializes registrations and
// plan changes for that owner), re-check suspension + node limit, then
// consume + insert. Limit/suspension rejection rolls back, so the token
// is not burned.
func (s *PostgresStore) RegisterNodeFromJoinToken(tokenHash string, now time.Time, node Node) (JoinToken, Plan, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return JoinToken{}, Plan{}, err
	}
	defer tx.Rollback() //nolint:errcheck
	var t JoinToken
	err = tx.QueryRow(`SELECT id::text,user_id::text,node_name,token_hash,created_at,expires_at,used_at
		FROM node_join_tokens WHERE token_hash=$1 FOR UPDATE`, tokenHash).
		Scan(&t.ID, &t.OwnerID, &t.NodeName, &t.TokenHash, &t.CreatedAt, &t.ExpiresAt, &t.UsedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JoinToken{}, Plan{}, ErrInvalidJoinToken
		}
		return JoinToken{}, Plan{}, err
	}
	if t.UsedAt != nil || !now.Before(t.ExpiresAt) {
		return JoinToken{}, Plan{}, ErrInvalidJoinToken
	}
	var suspendedAt sql.NullTime
	plan := Plan{Slug: "free", Name: "Free", NodeLimit: 1}
	err = tx.QueryRow(`SELECT u.suspended_at,
			COALESCE(p.slug,'free'), COALESCE(p.name,'Free'),
			COALESCE(p.node_limit,(SELECT node_limit FROM plans WHERE slug='free'),1)
		FROM users u LEFT JOIN plans p ON p.id=u.plan_id
		WHERE u.id=$1 FOR UPDATE OF u`, t.OwnerID).
		Scan(&suspendedAt, &plan.Slug, &plan.Name, &plan.NodeLimit)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JoinToken{}, Plan{}, ErrInvalidJoinToken
		}
		return JoinToken{}, Plan{}, err
	}
	if suspendedAt.Valid {
		return t, plan, ErrAccountSuspended
	}
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM nodes WHERE owner_id=$1`, t.OwnerID).Scan(&count); err != nil {
		return JoinToken{}, Plan{}, err
	}
	if count >= plan.NodeLimit {
		return t, plan, ErrPlanLimitExceeded
	}
	if _, err := tx.Exec(`UPDATE node_join_tokens SET used_at=$2 WHERE id=$1`, t.ID, now); err != nil {
		return JoinToken{}, Plan{}, err
	}
	node.OwnerID = t.OwnerID
	node.Name = t.NodeName
	if _, err := tx.Exec(`INSERT INTO nodes(id,owner_id,name,status,hostname,os,arch,agent_version,
		agent_token_hash,cpu_cores,memory_mb,disk_mb,last_heartbeat_at,created_at,public_ip)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,NULLIF($9,''),$10,$11,$12,$13,$14,$15)`,
		node.ID, node.OwnerID, node.Name, node.Status, node.Hostname, node.OS, node.Arch, node.AgentVersion,
		node.AgentTokenHash, node.Capacity.CPUCores, node.Capacity.MemoryMB, node.Capacity.DiskMB,
		node.LastHeartbeatAt, node.CreatedAt, node.PublicIP); err != nil {
		return JoinToken{}, Plan{}, err
	}
	if err := tx.Commit(); err != nil {
		return JoinToken{}, Plan{}, err
	}
	used := now
	t.UsedAt = &used
	return t, plan, nil
}

// --- Templates -------------------------------------------------------------

func (s *PostgresStore) loadVariables(t *Template) {
	rows, err := s.db.Query(`SELECT key,label,default_value,is_secret,rules,is_generated
		FROM template_variables WHERE template_id=$1 ORDER BY key`, t.ID)
	if err != nil {
		s.logErr("loadVariables", err)
		return
	}
	defer rows.Close()
	t.Variables = []TemplateVariable{}
	for rows.Next() {
		var v TemplateVariable
		if err := rows.Scan(&v.Key, &v.Label, &v.DefaultValue, &v.IsSecret, &v.Rules, &v.Generated); err == nil {
			t.Variables = append(t.Variables, v)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("loadVariables", err)
	}
}

const templateCols = `id::text,slug,name,description,docker_image,startup_command,COALESCE(default_port,0),category,is_public,needs_domain,default_memory_mb,stack`

func scanTemplate(row interface{ Scan(...any) error }) (Template, error) {
	var t Template
	var stackJSON []byte
	err := row.Scan(&t.ID, &t.Slug, &t.Name, &t.Description, &t.DockerImage, &t.StartupCommand, &t.DefaultPort,
		&t.Category, &t.Active, &t.NeedsDomain, &t.DefaultMemoryMB, &stackJSON)
	if err == nil && len(stackJSON) > 0 {
		_ = json.Unmarshal(stackJSON, &t.Stack)
	}
	return t, err
}

func (s *PostgresStore) ListTemplates() []Template {
	rows, err := s.db.Query(`SELECT ` + templateCols + ` FROM templates WHERE is_public ORDER BY name`)
	if err != nil {
		s.logErr("ListTemplates", err)
		return nil
	}
	var out []Template
	for rows.Next() {
		if t, err := scanTemplate(rows); err == nil {
			out = append(out, t)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListTemplates", err)
	}
	rows.Close()
	for i := range out {
		s.loadVariables(&out[i])
	}
	return out
}

func (s *PostgresStore) TemplateBySlug(slug string) (Template, bool) {
	t, err := scanTemplate(s.db.QueryRow(`SELECT `+templateCols+` FROM templates WHERE slug=$1`, slug))
	if err != nil {
		s.logErr("TemplateBySlug", err)
		return Template{}, false
	}
	s.loadVariables(&t)
	return t, true
}

func (s *PostgresStore) TemplateByID(id string) (Template, bool) {
	t, err := scanTemplate(s.db.QueryRow(`SELECT `+templateCols+` FROM templates WHERE id=$1`, id))
	if err != nil {
		s.logErr("TemplateByID", err)
		return Template{}, false
	}
	s.loadVariables(&t)
	return t, true
}

// --- Servers ---------------------------------------------------------------

const serverCols = `sv.id::text,sv.owner_id::text,sv.node_id::text,sv.template_id::text,t.slug,
	sv.name,sv.status,sv.container_id,sv.memory_mb,sv.cpu_limit,sv.disk_mb,
	COALESCE(sv.allocation_port,0),sv.allocation_protocol,sv.env,sv.created_at,sv.updated_at,sv.stack,sv.secrets,sv.public_port,
	sv.git_repo_url,sv.git_branch,sv.git_build_command,sv.git_start_command,sv.git_port,sv.status_reason,sv.git_token_enc`
const serverJoin = `FROM servers sv JOIN templates t ON t.id=sv.template_id`

func scanServer(row interface{ Scan(...any) error }) (Server, error) {
	var srv Server
	var envJSON, stackJSON, secretsJSON []byte
	err := row.Scan(&srv.ID, &srv.OwnerID, &srv.NodeID, &srv.TemplateID, &srv.TemplateSlug,
		&srv.Name, &srv.Status, &srv.ContainerID, &srv.MemoryMB, &srv.CPULimit, &srv.DiskMB,
		&srv.Port, &srv.Protocol, &envJSON, &srv.CreatedAt, &srv.UpdatedAt,
		&stackJSON, &secretsJSON, &srv.PublicPort,
		&srv.GitRepoURL, &srv.GitBranch, &srv.GitBuildCommand, &srv.GitStartCommand,
		&srv.GitPort, &srv.StatusReason, &srv.GitTokenEnc)
	if err == nil {
		srv.Env = map[string]string{}
		_ = json.Unmarshal(envJSON, &srv.Env)
		_ = json.Unmarshal(stackJSON, &srv.Stack)
		srv.Secrets = map[string]string{}
		_ = json.Unmarshal(secretsJSON, &srv.Secrets)
	}
	return srv, err
}

func (s *PostgresStore) CreateServer(srv Server) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := insertServerTx(tx, srv); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateServerWithinLimit: lock the owner row (serializes app creation
// and plan changes for that owner), count, then insert — concurrent
// creates cannot race past the plan server limit.
func (s *PostgresStore) CreateServerWithinLimit(srv Server, limit int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var ownerID string
	if err := tx.QueryRow(`SELECT id::text FROM users WHERE id=$1 FOR UPDATE`, srv.OwnerID).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM servers WHERE owner_id=$1`, srv.OwnerID).Scan(&count); err != nil {
		return err
	}
	if count >= limit {
		return ErrPlanLimitExceeded
	}
	if err := insertServerTx(tx, srv); err != nil {
		return err
	}
	return tx.Commit()
}

func insertServerTx(tx *sql.Tx, srv Server) error {
	envJSON, _ := json.Marshal(srv.Env)
	stackJSON, _ := json.Marshal(srv.Stack)
	secretsJSON, _ := json.Marshal(srv.Secrets)
	if _, err := tx.Exec(`INSERT INTO servers(id,owner_id,node_id,template_id,name,status,cpu_limit,
		memory_mb,disk_mb,container_id,env,allocation_port,allocation_protocol,created_at,updated_at,
		stack,secrets,public_port,git_repo_url,git_branch,git_build_command,git_start_command,git_port,status_reason,git_token_enc)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,0),$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)`,
		srv.ID, srv.OwnerID, srv.NodeID, srv.TemplateID, srv.Name, srv.Status, srv.CPULimit,
		srv.MemoryMB, srv.DiskMB, srv.ContainerID, envJSON, srv.Port, srv.Protocol,
		srv.CreatedAt, srv.UpdatedAt, stackJSON, secretsJSON, srv.PublicPort,
		srv.GitRepoURL, srv.GitBranch, srv.GitBuildCommand, srv.GitStartCommand,
		srv.GitPort, srv.StatusReason, srv.GitTokenEnc); err != nil {
		return err
	}
	if srv.Port > 0 {
		var allocID string
		if err := tx.QueryRow(`INSERT INTO server_allocations(node_id,server_id,ip,port,protocol)
			VALUES($1,$2,'0.0.0.0',$3,$4) RETURNING id::text`,
			srv.NodeID, srv.ID, srv.Port, srv.Protocol).Scan(&allocID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE servers SET primary_allocation_id=$2 WHERE id=$1`, srv.ID, allocID); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) ServerByID(id string) (Server, bool) {
	srv, err := scanServer(s.db.QueryRow(`SELECT `+serverCols+` `+serverJoin+` WHERE sv.id=$1`, id))
	if err != nil {
		s.logErr("ServerByID", err)
		return Server{}, false
	}
	return srv, true
}

func (s *PostgresStore) listServers(where string, arg string) []Server {
	rows, err := s.db.Query(`SELECT `+serverCols+` `+serverJoin+` WHERE `+where+` ORDER BY sv.created_at`, arg)
	if err != nil {
		s.logErr("listServers", err)
		return nil
	}
	defer rows.Close()
	var out []Server
	for rows.Next() {
		if srv, err := scanServer(rows); err == nil {
			out = append(out, srv)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listServers", err)
	}
	return out
}

func (s *PostgresStore) ListServersByOwner(ownerID string) []Server {
	return s.listServers(`sv.owner_id=$1`, ownerID)
}

func (s *PostgresStore) ListServersByNode(nodeID string) []Server {
	return s.listServers(`sv.node_id=$1`, nodeID)
}

func (s *PostgresStore) CountServersByOwner(ownerID string) int {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM servers WHERE owner_id=$1`, ownerID).Scan(&n); err != nil {
		s.logErr("CountServersByOwner", err)
	}
	return n
}

func (s *PostgresStore) UsedPortsByNode(nodeID string) map[int]bool {
	used := map[int]bool{}
	rows, err := s.db.Query(`SELECT port FROM server_allocations WHERE node_id=$1`, nodeID)
	if err != nil {
		s.logErr("UsedPortsByNode", err)
		return used
	}
	defer rows.Close()
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err == nil {
			used[p] = true
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("UsedPortsByNode", err)
	}
	return used
}

func (s *PostgresStore) UpdateServerState(serverID, status, containerID string) error {
	res, err := s.db.Exec(`UPDATE servers SET
		status=CASE WHEN $2<>'' THEN $2 ELSE status END,
		container_id=CASE WHEN $3<>'' THEN $3 ELSE container_id END,
		updated_at=now() WHERE id=$1`, serverID, status, containerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) DeleteServer(serverID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.Exec(`UPDATE servers SET primary_allocation_id=NULL WHERE id=$1`, serverID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM server_allocations WHERE server_id=$1`, serverID); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM servers WHERE id=$1`, serverID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// --- Aggregates & audit ----------------------------------------------------

func (s *PostgresStore) Counts() (users, nodesTotal, nodesOnline, servers int) {
	err := s.db.QueryRow(`SELECT
		(SELECT count(*) FROM users),
		(SELECT count(*) FROM nodes),
		(SELECT count(*) FROM nodes WHERE status='online'),
		(SELECT count(*) FROM servers)`).Scan(&users, &nodesTotal, &nodesOnline, &servers)
	s.logErr("Counts", err)
	return users, nodesTotal, nodesOnline, servers
}

func (s *PostgresStore) AddAudit(e AuditEntry) {
	meta, _ := json.Marshal(map[string]string{"detail": e.Detail})
	var actor any
	if e.ActorID != "" {
		actor = e.ActorID
	}
	if _, err := s.db.Exec(`INSERT INTO audit_logs(id,actor_id,action,metadata,created_at)
		VALUES($1,$2,$3,$4,$5)`, e.ID, actor, e.Action, meta, e.CreatedAt); err != nil {
		s.logErr("AddAudit", err)
	}
}

func (s *PostgresStore) PruneAuditEntries(before time.Time) {
	_, err := s.db.Exec(`DELETE FROM audit_logs WHERE id IN (
		SELECT id FROM audit_logs WHERE created_at<$1 LIMIT 1000)`, before)
	s.logErr("PruneAuditEntries", err)
}

func (s *PostgresStore) AuditEntries() []AuditEntry {
	rows, err := s.db.Query(`SELECT id::text,COALESCE(actor_id::text,''),action,
		COALESCE(metadata->>'detail',''),created_at FROM audit_logs ORDER BY created_at DESC LIMIT 500`)
	if err != nil {
		s.logErr("AuditEntries", err)
		return nil
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.ActorID, &e.Action, &e.Detail, &e.CreatedAt); err == nil {
			out = append(out, e)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("AuditEntries", err)
	}
	return out
}

// --- Domains & app updates (Phase 2) ---------------------------------------

func (s *PostgresStore) CreateDomain(d Domain) error {
	_, err := s.db.Exec(`INSERT INTO domains(id,server_id,node_id,hostname,status,created_at)
		VALUES($1,$2,$3,$4,$5,$6)`, d.ID, d.ServerID, d.NodeID, d.Hostname, d.Status, d.CreatedAt)
	if err != nil && (strings.Contains(err.Error(), "domains_node_hostname") || strings.Contains(err.Error(), "duplicate key")) {
		return ErrDomainTaken
	}
	return err
}

func (s *PostgresStore) listDomains(where, arg string) []Domain {
	rows, err := s.db.Query(`SELECT id::text,server_id::text,node_id::text,hostname,status,created_at
		FROM domains WHERE `+where+` ORDER BY created_at`, arg)
	if err != nil {
		s.logErr("listDomains", err)
		return nil
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		var d Domain
		if err := rows.Scan(&d.ID, &d.ServerID, &d.NodeID, &d.Hostname, &d.Status, &d.CreatedAt); err == nil {
			out = append(out, d)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("listDomains", err)
	}
	return out
}

func (s *PostgresStore) ListDomainsByServer(serverID string) []Domain {
	return s.listDomains(`server_id=$1`, serverID)
}

func (s *PostgresStore) ListDomainsByNode(nodeID string) []Domain {
	return s.listDomains(`node_id=$1`, nodeID)
}

func (s *PostgresStore) DeleteDomain(serverID, hostname string) error {
	res, err := s.db.Exec(`DELETE FROM domains WHERE server_id=$1 AND hostname=$2`, serverID, hostname)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) SetDomainStatus(nodeID, hostname, status string) error {
	res, err := s.db.Exec(`UPDATE domains SET status=$3,updated_at=now() WHERE node_id=$1 AND hostname=$2`,
		nodeID, hostname, status)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpdateServerEnv(serverID string, env map[string]string) error {
	envJSON, _ := json.Marshal(env)
	res, err := s.db.Exec(`UPDATE servers SET env=$2,updated_at=now() WHERE id=$1`, serverID, envJSON)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) UpdateServerPort(serverID string, port int, public bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var nodeID string
	if err := tx.QueryRow(`SELECT node_id::text FROM servers WHERE id=$1`, serverID).Scan(&nodeID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(`UPDATE servers SET primary_allocation_id=NULL WHERE id=$1`, serverID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM server_allocations WHERE server_id=$1`, serverID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE servers SET allocation_port=NULLIF($2,0),public_port=$3,updated_at=now() WHERE id=$1`,
		serverID, port, public); err != nil {
		return err
	}
	if port > 0 {
		var allocID string
		if err := tx.QueryRow(`INSERT INTO server_allocations(node_id,server_id,ip,port,protocol)
			VALUES($1,$2,'0.0.0.0',$3,'tcp') RETURNING id::text`, nodeID, serverID, port).Scan(&allocID); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE servers SET primary_allocation_id=$2 WHERE id=$1`, serverID, allocID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *PostgresStore) UpdateNodePublicIP(nodeID, ip string) error {
	if ip == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE nodes SET public_ip=$2,updated_at=now() WHERE id=$1`, nodeID, ip)
	return err
}

// SetNodeHostTools flips the per-node host-tools opt-in (audit #12).
func (s *PostgresStore) SetNodeHostTools(nodeID string, enabled bool) error {
	res, err := s.db.Exec(`UPDATE nodes SET host_tools_enabled=$2,updated_at=now() WHERE id=$1`, nodeID, enabled)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
