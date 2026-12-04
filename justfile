set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

# An unset OWLEE_ENV is production. Recipes run in development unless the caller says otherwise.
export OWLEE_ENV := env("OWLEE_ENV", "development")

# Install frontend dependencies. Rust dependencies are fetched by Cargo.
setup:
    cd apps/web && bun install --frozen-lockfile

# API on 43124, Vite on 43123 with a proxy. Seeds the demo account on an empty database.
dev:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -f .env.local ]; then
        set -a
        source .env.local
        set +a
    fi
    cargo run -p owlee-server -- seed
    cargo run -p owlee-server -- serve --listen 127.0.0.1:43124 &
    server_pid=$!
    trap 'kill "$server_pid" 2>/dev/null || true' EXIT
    (cd apps/web && VITE_API_PROXY=http://127.0.0.1:43124 bun run dev)
    wait

# Backend tests, including Postgres when OWLEE_TEST_POSTGRES_URL is set.
test:
    cargo test --workspace

# Production assets embedded in the binary, then the release build.
build:
    cd apps/web && bun run build
    cargo build --release -p owlee-server

# Demo account, monitors, status page, analytics site, short links, and error events.
seed:
    cargo run -p owlee-server -- seed

# The Go port. Same ports and seed as `dev`, with the Go server.
go-dev:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -f .env.local ]; then
        set -a
        source .env.local
        set +a
    fi
    go run ./cmd/owlee seed
    go run ./cmd/owlee serve --listen 127.0.0.1:43124 &
    server_pid=$!
    trap 'kill "$server_pid" 2>/dev/null || true' EXIT
    (cd apps/web && VITE_API_PROXY=http://127.0.0.1:43124 bun run dev)
    wait

# Go tests, including Postgres when OWLEE_TEST_POSTGRES_URL is set. Packages share that
# database, so it is migrated first rather than by several packages at once.
go-test:
    #!/usr/bin/env bash
    set -euo pipefail
    go vet ./...
    if [ -n "${OWLEE_TEST_POSTGRES_URL:-}" ]; then
        OWLEE_DATABASE_URL="$OWLEE_TEST_POSTGRES_URL" go run ./cmd/owlee migrate
    fi
    go test ./...

# Production assets embedded in the binary, then the static Go build at target/go/owlee.
go-build:
    cd apps/web && bun run build
    CGO_ENABLED=0 go build -trimpath -ldflags="-X github.com/coollabsio/owlee/internal/platform.Version=$(scripts/version.sh)" -o target/go/owlee ./cmd/owlee

# Black-box suite against a binary (Go build by default); on Postgres when OWLEE_TEST_POSTGRES_URL is set.
conformance bin="target/go/owlee":
    #!/usr/bin/env bash
    set -euo pipefail
    if [ "{{bin}}" = target/go/owlee ]; then
        CGO_ENABLED=0 go build -trimpath -ldflags="-X github.com/coollabsio/owlee/internal/platform.Version=$(scripts/version.sh)" -o target/go/owlee ./cmd/owlee
    fi
    bin="$(realpath "{{bin}}")"
    cd conformance && OWLEE_BIN="$bin" go test ./...

# Rust image, then Go image, then Rust again on one volume, for sqlite, postgres, or all.
rehearse-rollback backend="all":
    conformance/rollback/rehearse.sh {{backend}}

# Make a migration file with a UTC timestamp version, e.g. `just new-migration add_tags`.
new-migration name:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ "{{name}}" =~ ^[a-z0-9_]+$ ]] || { echo "use lowercase letters, digits and _ in the name"; exit 1; }
    file="apps/server/migrations/$(date -u +%Y%m%d%H%M%S)_{{name}}.sql"
    echo "-- One SQL file for SQLite and Postgres." > "$file"
    echo "$file"
