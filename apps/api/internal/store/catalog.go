package store

// Phase 2 one-click app catalog. A template is a small stack definition:
// one or more services (containers) on a per-app Docker network. Env values
// in a stack may contain placeholders resolved by the API when the spec is
// sent to the agent:
//
//	${SECRET:key}  generated per-app secret (stored on the server row)
//	${ENV:key}     user-editable variable value
//	${DOMAIN}      first attached domain ("" when none)
//	${APP_NAME}    app display name
//
// Secrets are generated server-side at create time, stored on the server
// record, returned to the owner once (database connection string), and
// never logged.

// VolumeDef is a named volume mounted into a service.
type VolumeDef struct {
	Name  string `json:"name"`
	Mount string `json:"mount"`
}

// ServiceDef is one container in a stack.
type ServiceDef struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Env           map[string]string `json:"env,omitempty"`
	Command       []string          `json:"command,omitempty"`
	Volumes       []VolumeDef       `json:"volumes,omitempty"`
	ContainerPort int               `json:"container_port,omitempty"`
	Main          bool              `json:"main,omitempty"`
	DependsOn     []string          `json:"depends_on,omitempty"`
}

// StackDefinition is the full container set of an app.
type StackDefinition struct {
	Services []ServiceDef `json:"services"`
}

// MainService returns the primary (web-facing) service, if any.
func (s StackDefinition) MainService() (ServiceDef, bool) {
	for _, svc := range s.Services {
		if svc.Main {
			return svc, true
		}
	}
	if len(s.Services) > 0 {
		return s.Services[0], true
	}
	return ServiceDef{}, false
}

// Template categories.
const (
	CategoryWebsite  = "website"
	CategoryApp      = "app"
	CategoryDatabase = "database"
	CategoryCustom   = "custom"
)

// Fixed template UUIDs so SQL seed (0003), Go seed and in-memory seed agree.
const (
	WordPressTemplateID   = "00000000-0000-4000-8000-000000000002"
	N8nTemplateID         = "00000000-0000-4000-8000-000000000003"
	NextcloudTemplateID   = "00000000-0000-4000-8000-000000000004"
	GhostTemplateID       = "00000000-0000-4000-8000-000000000005"
	UptimeKumaTemplateID  = "00000000-0000-4000-8000-000000000006"
	StaticSiteTemplateID  = "00000000-0000-4000-8000-000000000007"
	NodeAppTemplateID     = "00000000-0000-4000-8000-000000000008"
	MySQLTemplateID       = "00000000-0000-4000-8000-000000000009"
	PostgreSQLTemplateID  = "00000000-0000-4000-8000-000000000010"
	RedisTemplateID       = "00000000-0000-4000-8000-000000000011"
	CustomImageTemplateID = "00000000-0000-4000-8000-000000000012"
)

func secretVar(key, label string) TemplateVariable {
	return TemplateVariable{Key: key, Label: label, IsSecret: true, Generated: true, Rules: "generated"}
}

func userVar(key, label, def string) TemplateVariable {
	return TemplateVariable{Key: key, Label: label, DefaultValue: def}
}

