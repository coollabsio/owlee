set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

# An unset OWLEE_ENV is production. Recipes run in development unless the caller says otherwise.
export OWLEE_ENV := env("OWLEE_ENV", "development")

# Install frontend dependencies. Go fetches its modules on the first build.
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
    go run ./cmd/owlee seed
    go run ./cmd/owlee serve --listen 127.0.0.1:43124 &
    server_pid=$!
    trap 'kill "$server_pid" 2>/dev/null || true' EXIT
    (cd apps/web && VITE_API_PROXY=http://127.0.0.1:43124 bun run dev)
    wait

# Backend tests, including Postgres when OWLEE_TEST_POSTGRES_URL is set. Packages share that
# database, so it is migrated first rather than by several packages at once.
test:
    #!/usr/bin/env bash
    set -euo pipefail
    go vet ./...
    if [ -n "${OWLEE_TEST_POSTGRES_URL:-}" ]; then
        OWLEE_DATABASE_URL="$OWLEE_TEST_POSTGRES_URL" go run ./cmd/owlee migrate
    fi
    go test ./...

# Production assets embedded in the binary, then the static build at target/owlee.
build:
    cd apps/web && bun run build
    CGO_ENABLED=0 go build -trimpath -o target/owlee ./cmd/owlee

# Demo account, monitors, status page, analytics site, short links, and error events.
seed:
    go run ./cmd/owlee seed

# Black-box suite against a binary (target/owlee, built from the tree, by default); on Postgres
# when OWLEE_TEST_POSTGRES_URL is set.
conformance bin="target/owlee":
    #!/usr/bin/env bash
    set -euo pipefail
    if [ "{{bin}}" = target/owlee ]; then
        CGO_ENABLED=0 go build -trimpath -o target/owlee ./cmd/owlee
    fi
    bin="$(realpath "{{bin}}")"
    cd conformance && OWLEE_BIN="$bin" go test ./...

# The last Rust image, then the Go image, then Rust again on one volume, for sqlite, postgres, or all.
rehearse-rollback backend="all":
    conformance/rollback/rehearse.sh {{backend}}

# Make a migration file with a UTC timestamp version, e.g. `just new-migration add_tags`.
new-migration name:
    #!/usr/bin/env bash
    set -euo pipefail
    [[ "{{name}}" =~ ^[a-z0-9_]+$ ]] || { echo "use lowercase letters, digits and _ in the name"; exit 1; }
    file="migrations/$(date -u +%Y%m%d%H%M%S)_{{name}}.sql"
    echo "-- One SQL file for SQLite and Postgres." > "$file"
    echo "$file"
