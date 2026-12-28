#!/usr/bin/env bash
# One-command local stack: PostgreSQL in Docker, then the API, Web, and Admin on the host.
#
#   make dev          start everything and stream prefixed logs; Ctrl-C stops the processes
#   make dev-down     stop the database container and keep its data
#   make dev-reset    stop the database container and delete its data
#
# Ports and the starter selection are environment variables; see `print_usage`.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
STATE_DIR="${ROOT_DIR}/.fastbuild-dev"
COMPOSE=(docker compose --file "${ROOT_DIR}/compose.dev.yaml")

# A port set in the environment is used as given; an unset one falls forward from its default to
# the next free port (see `resolve_ports`).
DEFAULT_API_PORT=8025
DEFAULT_WEB_PORT=3000
DEFAULT_ADMIN_PORT=4173
DEFAULT_DB_PORT=55432
API_PORT="${FASTBUILD_API_PORT:-}"
WEB_PORT="${FASTBUILD_WEB_PORT:-}"
ADMIN_PORT="${FASTBUILD_ADMIN_PORT:-}"
DB_PORT="${FASTBUILD_DB_PORT:-}"
SERVICES="${FASTBUILD_DEV_SERVICES:-api,web,admin}"
STARTERS="${FASTBUILD_DEV_STARTERS:-organization,permission,notification,asset,setting,usage,webhook,operator}"
WEB_FEATURES="${FASTBUILD_DEV_WEB_FEATURES:-organization,permission,notification,asset,setting,usage,webhook}"
ADMIN_FEATURES="${FASTBUILD_DEV_ADMIN_FEATURES:-operator,organization,webhook,notification}"

print_usage() {
  cat <<USAGE
Usage: tools/dev/dev.sh [up|down|reset]

Environment:
  FASTBUILD_API_PORT            API port (default 8025)
  FASTBUILD_WEB_PORT            Web port (default 3000)
  FASTBUILD_ADMIN_PORT          Admin Console port (default 4173)
  FASTBUILD_DB_PORT             PostgreSQL host port (default 55432)
  FASTBUILD_DEV_SERVICES        Comma list of api, web, admin (default all)
  FASTBUILD_DEV_STARTERS        API OPTIONAL_STARTERS (default every optional starter)
  FASTBUILD_DEV_WEB_FEATURES    Web NEXT_PUBLIC_OPTIONAL_FEATURES
  FASTBUILD_DEV_ADMIN_FEATURES  Admin VITE_OPTIONAL_FEATURES

Seeded accounts (password "secret"): admin@example.com is a platform operator, user@example.com is
a regular user.
USAGE
}

log() { printf '\033[1m[dev]\033[0m %s\n' "$*"; }
fail() { printf '\033[31m[dev]\033[0m %s\n' "$*" >&2; exit 1; }
wants() { [[ ",${SERVICES}," == *",$1,"* ]]; }
PNPM=""

require_tools() {
  command -v docker >/dev/null || fail "Docker is required for the development database."
  docker compose version >/dev/null 2>&1 || fail "Docker Compose v2 is required."
  docker info >/dev/null 2>&1 || fail "The Docker daemon is not running."
  if wants api; then command -v go >/dev/null || fail "Go is required for the API."; fi
  if wants web || wants admin; then
    command -v node >/dev/null || fail "Node.js 22.12+ is required for the browser shells."
    local major
    major="$(node -p 'process.versions.node.split(".")[0]')"
    [[ "${major}" -ge 22 ]] || fail "Node.js 22.12+ is required; found $(node --version)."
    case "${major}" in
      22 | 24) ;;
      *) log "Node.js $(node --version) is outside the supported 22 and 24 LTS lines; continuing." ;;
    esac
    # Node.js 25 and later ship without Corepack; a pnpm on PATH does the same job.
    if command -v corepack >/dev/null; then
      PNPM="corepack pnpm"
    elif command -v pnpm >/dev/null; then
      PNPM="pnpm"
    else
      fail "pnpm is required for the browser shells: run 'npm install --global corepack' or install pnpm."
    fi
  fi
}

