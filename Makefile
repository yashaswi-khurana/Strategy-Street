.PHONY: all up demo down migrate migrate-up migrate-down migrate-status seed seed-candles seed-demo sync-instruments doctor restore-drill tf-verify cagg-repair ca-recompute ca-detect backfill api engine yfinance web web-api web-sdk-stubs sandbox-image test test-go test-engine test-yfinance test-web lint lint-go lint-engine lint-web proto replay-fixtures help

-include .env
export

COMPOSE_FILE ?= deploy/docker-compose.yml
# Local-first default; .env overrides this with the real credentials.
DATABASE_URL ?= postgres://postgres:postgres@localhost:5432/strategystreet?sslmode=disable
REDIS_URL ?= redis://localhost:6379/0

ENV_FILE_FLAG := $(shell [ -f .env ] && echo "--env-file .env")
MIGRATE_BIN := $(shell which migrate 2>/dev/null || ( [ -x $(HOME)/go/bin/migrate ] && echo $(HOME)/go/bin/migrate ))

ifeq (ca-recompute,$(firstword $(MAKECMDGOALS)))
  CA_ARGS := $(wordlist 2,$(words $(MAKECMDGOALS)),$(MAKECMDGOALS))
  $(eval $(CA_ARGS):;@:)
endif
ifeq (ca-detect,$(firstword $(MAKECMDGOALS)))
  CA_DETECT_ARGS := $(wordlist 2,$(words $(MAKECMDGOALS)),$(MAKECMDGOALS))
  $(eval $(CA_DETECT_ARGS):;@:)
endif
ifeq (backfill,$(firstword $(MAKECMDGOALS)))
  BACKFILL_ARGS := $(wordlist 2,$(words $(MAKECMDGOALS)),$(MAKECMDGOALS))
  $(eval $(BACKFILL_ARGS):;@:)
endif

all: test lint

up:
	docker compose -f $(COMPOSE_FILE) $(ENV_FILE_FLAG) up -d --build

demo:
	@test -f .env || cp .env.example .env
	docker compose -f $(COMPOSE_FILE) --env-file .env up -d --build --wait
	$(MAKE) migrate-up
	$(MAKE) seed
	docker compose -f $(COMPOSE_FILE) --env-file .env run --rm --entrypoint /app/seed-demo api
	@url="http://localhost:$${WEB_PORT:-4200}"; echo "==> UI ready at $$url"; \
	(command -v xdg-open >/dev/null 2>&1 && xdg-open "$$url" >/dev/null 2>&1) || \
	(command -v open >/dev/null 2>&1 && open "$$url") || \
	echo "Open $$url in your browser."

down:
	docker compose -f $(COMPOSE_FILE) $(ENV_FILE_FLAG) down

migrate: migrate-up

migrate-up:
	@if [ -n "$(MIGRATE_BIN)" ]; then \
		echo "Running migrations up via local migrate CLI..."; \
		$(MIGRATE_BIN) -path db/migrations -database "$(DATABASE_URL)" up; \
	else \
		echo "Running migrations up via Docker Compose..."; \
		docker compose -f $(COMPOSE_FILE) $(ENV_FILE_FLAG) run --rm migrate up; \
	fi

migrate-down:
	@if [ -n "$(MIGRATE_BIN)" ]; then \
		echo "Running migrations down via local migrate CLI..."; \
		$(MIGRATE_BIN) -path db/migrations -database "$(DATABASE_URL)" down 1; \
	else \
		echo "Running migrations down via Docker Compose..."; \
		docker compose -f $(COMPOSE_FILE) $(ENV_FILE_FLAG) run --rm migrate down 1; \
	fi

migrate-status:
	@if [ -n "$(MIGRATE_BIN)" ]; then \
		echo "Migration version:"; \
		$(MIGRATE_BIN) -path db/migrations -database "$(DATABASE_URL)" version; \
	else \
		echo "Migration version via Docker Compose:"; \
		docker compose -f $(COMPOSE_FILE) $(ENV_FILE_FLAG) run --rm migrate version; \
	fi