// SeedTemplates returns the Phase 2 catalog plus the inactive historical
// Minecraft template (kept so Phase 1 server rows still resolve) and the
// hidden custom-image template backing user-supplied Docker images.
func SeedTemplates() []Template {
	return []Template{
		{
			ID: WordPressTemplateID, Slug: "wordpress", Name: "WordPress",
			Description: "WordPress website with its own MySQL database. Attach a domain for HTTPS.",
			Category:    CategoryWebsite, Active: true, NeedsDomain: true, DefaultMemoryMB: 1024,
			DockerImage: "wordpress:latest", DefaultPort: 80,
			Variables: []TemplateVariable{
				userVar("WORDPRESS_TABLE_PREFIX", "Table prefix", "wp_"),
				secretVar("db_password", "Database password"),
				secretVar("db_root_password", "Database root password"),
			},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "db", Image: "mysql:8", ContainerPort: 3306, Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/mysql"}},
					Env: map[string]string{
						"MYSQL_DATABASE": "wordpress", "MYSQL_USER": "wordpress",
						"MYSQL_PASSWORD": "${SECRET:db_password}", "MYSQL_ROOT_PASSWORD": "${SECRET:db_root_password}",
					}},
				{Name: "wordpress", Image: "wordpress:latest", Main: true, ContainerPort: 80,
					DependsOn: []string{"db"},
					Volumes:   []VolumeDef{{Name: "wp-content", Mount: "/var/www/html/wp-content"}},
					Env: map[string]string{
						"WORDPRESS_DB_HOST": "db:3306", "WORDPRESS_DB_NAME": "wordpress",
						"WORDPRESS_DB_USER": "wordpress", "WORDPRESS_DB_PASSWORD": "${SECRET:db_password}",
						"WORDPRESS_TABLE_PREFIX": "${ENV:WORDPRESS_TABLE_PREFIX}",
					}},
			}},
		},
		{
			ID: N8nTemplateID, Slug: "n8n", Name: "n8n",
			Description: "Workflow automation. Attach a domain so webhooks get a public HTTPS URL.",
			Category:    CategoryApp, Active: true, NeedsDomain: true, DefaultMemoryMB: 1024,
			DockerImage: "n8nio/n8n:latest", DefaultPort: 5678,
			Variables: []TemplateVariable{
				userVar("GENERIC_TIMEZONE", "Timezone", "Asia/Dhaka"),
				secretVar("encryption_key", "Encryption key"),
			},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "n8n", Image: "n8nio/n8n:latest", Main: true, ContainerPort: 5678,
					Volumes: []VolumeDef{{Name: "n8n-data", Mount: "/home/node/.n8n"}},
					Env: map[string]string{
						"N8N_HOST": "${DOMAIN}", "N8N_PORT": "5678", "N8N_PROTOCOL": "https",
						"WEBHOOK_URL": "https://${DOMAIN}/", "GENERIC_TIMEZONE": "${ENV:GENERIC_TIMEZONE}",
						"N8N_ENCRYPTION_KEY": "${SECRET:encryption_key}",
					}},
			}},
		},
		{
			ID: NextcloudTemplateID, Slug: "nextcloud", Name: "Nextcloud",
			Description: "Private file sync and sharing with its own PostgreSQL database.",
			Category:    CategoryApp, Active: true, NeedsDomain: true, DefaultMemoryMB: 1024,
			DockerImage: "nextcloud:latest", DefaultPort: 80,
			Variables: []TemplateVariable{
				userVar("NEXTCLOUD_ADMIN_USER", "Admin username", "admin"),
				secretVar("db_password", "Database password"),
				secretVar("admin_password", "Admin password"),
			},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "db", Image: "postgres:16", ContainerPort: 5432, Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/postgresql/data"}},
					Env: map[string]string{
						"POSTGRES_DB": "nextcloud", "POSTGRES_USER": "nextcloud",
						"POSTGRES_PASSWORD": "${SECRET:db_password}",
					}},
				{Name: "nextcloud", Image: "nextcloud:latest", Main: true, ContainerPort: 80,
					DependsOn: []string{"db"},
					Volumes:   []VolumeDef{{Name: "nextcloud-data", Mount: "/var/www/html"}},
					Env: map[string]string{
						"POSTGRES_HOST": "db", "POSTGRES_DB": "nextcloud", "POSTGRES_USER": "nextcloud",
						"POSTGRES_PASSWORD":         "${SECRET:db_password}",
						"NEXTCLOUD_ADMIN_USER":      "${ENV:NEXTCLOUD_ADMIN_USER}",
						"NEXTCLOUD_ADMIN_PASSWORD":  "${SECRET:admin_password}",
						"NEXTCLOUD_TRUSTED_DOMAINS": "${DOMAIN}",
					}},
			}},
		},
		{
			ID: GhostTemplateID, Slug: "ghost", Name: "Ghost",
			Description: "Ghost publishing platform with its own MySQL database. Attach a domain for HTTPS.",
			Category:    CategoryWebsite, Active: true, NeedsDomain: true, DefaultMemoryMB: 1024,
			DockerImage: "ghost:latest", DefaultPort: 2368,
			Variables: []TemplateVariable{secretVar("db_password", "Database password"), secretVar("db_root_password", "Database root password")},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "db", Image: "mysql:8", ContainerPort: 3306,
					Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/mysql"}},
					Env: map[string]string{
						"MYSQL_DATABASE": "ghost", "MYSQL_USER": "ghost",
						"MYSQL_PASSWORD": "${SECRET:db_password}", "MYSQL_ROOT_PASSWORD": "${SECRET:db_root_password}",
					}},
				{Name: "ghost", Image: "ghost:latest", Main: true, ContainerPort: 2368, DependsOn: []string{"db"},
					Volumes: []VolumeDef{{Name: "ghost-content", Mount: "/var/lib/ghost/content"}},
					Env: map[string]string{
						"url":              "https://${DOMAIN}",
						"database__client": "mysql", "database__connection__host": "db",
						"database__connection__user": "ghost", "database__connection__password": "${SECRET:db_password}",
						"database__connection__database": "ghost",
					}},
			}},
		},
		{
			ID: UptimeKumaTemplateID, Slug: "uptime-kuma", Name: "Uptime Kuma",
			Description: "Self-hosted uptime monitoring with status pages.",
			Category:    CategoryApp, Active: true, NeedsDomain: true, DefaultMemoryMB: 512,
			DockerImage: "louislam/uptime-kuma:latest", DefaultPort: 3001,
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "uptime-kuma", Image: "louislam/uptime-kuma:latest", Main: true, ContainerPort: 3001,
					Volumes: []VolumeDef{{Name: "kuma-data", Mount: "/app/data"}}},
			}},
		},
		{
			ID: StaticSiteTemplateID, Slug: "static-site", Name: "Static Site (Nginx)",
			Description: "Nginx serving static files from a persistent volume.",
			Category:    CategoryWebsite, Active: true, NeedsDomain: true, DefaultMemoryMB: 256,
			DockerImage: "nginx:alpine", DefaultPort: 80,
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "nginx", Image: "nginx:alpine", Main: true, ContainerPort: 80,
					Volumes: []VolumeDef{{Name: "site-files", Mount: "/usr/share/nginx/html"}}},
			}},
		},
		{
			ID: NodeAppTemplateID, Slug: "node-app", Name: "Node.js App",
			Description: "Deploy a Node.js app from a public git repository: clone, build (generated Dockerfile if none), run.",
			Category:    CategoryApp, Active: true, NeedsDomain: true, DefaultMemoryMB: 512,
			DockerImage: "node:20-alpine", DefaultPort: 3000,
			Variables: []TemplateVariable{userVar("PORT", "App port", "3000")},
			Stack: StackDefinition{Services: []ServiceDef{
				// Image/command are replaced at create time with the
				// git-built image (audit #13); this is the template shape.
				{Name: "node", Image: "node:20-alpine", Main: true, ContainerPort: 3000,
					Env: map[string]string{"PORT": "${ENV:PORT}", "NODE_ENV": "production"}},
			}},
		},
		{
			ID: MySQLTemplateID, Slug: "mysql", Name: "MySQL",
			Description: "MySQL 8 database. Private by default; enable the public port only if needed.",
			Category:    CategoryDatabase, Active: true, DefaultMemoryMB: 1024,
			DockerImage: "mysql:8", DefaultPort: 3306,
			Variables: []TemplateVariable{
				userVar("MYSQL_DATABASE", "Database name", "app"),
				userVar("MYSQL_USER", "Database user", "app"),
				secretVar("db_password", "Database password"),
				secretVar("db_root_password", "Root password"),
			},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "mysql", Image: "mysql:8", Main: true, ContainerPort: 3306,
					Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/mysql"}},
					Env: map[string]string{
						"MYSQL_DATABASE": "${ENV:MYSQL_DATABASE}", "MYSQL_USER": "${ENV:MYSQL_USER}",
						"MYSQL_PASSWORD": "${SECRET:db_password}", "MYSQL_ROOT_PASSWORD": "${SECRET:db_root_password}",
					}},
			}},
		},
		{
			ID: PostgreSQLTemplateID, Slug: "postgresql", Name: "PostgreSQL",
			Description: "PostgreSQL 16 database. Private by default; enable the public port only if needed.",
			Category:    CategoryDatabase, Active: true, DefaultMemoryMB: 512,
			DockerImage: "postgres:16", DefaultPort: 5432,
			Variables: []TemplateVariable{
				userVar("POSTGRES_DB", "Database name", "app"),
				userVar("POSTGRES_USER", "Database user", "app"),
				secretVar("db_password", "Database password"),
			},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "postgres", Image: "postgres:16", Main: true, ContainerPort: 5432,
					Volumes: []VolumeDef{{Name: "db-data", Mount: "/var/lib/postgresql/data"}},
					Env: map[string]string{
						"POSTGRES_DB": "${ENV:POSTGRES_DB}", "POSTGRES_USER": "${ENV:POSTGRES_USER}",
						"POSTGRES_PASSWORD": "${SECRET:db_password}",
					}},
			}},
		},
		{
			ID: RedisTemplateID, Slug: "redis", Name: "Redis",
			Description: "Redis 7 with password auth and AOF persistence. Private by default.",
			Category:    CategoryDatabase, Active: true, DefaultMemoryMB: 256,
			DockerImage: "redis:7", DefaultPort: 6379,
			Variables: []TemplateVariable{secretVar("redis_password", "Redis password")},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "redis", Image: "redis:7", Main: true, ContainerPort: 6379,
					Volumes: []VolumeDef{{Name: "redis-data", Mount: "/data"}},
					Env:     map[string]string{"REDIS_PASSWORD": "${SECRET:redis_password}"},
					Command: []string{"sh", "-c",
						`exec redis-server --appendonly yes --requirepass "$REDIS_PASSWORD"`}},
			}},
		},
		{
			ID: CustomImageTemplateID, Slug: "custom-image", Name: "Custom Docker Image",
			Description: "Any Docker image with a container port and env vars.",
			Category:    CategoryCustom, Active: false, DefaultMemoryMB: 512,
			DockerImage: "", DefaultPort: 8080,
		},
		{
			// Historical Phase 1 template: deactivated by the Phase 2 pivot.
			// Kept so existing server rows still resolve their template.
			ID: MinecraftTemplateID, Slug: "minecraft-java", Name: "Minecraft (Java)",
			Description: "Deactivated in Phase 2 (VPS panel pivot). Historical only.",
			Category:    CategoryApp, Active: false, DefaultMemoryMB: 2048,
			DockerImage: "itzg/minecraft-server:latest", DefaultPort: 25565,
			Variables: []TemplateVariable{
				userVar("EULA", "Accept Minecraft EULA", "TRUE"),
				userVar("TYPE", "Server type", "PAPER"),
			},
			Stack: StackDefinition{Services: []ServiceDef{
				{Name: "minecraft", Image: "itzg/minecraft-server:latest", Main: true, ContainerPort: 25565,
					Volumes: []VolumeDef{{Name: "data", Mount: "/data"}}},
			}},
		},
	}
}

// GeneratedSecretKeys returns the secret keys a template needs generated.
func (t Template) GeneratedSecretKeys() []string {
	var keys []string
	for _, v := range t.Variables {
		if v.Generated {
			keys = append(keys, v.Key)
		}
	}
	return keys
}
