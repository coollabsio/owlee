#!/usr/bin/env bash
# Upgrade and rollback rehearsal on one volume, the path the live deployment
# takes: the Rust image creates data, the Go image takes over the same volume
# and env, then the Rust image comes back and must read what Go wrote.
#
# Usage: conformance/rollback/rehearse.sh [sqlite|postgres|all]
#
#   RUST_IMAGE  Rust image tag. Built from RUST_REF when missing. Default owlee:rust.
#   RUST_REF    Commit whose tree builds the Rust image. Default: the newest
#               commit whose Dockerfile runs `cargo build`, the last one before
#               the Rust server was removed.
#   GO_IMAGE    Go image tag. Built from the working tree when missing. Default owlee:go.
#   PORT        Host port for the server. Default 18080.
#   OUT         Directory for logs and snapshots. Default: a new temp directory.
#   KEEP=1      Leave the containers, network, and volumes for inspection.
#
# Needs bash, docker, curl, jq, openssl. Exits non-zero on the first failure.
set -euo pipefail

backends=${1:-all}
case "$backends" in
  all) backends="sqlite postgres" ;;
  sqlite | postgres) ;;
  *) echo "usage: $0 [sqlite|postgres|all]" >&2; exit 2 ;;
esac

repo=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
RUST_IMAGE=${RUST_IMAGE:-owlee:rust}
GO_IMAGE=${GO_IMAGE:-owlee:go}
PORT=${PORT:-18080}
OUT=${OUT:-$(mktemp -d -t owlee-rehearsal.XXXXXX)}
KEEP=${KEEP:-0}
mkdir -p "$OUT"

base="http://127.0.0.1:$PORT"
origin=$base
net=owlee-rehearsal
app=owlee-rehearsal
pg=owlee-rehearsal-pg
browser="Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/537.36 Chrome/128.0.0.0 Safari/537.36"

say() { printf '\n== %s\n' "$*"; }
ok() { printf 'PASS %s\n' "$*"; }
die() { printf 'FAIL %s\n' "$*" >&2; exit 1; }

cleanup() {
  [ "$KEEP" = 1 ] && { echo "kept containers, network $net, volumes owlee-rehearsal-*; logs in $OUT"; return; }
  docker rm -f "$app" "$pg" >/dev/null 2>&1 || true
  docker volume rm owlee-rehearsal-sqlite owlee-rehearsal-postgres owlee-rehearsal-pgdata >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
}
trap cleanup EXIT

build_images() {
  if ! docker image inspect "$RUST_IMAGE" >/dev/null 2>&1; then
    local ref=${RUST_REF:-}
    if [ -z "$ref" ]; then
      for commit in $(git -C "$repo" rev-list HEAD); do
        if git -C "$repo" show "$commit:Dockerfile" 2>/dev/null | grep -q 'cargo build'; then ref=$commit; break; fi
      done
    fi
    [ -n "$ref" ] || die "no commit has a Rust Dockerfile; set RUST_REF"
    say "build $RUST_IMAGE from $ref"
    git -C "$repo" archive "$ref" | docker build -t "$RUST_IMAGE" - >"$OUT/build-rust.log" 2>&1 \
      || die "Rust image build, see $OUT/build-rust.log"
  fi
  if ! docker image inspect "$GO_IMAGE" >/dev/null 2>&1; then
    say "build $GO_IMAGE from the working tree"
    docker build -f "$repo/Dockerfile" -t "$GO_IMAGE" "$repo" >"$OUT/build-go.log" 2>&1 || die "Go image build, see $OUT/build-go.log"
  fi
}

# start IMAGE PHASE runs the server on the backend's volume and env, waits for
# the image healthcheck, and saves the logs when it stops.
start() {
  local image=$1 phase=$2
  docker rm -f "$app" >/dev/null 2>&1 || true
  local env=(-e "OWLEE_APP_KEY=$app_key" -e "OWLEE_PUBLIC_ORIGIN=$origin" -e OWLEE_PROXY_HOPS=1
    -e OWLEE_DATABASE_PATH=/var/lib/owlee/owlee.sqlite)
  [ "$backend" = postgres ] && env+=(-e "OWLEE_DATABASE_URL=postgres://owlee:$pg_password@$pg:5432/owlee")
  docker run -d --name "$app" --network "$net" -p "127.0.0.1:$PORT:8080" \
    -v "owlee-rehearsal-$backend:/var/lib/owlee" "${env[@]}" "$image" >/dev/null
  local status=""
  for _ in $(seq 1 90); do
    status=$(docker inspect -f '{{.State.Health.Status}}' "$app" 2>/dev/null || echo gone)
    [ "$status" = healthy ] && break
    [ "$status" = gone ] || [ "$(docker inspect -f '{{.State.Running}}' "$app")" = false ] && break
    sleep 1
  done
  log="$OUT/$backend-$phase.log"
  docker logs "$app" >"$log" 2>&1
  [ "$status" = healthy ] || die "$image ($phase) did not become healthy: $status. Logs: $log"
  ok "$image ($phase) healthy"
}