port_free() {
  ! (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null
}

# Print the first free port at or after $1, trying 50 ports.
next_free_port() {
  local port
  for port in $(seq "$1" "$(($1 + 49))"); do
    if port_free "${port}"; then
      printf '%s\n' "${port}"
      return 0
    fi
  done
  return 1
}

# resolve_port LABEL ENV_NAME REQUESTED DEFAULT prints the port to use. A requested port must be
# free; an unset one moves forward from the default, with a note when it moved.
resolve_port() {
  local label="$1" env_name="$2" requested="$3" default="$4" port
  if [[ -n "${requested}" ]]; then
    port_free "${requested}" || fail "Port ${requested} is in use. Choose another with ${env_name}=<port>."
    printf '%s\n' "${requested}"
    return 0
  fi
  port="$(next_free_port "${default}")" || fail "No free ${label} port in ${default}-$((default + 49)). Set ${env_name}=<port>."
  [[ "${port}" == "${default}" ]] || log "${label} port ${default} is in use; using ${port} (pin one with ${env_name}=<port>)" >&2
  printf '%s\n' "${port}"
}

# The published port of this project's running database container, or nothing.
running_database_port() {
  local published
  published="$(FASTBUILD_DB_PORT="${DEFAULT_DB_PORT}" "${COMPOSE[@]}" port postgres 5432 2>/dev/null)" || return 0
  printf '%s\n' "${published##*:}"
}

resolve_ports() {
  if wants api; then API_PORT="$(resolve_port API FASTBUILD_API_PORT "${API_PORT}" "${DEFAULT_API_PORT}")"; fi
  if wants web; then WEB_PORT="$(resolve_port Web FASTBUILD_WEB_PORT "${WEB_PORT}" "${DEFAULT_WEB_PORT}")"; fi
  if wants admin; then ADMIN_PORT="$(resolve_port Admin FASTBUILD_ADMIN_PORT "${ADMIN_PORT}" "${DEFAULT_ADMIN_PORT}")"; fi
  # The links the API writes point at the Web and Admin origins even when those are not started.
  API_PORT="${API_PORT:-${DEFAULT_API_PORT}}"
  WEB_PORT="${WEB_PORT:-${DEFAULT_WEB_PORT}}"
  ADMIN_PORT="${ADMIN_PORT:-${DEFAULT_ADMIN_PORT}}"

  # A database container that is already up keeps its port, so a second `make dev` reuses it.
  local running
  running="$(running_database_port)"
  if [[ -z "${DB_PORT}" ]]; then
    if [[ -n "${running}" ]]; then
      DB_PORT="${running}"
    else
      DB_PORT="$(resolve_port PostgreSQL FASTBUILD_DB_PORT "" "${DEFAULT_DB_PORT}")"
    fi
  elif [[ "${DB_PORT}" != "${running}" ]]; then
    port_free "${DB_PORT}" || fail "Port ${DB_PORT} is in use. Choose another with FASTBUILD_DB_PORT=<port>."
  fi
  export FASTBUILD_DB_PORT="${DB_PORT}"
}

start_database() {
  log "Starting PostgreSQL on 127.0.0.1:${FASTBUILD_DB_PORT}"
  "${COMPOSE[@]}" up --detach --wait postgres >/dev/null
}

api_environment() {
  export APP_ENV=development
  export FASTBUILD_ENV_FILE=
  export SERVER_HOST=127.0.0.1
  export SERVER_PORT="${API_PORT}"
  # Asset transfer grants and emailed links point at the Web origin, which forwards transfers.
  export APP_URL="http://localhost:${WEB_PORT}"
  export DB_ENABLED=true DB_DRIVER=postgres DB_HOST=127.0.0.1 DB_PORT="${FASTBUILD_DB_PORT}"
  export DB_NAME=fastbuild DB_USERNAME=fastbuild DB_PASSWORD=fastbuild-local-only DB_SSLMODE=disable
  export OPTIONAL_STARTERS="${STARTERS}"
  export AI_ENABLED=false
  export QUEUE_DRIVER="${QUEUE_DRIVER:-postgres}"
  # `fastbuild work` runs the schedules (run recovery, pruning) next to the queue and delivery loops.
  export SCHEDULER_ENABLED=true
  export AUTH_MFA_ENCRYPTION_KEY=fastbuild-local-only-mfa-encryption-key-0123456789
  export CORS_ALLOW_ORIGINS="http://localhost:${WEB_PORT},http://127.0.0.1:${WEB_PORT}"
  export OPERATOR_ALLOWED_ORIGINS="http://127.0.0.1:${ADMIN_PORT},http://localhost:${ADMIN_PORT}"
  export AUTH_PASSKEY_RP_ID=localhost AUTH_PASSKEY_ORIGINS="http://localhost:${WEB_PORT}"
  export OBJECT_STORAGE_LOCAL_ROOT="${STATE_DIR}/objects"
  export ASSET_TRANSFER_SIGNING_KEY=fastbuild-local-only-asset-transfer-signing-key-0123456789
  export WEBHOOK_ENCRYPTION_KEY=fastbuild-local-only-webhook-encryption-key-0123456789
  export WEBHOOK_ALLOW_INSECURE_HTTP=true
  export WEBHOOK_ALLOW_PRIVATE_TARGETS=true
}

# Hide a step's output unless it fails; the CLI reports errors on stdout.
run_quiet() {
  local output
  if ! output="$("$@" 2>&1)"; then
    printf '%s\n' "${output}" >&2
    fail "'${*##*/}' failed; see the output above."
  fi
}

prepare_api() {
  log "Building the API and preparing the database"
  mkdir -p "${STATE_DIR}/bin" "${STATE_DIR}/objects"
  (cd "${ROOT_DIR}/api" && go build -o "${STATE_DIR}/bin/fastbuild" ./cmd/fastbuild)
  api_environment
  # The API resolves runtime paths such as storage/logs from its working directory.
  (
    cd "${ROOT_DIR}/api"
    run_quiet "${STATE_DIR}/bin/fastbuild" migrate
    run_quiet "${STATE_DIR}/bin/fastbuild" seed
    if [[ ",${STARTERS}," == *",operator,"* ]]; then
      run_quiet "${STATE_DIR}/bin/fastbuild" operator:grant admin@example.com
    fi
  )
}

install_node_dependencies() {
  local unit="$1"
  if [[ ! -d "${ROOT_DIR}/apps/${unit}/node_modules" ]]; then
    log "Installing ${unit} dependencies"
    (cd "${ROOT_DIR}/apps/${unit}" && CI=true ${PNPM} install --frozen-lockfile >/dev/null)
  fi
}

PIDS=()

run_prefixed() {
  local label="$1"
  shift
  "$@" > >(sed -u "s/^/[${label}] /") 2>&1 &
  PIDS+=("$!")
  # The script polls its processes itself; disowning stops bash from reporting each termination.
  disown "$!"
}

stop_processes() {
  trap - INT TERM EXIT
  if [[ -n "${PIDS[*]-}" ]]; then
    log "Stopping processes (the database keeps running; make dev-down stops it)"
    local pid
    for pid in ${PIDS[@]+"${PIDS[@]}"}; do
      pkill -TERM -P "${pid}" 2>/dev/null || true
      kill -TERM "${pid}" 2>/dev/null || true
    done
    for _ in $(seq 1 20); do
      local alive=0
      for pid in ${PIDS[@]+"${PIDS[@]}"}; do
        kill -0 "${pid}" 2>/dev/null && alive=1
      done
      [[ "${alive}" -eq 0 ]] && break
      sleep 0.5
    done
  fi
}

wait_for() {
  local label="$1" url="$2"
  for _ in $(seq 1 120); do
    if curl -fsS -o /dev/null "${url}" 2>/dev/null; then
      log "${label} ready at ${url%/health/ready}"
      return 0
    fi
    sleep 1
  done
  fail "${label} did not become ready at ${url}"
}

up() {
  require_tools
  resolve_ports
  start_database
  if wants api; then prepare_api; fi
  if wants web; then install_node_dependencies web; fi
  if wants admin; then install_node_dependencies admin; fi

  trap stop_processes EXIT
  trap 'stop_processes; exit 0' INT TERM
  if wants api; then
    run_prefixed api bash -c "cd '${ROOT_DIR}/api' && exec '${STATE_DIR}/bin/fastbuild' serve"
    wait_for API "http://127.0.0.1:${API_PORT}/health/ready"
    # Without the worker nothing consumes the PostgreSQL queue: no webhook or notification
    # deliveries, no durable workflow runs, no schedules. Its polling queries stay out of the log.
    run_prefixed worker env DB_LOG_LEVEL=warn \
      bash -c "cd '${ROOT_DIR}/api' && exec '${STATE_DIR}/bin/fastbuild' work"
  fi
  if wants web; then
    run_prefixed web env \
      NEXT_PUBLIC_API_URL=/api \
      NEXT_PUBLIC_APP_URL="http://localhost:${WEB_PORT}" \
      NEXT_PUBLIC_OPTIONAL_FEATURES="${WEB_FEATURES}" \
      API_ADAPTER_ENABLED=true \
      API_UPSTREAM_URL="http://127.0.0.1:${API_PORT}/v1" \
      MOCK_BFF_ENABLED=false \
      bash -c "cd '${ROOT_DIR}/apps/web' && exec ${PNPM} exec next dev --turbopack --port ${WEB_PORT}"
    wait_for Web "http://localhost:${WEB_PORT}/"
  fi
  if wants admin; then
    run_prefixed admin env \
      SPA_API_PROXY_TARGET="http://127.0.0.1:${API_PORT}" \
      VITE_OPTIONAL_FEATURES="${ADMIN_FEATURES}" \
      bash -c "cd '${ROOT_DIR}/apps/admin' && exec ${PNPM} exec vite --host 127.0.0.1 --port ${ADMIN_PORT} --strictPort"
    wait_for Admin "http://127.0.0.1:${ADMIN_PORT}/"
  fi

  log "Stack is up. Sign in with admin@example.com / secret (operator) or user@example.com / secret."
  wants web && log "Web:   http://localhost:${WEB_PORT}"
  wants admin && log "Admin: http://127.0.0.1:${ADMIN_PORT}"
  wants api && log "API:   http://127.0.0.1:${API_PORT}"
  # Portable to macOS bash 3.2, which has no `wait -n`: stop when any process exits.
  while true; do
    for pid in "${PIDS[@]}"; do
      kill -0 "${pid}" 2>/dev/null || fail "A process exited; see the log above."
    done
    sleep 1
  done
}

# `down` and `reset` only need the variable to be set for Compose to read the file.
case "${1:-up}" in
  up) up ;;
  down) FASTBUILD_DB_PORT="${DB_PORT:-${DEFAULT_DB_PORT}}" "${COMPOSE[@]}" down ;;
  reset) FASTBUILD_DB_PORT="${DB_PORT:-${DEFAULT_DB_PORT}}" "${COMPOSE[@]}" down --volumes && rm -rf "${STATE_DIR}" ;;
  -h | --help | help) print_usage ;;
  *) print_usage; exit 2 ;;
esac
