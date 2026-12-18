.PHONY: help
help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-20s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: deps
deps: ## Install Go dependencies
	go mod download
	go mod tidy

.PHONY: build
build: ## Build all packages and CLI binaries
	go build ./internal/...
	mkdir -p dist
	go build -o dist/pheromone-server ./cmd/pheromone-server
	go build -o dist/pheromone-agent  ./cmd/pheromone-agent
	go build -o dist/pheromone-ctl    ./cmd/pheromone-ctl

.PHONY: test
test: ## Run all tests with the race detector (PostgreSQL tests skip without PHEROMONE_TEST_DATABASE_URL)
	go test -race $$(go list ./... | grep -v '/benchmark$$')

.PHONY: test-postgres
test-postgres: compose-env ## Run the tests against the compose PostgreSQL (starts it if needed)
	docker compose up -d --wait postgres
	. ./.env && PHEROMONE_TEST_DATABASE_URL="postgres://$${POSTGRES_USER:-pheromone}:$${POSTGRES_PASSWORD}@127.0.0.1:5432/$${POSTGRES_DB:-pheromone}?sslmode=disable" \
	  go test -race -count=1 ./internal/storage/... ./internal/api/...

.PHONY: test-grpc-spike
test-grpc-spike: ## Run ADR-003 gRPC spike validation tests (1000-agent load, latency, throughput)
	go test -v -timeout 180s ./benchmark -run '^TestGRPC'

.PHONY: bench
bench: ## Run all benchmarks
	go test -bench=. -run='^$' ./benchmark -benchmem -benchtime=100x

.PHONY: bench-grpc
bench-grpc: ## Run ADR-003 gRPC spike benchmarks (Register throughput, TelemetryStream throughput)
	go test -bench=BenchmarkGRPC -run='^$' ./benchmark -benchmem -benchtime=200x

.PHONY: vagrant-up
vagrant-up: ## Start all Vagrant VMs (server + agent-ubuntu + agent-debian)
	cd vagrant && vagrant up

.PHONY: vagrant-up-server
vagrant-up-server: ## Start server VM only
	cd vagrant && vagrant up server

.PHONY: vagrant-up-agents
vagrant-up-agents: ## Start both agent VMs only
	cd vagrant && vagrant up agent-ubuntu agent-debian

.PHONY: vagrant-halt
vagrant-halt: ## Stop all Vagrant VMs
	cd vagrant && vagrant halt

.PHONY: vagrant-destroy
vagrant-destroy: ## Destroy all Vagrant VMs (WARNING: deletes VM disk state)
	cd vagrant && vagrant destroy -f

.PHONY: vagrant-status
vagrant-status: ## Show status of all Vagrant VMs
	cd vagrant && vagrant status

.PHONY: vagrant-validate
vagrant-validate: ## Validate the Vagrantfile syntax
	cd vagrant && vagrant validate

.PHONY: vagrant-provision
vagrant-provision: ## Re-run provisioning scripts on all VMs (no destroy)
	cd vagrant && vagrant provision

.PHONY: vagrant-reload
vagrant-reload: ## Restart all Vagrant VMs
	cd vagrant && vagrant reload

.PHONY: compose-build
compose-build: ## Build all Docker Compose images (server, agent, ctl)
	docker compose build

.PHONY: compose-env
compose-env: ## Create .env with a random PostgreSQL password if it does not exist (never overwrites)
	@if [ ! -f .env ]; then \
	  umask 077 && cp .env.example .env && \
	  sed -i.bak "s/^POSTGRES_PASSWORD=.*/POSTGRES_PASSWORD=$$(openssl rand -hex 24)/" .env && rm -f .env.bak && \
	  echo "Created .env with a random POSTGRES_PASSWORD"; \
	fi

.PHONY: compose-up
compose-up: compose-env ## Start core services (PostgreSQL, NATS, server with demo data, agents, Prometheus, Grafana)
	docker compose up -d

.PHONY: compose-certs
compose-certs: ## Create dev mTLS certificates in deploy/certs (idempotent; dev only)
	go run ./cmd/pheromone-server certs init --dir deploy/certs --server-name pheromone-server,localhost,127.0.0.1 --agent agent-01
	@# Keys stay 0600 and owned by you; compose-up-mtls runs the containers as
	@# your UID/GID so they can read them on Linux hosts too.