stop() {
  docker stop -t 20 "$app" >/dev/null
  docker logs "$app" >"$log" 2>&1
  docker rm "$app" >/dev/null
}

# call EXPECTED METHOD PATH [BODY] [curl args...] prints the body and fails
# unless the status is EXPECTED. It sends the session cookie and workspace
# when they are set, and Origin: $call_origin, by default the public origin.
call() {
  local expected=$1 method=$2 path=$3 body=${4-}
  shift 3; [ $# -gt 0 ] && shift
  local args=(-sS -o "$OUT/body" -D "$OUT/headers" -w '%{http_code}' -X "$method" -H "Origin: ${call_origin:-$origin}")
  [ -n "${cookie:-}" ] && args+=(-H "Cookie: $cookie")
  [ -n "${workspace:-}" ] && args+=(-H "x-owlee-workspace: $workspace")
  [ -n "$body" ] && args+=(-H "Content-Type: application/json" --data-binary "$body")
  local code
  code=$(curl "${args[@]}" "$@" "$base$path")
  [ "$code" = "$expected" ] || die "$method $path: expected $expected, got $code: $(head -c 600 "$OUT/body")"
  cat "$OUT/body"
}

# snapshot DIR NAME PATH... writes the canonical JSON of each GET, so two
# phases compare with diff -r.
snapshot() {
  local dir=$1; shift
  mkdir -p "$dir"
  while [ $# -gt 0 ]; do
    call 200 GET "$2" | jq -S "$volatile" >"$dir/$1.json"
    shift 2
  done
}

# Fields that change between two reads of the same data, so they are left out:
# intake holds per-process counters that start at zero on each boot,
# last_used_at moves when the API token check runs, and tailCursor is made
# from the current time. Every other field must match after key sorting.
volatile='walk(if type == "object" then del(.intake, .last_used_at, .tailCursor) else . end)'

# sql runs one statement on the backend's database, beside the running server.
sql() {
  if [ "$backend" = postgres ]; then
    docker exec "$pg" psql -q -v ON_ERROR_STOP=1 -U owlee -d owlee -c "$1" >/dev/null
  else
    docker exec "$app" sqlite3 -cmd '.timeout 5000' /var/lib/owlee/owlee.sqlite "$1"
  fi
}

expect_no_migration() {
  if grep -q 'applied migration' "$log"; then
    die "$1 applied a migration on the existing volume: $(grep 'applied migration' "$log" | head -3)"
  fi
  ok "$1 applied no migration"
}

rehearse() {
  backend=$1
  app_key=$(openssl rand -base64 32)
  pg_password=$(openssl rand -hex 12)
  cookie="" workspace=""
  local dir="$OUT/$backend"
  mkdir -p "$dir"
  say "$backend: fresh volume"
  docker rm -f "$app" "$pg" >/dev/null 2>&1 || true
  docker volume rm "owlee-rehearsal-$backend" owlee-rehearsal-pgdata >/dev/null 2>&1 || true
  docker volume create "owlee-rehearsal-$backend" >/dev/null
  if [ "$backend" = postgres ]; then
    docker run -d --name "$pg" --network "$net" -e POSTGRES_USER=owlee -e "POSTGRES_PASSWORD=$pg_password" \
      -e POSTGRES_DB=owlee -v owlee-rehearsal-pgdata:/var/lib/postgresql/data postgres:16-alpine >/dev/null
    # Over TCP: the image's init server listens only on the socket, then restarts.
    for _ in $(seq 1 60); do docker exec "$pg" pg_isready -h 127.0.0.1 -U owlee -d owlee >/dev/null 2>&1 && break; sleep 1; done
    docker exec "$pg" pg_isready -h 127.0.0.1 -U owlee -d owlee >/dev/null || die "postgres did not start"
  fi

  say "$backend: Rust creates the data"
  start "$RUST_IMAGE" rust-1
  grep -q 'applied migration' "$log" || die "the first Rust start logged no migration, so the no-migration check would prove nothing"
  local token
  token=$(grep -o 'Initial setup URL: [^ "]*' "$log" | head -1 | sed 's/.*token=//')
  [ -n "$token" ] || die "no setup URL in $log"
  local setup
  setup=$(call 201 POST /api/setup/complete "$(jq -nc --arg t "$token" \
    '{token:$t,email:"ada@coollabs.io",password:"correct-horse-battery",display_name:"Ada"}')")
  cookie=$(grep -i '^set-cookie: owlee_session=' "$OUT/headers" | head -1 | sed 's/^[Ss]et-[Cc]ookie: //; s/;.*//' | tr -d '\r')
  [ -n "$cookie" ] || die "setup set no session cookie"
  workspace=$(jq -r '.workspaces[0].id' <<<"$setup")
  local project
  project=$(call 200 GET /api/projects | jq -r '.[0].id')

  local monitor page site site_public error_app error_key source otlp_token api_token
  # Each monitor checks once on create, then hourly, so no check lands between two snapshots.
  monitor=$(call 201 POST /api/monitors "$(jq -nc --arg p "$project" \
    '{project_id:$p,name:"Rehearsal API",job_type:"http",url:"https://example.com/health",timeout_ms:2000,interval_seconds:3600}')" | jq -r .id)
  page=$(call 201 POST /api/pages "$(jq -nc --arg p "$project" --arg m "$monitor" \
    '{project_id:$p,title:"Rehearsal status",slug:"rehearsal",monitor_ids:[$m]}')" | jq -r .id)
  local created
  created=$(call 201 POST /api/sites "$(jq -nc --arg p "$project" '{project_id:$p,name:"Docs",domain:"docs.example.com"}')")
  site=$(jq -r .id <<<"$created") site_public=$(jq -r .public_id <<<"$created")
  # hook: sql. Verifying a domain needs its DNS or a file on it, which a rehearsal cannot serve.
  # Saving the site added its domain to the workspace list.
  sql "UPDATE domains SET verified = 1 WHERE workspace_id = '$workspace' AND domain = 'docs.example.com'"
  call_origin=https://docs.example.com call 202 POST /api/receive "$(jq -nc --arg s "$site_public" \
    '{site:$s,type:"pageview",url:"https://docs.example.com/hello",hostname:"docs.example.com"}')" \
    -H "User-Agent: $browser" >/dev/null
  created=$(call 200 POST /api/error-apps "$(jq -nc --arg p "$project" '{name:"Rehearsal App",platform:"PHP",project_id:$p}')")
  error_app=$(jq -r .id <<<"$created") error_key=$(jq -r .publicKey <<<"$created")
  call 200 POST "/api/$error_app/envelope/?sentry_key=$error_key" "$(printf '{}\n{"type":"event"}\n%s\n' \
    '{"event_id":"00000000000000000000000000000001","timestamp":1700000000.5,"message":"disk full on volume 3","level":"error"}')" >/dev/null
  created=$(call 200 POST /api/telemetry-sources "$(jq -nc --arg p "$project" '{project_id:$p,name:"rehearsal"}')")
  source=$(jq -r .id <<<"$created") otlp_token=$(jq -r .token <<<"$created")
  local ns="1700000000000000000"
  call 200 POST /otlp/v1/logs "{\"resourceLogs\":[{\"resource\":{\"attributes\":[{\"key\":\"service.name\",\"value\":{\"stringValue\":\"rehearsal\"}}]},\"scopeLogs\":[{\"logRecords\":[{\"timeUnixNano\":\"$ns\",\"observedTimeUnixNano\":\"$ns\",\"severityNumber\":9,\"severityText\":\"INFO\",\"body\":{\"stringValue\":\"written by rust\"}}]}]}]}" \
    -H "Authorization: Bearer $otlp_token" >/dev/null
  api_token=$(call 201 POST /api/api-tokens '{"name":"Rehearsal","scopes":["errors:read"],"expires_in_days":null}' | jq -r .token)
  call 201 POST /api/notifications '{"name":"Hooks","provider":"webhook","monitor_ids":[],"config":{"url":"https://hooks.example.com/owlee","secret":"whsec-rehearsal"}}' >/dev/null
  call 200 PUT /api/admin/settings/smtp '{"host":"smtp.example.com","port":587,"username":"mailer","password":"smtp-secret-rust","from":"status@example.com"}' \
    | jq -e '.smtp.has_password == true' >/dev/null || die "Rust did not keep the SMTP password"
  ok "Rust created monitor, status page, site + hit, error app + envelope, telemetry source + OTLP log, API token, webhook, SMTP password"

  local reads=(me /api/auth/me projects /api/projects monitor "/api/monitors/$monitor" monitors /api/monitors
    page "/api/pages/$page" site "/api/sites/$site" sites /api/sites domains /api/domains error-app "/api/error-apps/$error_app"
    error-issues "/api/error-issues?app_id=$error_app" error-event /api/error-events/00000000000000000000000000000001
    telemetry-sources "/api/telemetry-sources?project=$project" logs "/api/logs?project=$project&from=1699999990000&to=1700000010000"
    api-tokens /api/api-tokens notifications /api/notifications admin-settings /api/admin/settings)
  snapshot "$dir/rust-1" "${reads[@]}"
  local session_cookie=$cookie
  bearer_read() {
    local saved=$cookie
    cookie=""
    call 200 GET /api/error-issues "" -H "Authorization: Bearer $api_token" | jq -S "$volatile" >"$1"
    cookie=$saved
  }
  bearer_read "$dir/rust-1/token-error-issues.json"
  stop

  say "$backend: Go takes over the same volume and env"
  start "$GO_IMAGE" go
  expect_no_migration "$GO_IMAGE"
  grep -q 'does not open with OWLEE_APP_KEY' "$log" && die "Go cannot open the SMTP password saved by Rust"
  cookie=$session_cookie
  snapshot "$dir/go" "${reads[@]}"
  bearer_read "$dir/go/token-error-issues.json"
  ok "the Rust session cookie and API token work on Go"
  jq -e '.smtp.has_password == true' "$dir/go/admin-settings.json" >/dev/null || die "Go cannot open the SMTP password saved by Rust"
  ok "Go opens the SMTP password Rust encrypted"
  diff -r "$dir/rust-1" "$dir/go" >"$dir/rust-vs-go.diff" || die "Go reads differ from Rust, see $dir/rust-vs-go.diff"
  ok "every object reads back on Go with the JSON Rust returned ($(ls "$dir/go" | wc -l) reads)"

  local go_monitor go_page
  go_monitor=$(call 201 POST /api/monitors "$(jq -nc --arg p "$project" \
    '{project_id:$p,name:"Written by Go",job_type:"tcp",url:"example.com:443",timeout_ms:1000,interval_seconds:3600}')" | jq -r .id)
  go_page=$(call 201 POST /api/pages "$(jq -nc --arg p "$project" --arg m "$go_monitor" \
    '{project_id:$p,title:"Go status",slug:"go-status",monitor_ids:[$m]}')" | jq -r .id)
  call 200 POST "/api/$error_app/envelope/?sentry_key=$error_key" "$(printf '{}\n{"type":"event"}\n%s\n' \
    '{"event_id":"00000000000000000000000000000002","timestamp":1700000001.5,"message":"written by go","level":"warning"}')" >/dev/null
  call 200 POST /otlp/v1/logs "{\"resourceLogs\":[{\"resource\":{\"attributes\":[{\"key\":\"service.name\",\"value\":{\"stringValue\":\"rehearsal\"}}]},\"scopeLogs\":[{\"logRecords\":[{\"timeUnixNano\":\"1700000001000000000\",\"severityNumber\":13,\"body\":{\"stringValue\":\"written by go\"}}]}]}]}" \
    -H "Authorization: Bearer $otlp_token" >/dev/null
  call 201 POST /api/notifications '{"name":"Go hooks","provider":"webhook","monitor_ids":[],"config":{"url":"https://hooks.example.com/go","secret":"whsec-go"}}' >/dev/null
  call 201 POST /api/api-tokens '{"name":"Go token","scopes":["errors:read"],"expires_in_days":30}' >/dev/null
  call 200 PUT /api/admin/settings/smtp '{"host":"smtp.example.com","port":587,"username":"mailer","password":"smtp-secret-go","from":"status@example.com"}' >/dev/null
  ok "Go wrote a monitor, status page, error event, OTLP log, webhook, API token, SMTP password"
  local reads2=("${reads[@]}" go-monitor "/api/monitors/$go_monitor" go-page "/api/pages/$go_page"
    go-error-event /api/error-events/00000000000000000000000000000002)
  snapshot "$dir/go-after-writes" "${reads2[@]}"
  stop

  say "$backend: rollback to Rust on the same volume"
  start "$RUST_IMAGE" rust-2
  expect_no_migration "$RUST_IMAGE"
  grep -q 'does not open with OWLEE_APP_KEY' "$log" && die "Rust cannot open the SMTP password saved by Go"
  snapshot "$dir/rust-2" "${reads2[@]}"
  jq -e '.smtp.has_password == true' "$dir/rust-2/admin-settings.json" >/dev/null || die "Rust cannot open the SMTP password saved by Go"
  ok "Rust opens the SMTP password Go encrypted"
  diff -r "$dir/go-after-writes" "$dir/rust-2" >"$dir/go-vs-rust.diff" || die "Rust reads of Go data differ, see $dir/go-vs-rust.diff"
  ok "Rust reads back everything Go wrote ($(ls "$dir/rust-2" | wc -l) reads)"
  stop
  ok "$backend rehearsal"
}

for tool in docker curl jq openssl git; do command -v "$tool" >/dev/null || die "$tool is not installed"; done
build_images
docker network inspect "$net" >/dev/null 2>&1 || docker network create "$net" >/dev/null
for backend in $backends; do rehearse "$backend"; done
say "all rehearsals passed; logs and snapshots in $OUT"
