#!/bin/bash

# API Standards Validation Script
# Usage: ./validate-api.sh <module_name>

set -euo pipefail

MODULE=${1:-}
MODULE_DIR="internal/modules/${MODULE}"

if [ -z "$MODULE" ]; then
    echo "Usage: ./validate-api.sh <module_name>"
    exit 1
fi

if [ ! -d "${MODULE_DIR}" ]; then
    echo "❌ Module directory not found: ${MODULE_DIR}"
    exit 1
fi

echo "🔍 Validating API standards for '${MODULE}' module..."
echo "=============================================="

HANDLER_FILE="${MODULE_DIR}/handler.go"

if [ ! -f "${HANDLER_FILE}" ]; then
    echo "❌ Handler file not found: ${HANDLER_FILE}"
    exit 1
fi

# Track validation status
ERRORS=0

# =============================================================================
# 1. Check for Pagination in List Methods
# =============================================================================

echo ""
echo "📋 Level 1: Checking pagination..."

# Check if there's a List function
if grep -q "func.*List.*gin.Context" "${HANDLER_FILE}"; then
    # Equivalent pagination patterns documented in api-development SKILL.md:
    #   1) pagination.PaginateFromContext[T](c, db)        — high-level helper
    #   2) pagination.FromContext(c) + pagination.NewPaginator(...) — manual offset pair
    #   3) pagination.FromContext(c) + response.SuccessCursorPage(...) — keyset pages
    if grep -q "pagination.PaginateFromContext\|pagination.Paginate" "${HANDLER_FILE}"; then
        echo "✅ Pagination detected (PaginateFromContext pattern)"
    elif grep -q "pagination.FromContext" "${HANDLER_FILE}" && \
         grep -q "pagination.NewPaginator" "${HANDLER_FILE}"; then
        echo "✅ Pagination detected (FromContext + NewPaginator pattern)"
    elif grep -q "pagination.FromContext" "${HANDLER_FILE}" && \
         grep -q "response.SuccessCursorPage" "${HANDLER_FILE}"; then
        echo "✅ Pagination detected (keyset cursor pattern)"
    else
        BOUNDED_LIST_MARKERS=$(grep -E '^[[:space:]]*// fastbuild:bounded-list max=[1-9][0-9]{0,2} reason=[a-z0-9]+(-[a-z0-9]+)*[[:space:]]*$' "${HANDLER_FILE}" || true)
        BOUNDED_LIST_COUNT=$(awk 'NF { count++ } END { print count + 0 }' <<< "${BOUNDED_LIST_MARKERS}")
        if [ "${BOUNDED_LIST_COUNT}" -eq 1 ]; then
            BOUNDED_LIST_MAX=$(sed -E 's/.* max=([0-9]+) .*/\1/' <<< "${BOUNDED_LIST_MARKERS}")
            if [ "${BOUNDED_LIST_MAX}" -le 100 ]; then
                echo "✅ Bounded list declaration detected (max=${BOUNDED_LIST_MAX})"
            else
                echo "❌ Bounded list maximum must not exceed 100 (found ${BOUNDED_LIST_MAX})"
                ERRORS=$((ERRORS + 1))
            fi
        elif [ "${BOUNDED_LIST_COUNT}" -gt 1 ]; then
            echo "❌ Multiple bounded list declarations found; use one module-level declaration"
            ERRORS=$((ERRORS + 1))
        elif grep -q "fastbuild:bounded-list" "${HANDLER_FILE}"; then
            echo "❌ Malformed bounded list declaration"
            echo "   Expected: // fastbuild:bounded-list max=<1..100> reason=<kebab-case>"
            ERRORS=$((ERRORS + 1))
        else
            echo "❌ List endpoint found but no pagination detected!"
            echo "   Required either:"
            echo "     - pagination.PaginateFromContext[T](c, db)"
            echo "     - pagination.FromContext(c) + pagination.NewPaginator(...)"
            echo "     - a reviewed finite catalog declaration (see SKILL.md)"
            ERRORS=$((ERRORS + 1))
        fi
    fi
else
    echo "⚠️  No List function found (may not be needed)"
fi

# =============================================================================
# 2. Check for Unified Error Responses
# =============================================================================

echo ""
echo "🚫 Level 2: Checking error handling..."

# Check for manual JSON responses with status codes (forbidden)
MANUAL_ERRORS=$(grep -n 'c\.JSON([0-9][0-9][0-9]' "${HANDLER_FILE}" 2>/dev/null | grep -v "//\|response.Success\|response.Created" || true)