.PHONY: compose-up-mtls
compose-up-mtls: compose-env compose-certs ## Start core services with mutual TLS on the gRPC control plane (ADR-014)
	PHEROMONE_UID=$$(id -u) PHEROMONE_GID=$$(id -g) docker compose -f docker-compose.yml -f docker-compose.mtls.yml up -d

.PHONY: compose-enroll-demo
compose-enroll-demo: ## Enrol agent-02 with a join token on the mTLS stack (after compose-up-mtls; dev only)
	PHEROMONE_UID=$$(id -u) PHEROMONE_GID=$$(id -g) ./deploy/mtls/enroll-demo.sh

.PHONY: compose-up-full
compose-up-full: compose-env ## Start all services including the pheromone-ctl testing container
	docker compose --profile testing up -d

.PHONY: db-psql
db-psql: ## Open psql on the compose PostgreSQL database
	docker compose exec postgres sh -c 'psql -U "$$POSTGRES_USER" "$$POSTGRES_DB"'

.PHONY: compose-down
compose-down: ## Stop all Docker Compose services
	docker compose --profile testing down

.PHONY: compose-clean
compose-clean: ## Stop all services and remove volumes
	docker compose --profile testing down -v

.PHONY: compose-ps
compose-ps: ## Show status of all Docker Compose services
	docker compose ps

.PHONY: compose-logs
compose-logs: ## Follow logs from all running Docker Compose services
	docker compose logs -f

.PHONY: compose-logs-server
compose-logs-server: ## Follow pheromone-server logs
	docker compose logs -f pheromone-server

.PHONY: compose-logs-agents
compose-logs-agents: ## Follow pheromone-agent logs
	docker compose logs -f pheromone-agent-1 pheromone-agent-2

.PHONY: compose-validate
compose-validate: ## Validate the docker-compose.yml configuration
	docker compose --profile testing config --quiet

.PHONY: proto-lint
proto-lint: ## Lint proto files with buf
	buf lint

.PHONY: proto-generate
proto-generate: ## Generate Go code from proto files using protoc
	@mkdir -p internal/proto
	protoc \
	  --proto_path=.proto \
	  --go_out=internal/proto \
	  --go_opt=paths=source_relative \
	  --go-grpc_out=internal/proto \
	  --go-grpc_opt=paths=source_relative,require_unimplemented_servers=false \
	  pheromone/v1/agent_registry.proto \
	  pheromone/v1/twin_control.proto \
	  pheromone/v1/telemetry.proto \
	  pheromone/v1/action_events.proto

.PHONY: clean
clean: ## Clean build artifacts
	go clean
	rm -rf dist/ build/

.PHONY: config-validate-server
config-validate-server: build ## Validate server configuration (uses PHEROMONE_SERVER_CONFIG_PATH or /etc/pheromone/server)
	./dist/pheromone-server config validate

.PHONY: config-validate-agent
config-validate-agent: build ## Validate agent configuration (uses PHEROMONE_AGENT_CONFIG_PATH or /etc/pheromone/agent)
	./dist/pheromone-agent config validate

.PHONY: config-generate-server
config-generate-server: build ## Generate default server configuration to ./dist/config/server/
	mkdir -p dist/config/server
	./dist/pheromone-server config generate --format yaml --component all --config-path dist/config/server

.PHONY: config-generate-agent
config-generate-agent: build ## Generate default agent configuration to ./dist/config/agent/
	mkdir -p dist/config/agent
	./dist/pheromone-agent config generate --format yaml --component all --config-path dist/config/agent

.PHONY: fmt
fmt: ## Format Go code
	go fmt ./...

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: fmt vet ## Run linters

.PHONY: security-scan
security-scan: govulncheck gosec ## Run all security scans (govulncheck + gosec)

.PHONY: govulncheck
govulncheck: ## Check Go dependencies for known vulnerabilities (requires govulncheck)
	@command -v govulncheck >/dev/null 2>&1 || go install golang.org/x/vuln/cmd/govulncheck@latest
	govulncheck ./...

.PHONY: gosec
gosec: ## Run SAST security linter (requires gosec)
	@command -v gosec >/dev/null 2>&1 || go install github.com/securego/gosec/v2/cmd/gosec@latest
	gosec -fmt sarif -out gosec-results.sarif ./... || gosec ./...

.PHONY: all
all: deps build test ## Install deps, build, and test