seed:
	@echo "==> Seeding database..."
	@if command -v psql >/dev/null 2>&1; then \
		for f in $$(ls db/seeds/*.sql | sort); do \
			echo "Applying seed $$f..."; \
			PGPASSWORD="$${POSTGRES_PASSWORD:-postgres}" psql "$(DATABASE_URL)" -v ON_ERROR_STOP=1 -f "$$f" || exit 1; \
		done; \
	else \
		for f in $$(ls db/seeds/*.sql | sort); do \
			echo "Applying seed $$f via Docker Compose..."; \
			docker compose -f $(COMPOSE_FILE) $(ENV_FILE_FLAG) exec -T timescaledb psql -U "$${POSTGRES_USER:-postgres}" -d "$${POSTGRES_DB:-strategystreet}" -v ON_ERROR_STOP=1 < "$$f" || exit 1; \
		done; \
	fi

seed-candles:
	@echo "==> Seeding synthetic 1m candle data and refreshing continuous aggregates..."
	cd api && go run ./cmd/seed-candles

doctor:
	@cd api && go run ./cmd/doctor

seed-demo:
	@echo "==> Seeding deterministic demo dataset (20 stocks x 1y 1m bars, strategies, backtest, paper)..."
	@cd api && go run ./cmd/seed-demo

sync-instruments:
	@echo "==> Syncing active NSE stocks and MCX futures from Upstox instrument masters..."
	@cd api && go run ./cmd/sync-instruments

restore-drill:
	@./scripts/backup-restore-drill.sh

tf-verify:
	@echo "==> Verifying continuous aggregates against from-scratch time_bucket computation..."
	cd api && go run ./cmd/tf-verify

# One-time continuous aggregate repair. Refreshes only CAGGs, never raw 1m.
# Examples:
#   make cagg-repair FROM=2024-01-01 TO=2024-12-31
#   make cagg-repair FROM=2024-01-01 TO=2024-12-31 SYMBOL=TCS DRY_RUN=1
#   make cagg-repair FROM=2024-01-01 TO=2024-12-31 TF=1d,1y CHUNK_DAYS=7
CAGG_REPAIR_ARGS = $(if $(FROM),--from=$(FROM),) $(if $(TO),--to=$(TO),) $(if $(SYMBOL),--symbol=$(SYMBOL),) $(if $(TF),--tf=$(TF),) $(if $(CHUNK_DAYS),--chunk-days=$(CHUNK_DAYS),) $(if $(filter 1 true yes on,$(DRY_RUN)),--dry-run,)
cagg-repair:
	@echo "==> Repairing continuous aggregates (raw 1m is never modified)..."
	cd api && go run ./cmd/cagg-repair $(CAGG_REPAIR_ARGS)

ca-recompute:
	@echo "==> Recomputing corporate action adjustment factors..."
	cd api && go run ./cmd/ca-recompute $(if $(STOCK),--stock=$(STOCK),$(CA_ARGS))

ca-detect:
	@echo "==> Running corporate action jump and quality detection..."
	cd api && go run ./cmd/ca-detect $(if $(STOCK),--stock=$(STOCK),$(CA_DETECT_ARGS))

backfill:
	@echo "==> Running historical candle backfill..."
	cd api && go run ./cmd/backfill $(BACKFILL_ARGS)

api:
	cd api && go run ./cmd/api

engine:
	cd engine && (uv run python -m engine.main 2>/dev/null || .venv/bin/python -m engine.main 2>/dev/null || python3 -m engine.main)

yfinance:
	cd services/yfinance && (uv run python app.py 2>/dev/null || .venv/bin/python app.py 2>/dev/null || python3 app.py)

sandbox-image:
	docker build -f engine/Dockerfile.sandbox -t strategy-street-sandbox:latest engine/

web:
	cd web && npm start

web-api:
	cd web && npm run api:gen

web-sdk-stubs:
	cd web && npm run sdk:stubs

test: test-go test-engine test-web

test-go:
	@echo "==> Running Go unit tests..."
	cd api && go test -v ./...

replay-fixtures:
	@echo "==> Running paper-trading determinism replay fixtures..."
	cd api && go test -race -v ./internal/paper/replay/...

test-engine:
	@echo "==> Running Python engine unit tests..."
	cd engine && (uv run pytest --cov=engine tests/ 2>/dev/null || .venv/bin/pytest --cov=engine tests/)

test-yfinance:
	@echo "==> Running yfinance service tests..."
	cd services/yfinance && (uv run pytest 2>/dev/null || .venv/bin/pytest 2>/dev/null || python3 -m pytest)

test-web:
	@echo "==> Running Angular unit tests..."
	cd web && npm test -- --watch=false

lint: lint-go lint-engine lint-web

lint-go:
	@echo "==> Linting Go code..."
	cd api && go vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		cd api && golangci-lint run ./...; \
	fi

lint-engine:
	@echo "==> Linting Python engine..."
	cd engine && (uv run ruff check . 2>/dev/null || .venv/bin/ruff check .)
	cd engine && (uv run mypy . 2>/dev/null || .venv/bin/mypy .)

lint-web:
	@echo "==> Linting Angular workspace..."
	cd web && npm run lint

proto:
	@echo "==> Generating Go and Python Protobuf/gRPC stubs..."
	@mkdir -p api/internal/queue/pb engine/worker/pb
	@PATH="$(HOME)/go/bin:$(PATH)" engine/.venv/bin/python -m grpc_tools.protoc \
		-I contracts \
		--go_out=api/internal/queue/pb --go_opt=paths=source_relative \
		--go-grpc_out=api/internal/queue/pb --go-grpc_opt=paths=source_relative \
		--python_out=engine/worker/pb --pyi_out=engine/worker/pb --grpc_python_out=engine/worker/pb \
		contracts/jobs.proto
	@sed -i 's/^import jobs_pb2 as jobs__pb2/from . import jobs_pb2 as jobs__pb2/' engine/worker/pb/jobs_pb2_grpc.py
	@if command -v protoc >/dev/null 2>&1; then \
		protoc --proto_path=api/internal/upstox/feed/proto --go_out=api/internal/upstox/feed/proto --go_opt=paths=source_relative api/internal/upstox/feed/proto/market_data.proto; \
	fi

help:
	@echo "Usage:"
	@echo "  make up             - Start all containers via Docker Compose"
	@echo "  make demo           - Boot everything, migrate, seed demo data, open the UI"
	@echo "  make down           - Stop all containers"
	@echo "  make migrate        - Run database migrations (alias for migrate-up)"
	@echo "  make migrate-up     - Run all up migrations"
	@echo "  make migrate-down   - Roll back latest migration"
	@echo "  make migrate-status - Show current migration version"
	@echo "  make seed           - Seed database with reference data"
	@echo "  make sync-instruments - Sync active NSE stocks and MCX futures from Upstox"
	@echo "  make cagg-repair    - Refresh CAGGs over a range (e.g. make cagg-repair FROM=2024-01-01 TO=2024-12-31 [SYMBOL=TCS] [TF=1d,1y] [DRY_RUN=1])"
	@echo "  make ca-recompute   - Recompute adjustment factors (e.g. make ca-recompute --stock=RELIANCE)"
	@echo "  make ca-detect      - Detect overnight jumps (e.g. make ca-detect --stock=RELIANCE)"
	@echo "  make backfill       - Backfill historical candles (e.g. make backfill --symbol=TCS --tf=5m --from=2024-01-01)"
	@echo "  make api            - Run Go API service locally"
	@echo "  make engine         - Run Python Engine service locally"
	@echo "  make sandbox-image  - Build the isolated strategy sandbox Docker image"
	@echo "  make web            - Run Angular frontend dev server"
	@echo "  make test           - Run all unit tests (Go, Python, Angular)"
	@echo "  make lint           - Run all linters (Go, Python, Angular)"
