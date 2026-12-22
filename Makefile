# Omeluvo Zone — dev shortcuts. Run `make help` for the target list.

.PHONY: help api agent web build test fmt compose-up compose-down db-migrate clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

api: ## Run the Go API locally on :8080
	cd apps/api && if [ -f main.go ]; then go run .; else go run ./cmd/api; fi

agent: ## Run the Go node agent skeleton locally
	cd apps/agent && if [ -f main.go ]; then go run .; else go run ./cmd/agent; fi

web: ## Run the Next.js panel locally on :3000
	cd apps/web && if [ ! -d node_modules ]; then npm install; fi && npm run dev

build: ## Build API + agent binaries into bin/ and build the web app
	mkdir -p bin
	cd apps/api && if [ -f main.go ]; then go build -o ../../bin/omeluvo-api .; else go build -o ../../bin/omeluvo-api ./cmd/api; fi
	cd apps/agent && if [ -f main.go ]; then go build -o ../../bin/omeluvo-agent .; else go build -o ../../bin/omeluvo-agent ./cmd/agent; fi
	cd apps/web && npm run build

test: ## Run Go tests in apps/api and apps/agent
	cd apps/api && go test ./...
	cd apps/agent && go test ./...

fmt: ## Format Go code in apps/api and apps/agent
	cd apps/api && gofmt -w .
	cd apps/agent && gofmt -w .

compose-up: ## Build and start the full stack (postgres, redis, api, web)
	docker compose up --build

compose-down: ## Stop the stack (volumes are kept; use `docker compose down -v` to wipe data)
	docker compose down

db-migrate: ## Apply db/migrations/*.sql to DATABASE_URL (needs psql)
	@echo "Applying migrations to $${DATABASE_URL:-postgres://omeluvo:omeluvo@localhost:5432/omeluvo}"
	@for f in db/migrations/*.sql; do \
		echo "==> $$f"; \
		psql "$${DATABASE_URL:-postgres://omeluvo:omeluvo@localhost:5432/omeluvo}" -v ON_ERROR_STOP=1 -f "$$f" || exit 1; \
	done
	@echo "Note: with docker compose the schema is also auto-applied on first DB init."

clean: ## Remove build output and local caches
	rm -rf bin apps/web/.next apps/web/out
	find apps/api apps/agent -name '*.test' -delete 2>/dev/null || true
