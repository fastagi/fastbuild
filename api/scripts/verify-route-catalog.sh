#!/usr/bin/env bash

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/fastbuild-route-catalog.XXXXXX")"
CLI_FILE="${WORK_DIR}/fastbuild"
CATALOG_FILE="${WORK_DIR}/catalog.json"
PERMISSION_CATALOG_FILE="${WORK_DIR}/permission-catalog.json"
trap 'rm -f "${CATALOG_FILE}" "${PERMISSION_CATALOG_FILE}" "${CLI_FILE}"; rmdir "${WORK_DIR}"' EXIT

cd "${ROOT_DIR}"
go build -o "${CLI_FILE}" ./cmd/fastbuild

(
  cd "${WORK_DIR}"
  env \
    APP_ENV=test \
    DB_ENABLED=false \
    AI_ENABLED=false \
    METRICS_ENABLED=true \
    OPTIONAL_STARTERS= \
    "${CLI_FILE}" route:list --format=json >"${CATALOG_FILE}"
)

python3 scripts/validate-route-catalog.py \
  "${CATALOG_FILE}" \
  --expect-starter audit \
  --expect-starter apikey \
  --expect-starter user \
  --require-route GET / \
  --require-route GET /health \
  --require-route GET /health/live \
  --require-route GET /health/ready \
  --require-route GET /metrics \
  --require-route POST /v1/login \
  --require-route GET /v1/users/profile

# Declared permission keys are part of the catalog. Assemble the permission starter and require the
# keys its routes declare, so a dropped declaration fails here and not only in a unit test.
(
  cd "${WORK_DIR}"
  env \
    APP_ENV=test \
    DB_ENABLED=false \
    AI_ENABLED=false \
    METRICS_ENABLED=true \
    OPTIONAL_STARTERS=organization,permission \
    "${CLI_FILE}" route:list --format=json >"${PERMISSION_CATALOG_FILE}"
)

python3 scripts/validate-route-catalog.py \
  "${PERMISSION_CATALOG_FILE}" \
  --require-route GET /v1/permission-context \
  --require-permission GET /v1/permissions permission.roles.read \
  --require-permission GET /v1/access-roles permission.roles.read \
  --require-permission POST /v1/access-roles permission.roles.manage \
  --require-permission GET /v1/access-roles/:id permission.roles.read \
  --require-permission PATCH /v1/access-roles/:id permission.roles.manage \
  --require-permission DELETE /v1/access-roles/:id permission.roles.manage \
  --require-permission GET /v1/organization-members/:member_id/access-roles permission.assignments.read \
  --require-permission PUT /v1/organization-members/:member_id/access-roles permission.assignments.manage