if [ -n "$MANUAL_ERRORS" ]; then
    echo "❌ Found manual status code usage (should use response.* functions):"
    echo "$MANUAL_ERRORS"
    ERRORS=$((ERRORS + 1))
else
    echo "✅ No manual status codes found"
fi

# Check for response package usage
if grep -q "response\.\|handler\.Fail(" "${HANDLER_FILE}"; then
    echo "✅ Using response package for responses"
else
    echo "⚠️  response package not detected"
fi

# =============================================================================
# 3. Check for Proper HTTP Methods
# =============================================================================

echo ""
echo "📡 Level 3: Checking HTTP method usage..."

# Check DELETE returns NoContent
if grep -q "func.*Delete.*gin.Context" "${HANDLER_FILE}"; then
    if grep -q "response\.NoContent\|handler\.NoContent" "${HANDLER_FILE}"; then
        echo "✅ DELETE returns 204 No Content"
    else
        echo "❌ DELETE should return response.NoContent() (204)"
        ERRORS=$((ERRORS + 1))
    fi
fi

# Check POST/Create returns Created
if grep -q "func.*Create.*gin.Context" "${HANDLER_FILE}"; then
    if grep -q "response\.Created\|handler\.Created" "${HANDLER_FILE}"; then
        echo "✅ CREATE returns 201 Created"
    else
        echo "⚠️  CREATE should return response.Created() (201)"
    fi
fi

# =============================================================================
# 4. Check for Request Validation
# =============================================================================

echo ""
echo "✅ Level 4: Checking request validation..."

# Check for BindJSON usage
if grep -q "handler\.BindJSON\|handler\.DecodeJSON" "${HANDLER_FILE}"; then
    echo "✅ Using handler.BindJSON() for validation"
else
    echo "⚠️  handler.BindJSON() not detected (may not be needed)"
fi

# Check DTOs have validation tags
DTO_FILE="${MODULE_DIR}/dto.go"
if [ -f "${DTO_FILE}" ]; then
    if grep -q 'binding:' "${DTO_FILE}"; then
        echo "✅ Validation tags found in DTOs"
    else
        echo "⚠️  No binding validation tags found in DTOs"
    fi
fi

# =============================================================================
# 5. Check for RESTful Patterns
# =============================================================================

echo ""
echo "🌐 Level 5: Checking RESTful patterns..."

ROUTES_FILE="${MODULE_DIR}/routes.go"
if [ -f "${ROUTES_FILE}" ]; then
    # Check for RESTful route registration
    if grep -q "GET\|POST\|PATCH\|DELETE" "${ROUTES_FILE}"; then
        echo "✅ RESTful HTTP methods detected"
    fi
    
    # Inspect registered path literals only so comments, handlers, and route names cannot trigger this check.
    VERB_PATH_PATTERN='\.(GET|POST|PUT|PATCH|DELETE)\([[:space:]]*"[^"]*/(create|update|delete|get)(/[^"]*)?"'
    VERB_ROUTES=$(
        grep -Ein "$VERB_PATH_PATTERN" "${ROUTES_FILE}" |
            grep -Ev '^[0-9]+:[[:space:]]*//' ||
            true
    )
    if [ -n "$VERB_ROUTES" ]; then
        echo "⚠️  Possible verb-based routes detected (should use HTTP methods):"
        echo "$VERB_ROUTES"
    fi
fi

# =============================================================================
# 6. Check for Common Anti-Patterns
# =============================================================================

echo ""
echo "🚨 Level 6: Checking for anti-patterns..."

# Check for c.AbortWithStatusJSON (should use response package)
if grep -q "c.AbortWithStatusJSON" "${HANDLER_FILE}"; then
    echo "❌ Found c.AbortWithStatusJSON() - use response.* functions instead"
    ERRORS=$((ERRORS + 1))
fi

# Check for gin.H usage (prefer struct or response package)
GIN_H_COUNT=$(awk '/gin\.H\{/{count++} END{print count + 0}' "${HANDLER_FILE}")
if [ "$GIN_H_COUNT" -gt 0 ]; then
    echo "⚠️  Found $GIN_H_COUNT gin.H{} usage - prefer typed structures"
fi

# =============================================================================
# 7. Generate Report
# =============================================================================

echo ""
echo "=============================================="
echo "📊 Validation Summary"
echo "=============================================="

if [ $ERRORS -eq 0 ]; then
    echo "✅ All API standards checks passed!"
    echo ""
    echo "Module '${MODULE}' follows FastBuild API development standards."
    exit 0
else
    echo "❌ Found $ERRORS error(s)"
    echo ""
    echo "Please fix the issues above before submitting."
    echo "Refer to: .agents/skills/api-development/SKILL.md"
    exit 1
fi
