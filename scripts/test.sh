#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

show_help() {
  cat << 'EOF'
Cuan Test Runner

Usage:
  ./scripts/test.sh [options]

Options:
  --fast            Skip long-running agent spike tests (unit tests only)
  --verbose         Print verbose test output (-v for go test)
  --backend-only    Run only Go tests
  --frontend-only   Run only frontend typecheck and build validation
  --help            Show this help message
EOF
}

FAST_MODE=false
VERBOSE=false
MODE="all"

for arg in "$@"; do
  case "$arg" in
    --fast) FAST_MODE=true ;;
    --verbose|-v) VERBOSE=true ;;
    --backend-only) MODE="backend" ;;
    --frontend-only) MODE="frontend" ;;
    --help|-h) show_help; exit 0 ;;
    *) echo "Unknown option: $arg"; show_help; exit 1 ;;
  esac
done

echo "==> Running Cuan verification tests..."

# Keep Go compiler/vet memory bounded on small OSS VPS hosts (<= 8 GiB RAM)
# without pinning GOMAXPROCS=1 (which slows cold go vet >2.5x).
if [[ -z "${GOMEMLIMIT:-}" && -r /proc/meminfo ]]; then
  MEM_TOTAL_KB=$(awk '/^MemTotal:/ { print $2; exit }' /proc/meminfo 2>/dev/null || true)
  if [[ -n "$MEM_TOTAL_KB" && "$MEM_TOTAL_KB" -le 8388608 ]]; then
    export GOMEMLIMIT="1024MiB"
    echo "==> Low-RAM host detected ($((MEM_TOTAL_KB / 1024)) MiB); setting GOMEMLIMIT=${GOMEMLIMIT}."
  fi
fi

CHANGED_FILES=""
if [[ -e "$ROOT_DIR/.git" ]]; then
  # Smart change detection: handles both uncommitted edits and committed task branches.
  DIRTY_FILES=$( { git -C "$ROOT_DIR" diff --name-only HEAD 2>/dev/null || true; git -C "$ROOT_DIR" ls-files --others --exclude-standard 2>/dev/null || true; } | awk 'NF && !seen[$0]++' )
  CHANGED_FILES="$DIRTY_FILES"
  CHANGE_BASE_LABEL=""
  if [[ -n "$CHANGED_FILES" ]]; then
    CHANGE_BASE_LABEL="working tree"
  else
    HEAD_SHA=$(git -C "$ROOT_DIR" rev-parse --verify HEAD 2>/dev/null || true)
    BASE_COMMIT=""
    if [[ -n "${CUAN_TEST_BASE_COMMIT:-}" ]]; then
      BASE_COMMIT=$(git -C "$ROOT_DIR" rev-parse --verify --end-of-options "${CUAN_TEST_BASE_COMMIT}^{commit}" 2>/dev/null || true)
      if [[ -n "$BASE_COMMIT" ]]; then
        CHANGE_BASE_LABEL="CUAN_TEST_BASE_COMMIT ($(printf '%s' "$BASE_COMMIT" | cut -c1-8))"
      fi
    fi
    if [[ -z "$BASE_COMMIT" ]]; then
      BEST_DIST=""
      BEST_REF=""
      for ref in "cuan-base/${CUAN_DEPLOY_BRANCH:-dev}" "origin/${CUAN_DEPLOY_BRANCH:-dev}" "origin/dev" "origin/main" "dev" "main"; do
        candidate=$(git -C "$ROOT_DIR" merge-base HEAD "$ref" 2>/dev/null || true)
        if [[ -n "$candidate" && "$candidate" != "$HEAD_SHA" ]]; then
          dist=$(git -C "$ROOT_DIR" rev-list --count "${candidate}..HEAD" 2>/dev/null || true)
          if [[ -n "$dist" && ( -z "$BEST_DIST" || "$dist" -lt "$BEST_DIST" ) ]]; then
            BEST_DIST="$dist"
            BASE_COMMIT="$candidate"
            BEST_REF="$ref"
          fi
        fi
      done
      if [[ -n "$BASE_COMMIT" ]]; then
        CHANGE_BASE_LABEL="${BEST_REF} ($(printf '%s' "$BASE_COMMIT" | cut -c1-8))"
      fi
    fi
    if [[ -z "$BASE_COMMIT" ]]; then
      CUR_BRANCH=$(git -C "$ROOT_DIR" symbolic-ref --short HEAD 2>/dev/null || true)
      if [[ "$CUR_BRANCH" != "dev" && "$CUR_BRANCH" != "main" ]]; then
        BASE_COMMIT=$(git -C "$ROOT_DIR" rev-parse --verify HEAD~1 2>/dev/null || true)
        if [[ -n "$BASE_COMMIT" ]]; then
          CHANGE_BASE_LABEL="HEAD~1 ($(printf '%s' "$BASE_COMMIT" | cut -c1-8))"
        fi
      fi
    fi
    if [[ -n "$BASE_COMMIT" && -n "$HEAD_SHA" && "$BASE_COMMIT" != "$HEAD_SHA" ]]; then
      CHANGED_FILES=$(git -C "$ROOT_DIR" diff --name-only "$BASE_COMMIT" HEAD 2>/dev/null || true)
    fi
  fi
  if [[ -n "$CHANGE_BASE_LABEL" ]]; then
    CHANGED_COUNT=$(printf '%s\n' "$CHANGED_FILES" | awk 'NF { c++ } END { print c + 0 }')
    echo "==> Change detection base: ${CHANGE_BASE_LABEL} (${CHANGED_COUNT} file(s) changed)."
  fi
  if [[ "$MODE" == "all" && -n "$CHANGED_FILES" ]]; then
    CHANGED_FRONTEND=$(printf '%s\n' "$CHANGED_FILES" | grep -E '^web/' || true)
    CHANGED_NON_FRONTEND=$(printf '%s\n' "$CHANGED_FILES" | grep -Ev '^(web/|docs/.*\.md$|[^/]+\.md$)' || true)
    if [[ -n "$CHANGED_FRONTEND" && -z "$CHANGED_NON_FRONTEND" ]]; then
      echo "==> Change detection: only web/ changed, skipping Go backend test suites."
      MODE="frontend"
    elif [[ "$FAST_MODE" == "true" && -z "$CHANGED_FRONTEND" && -n "$CHANGED_NON_FRONTEND" ]] && ! printf '%s\n' "$CHANGED_FILES" | grep -qE '^(scripts/test\.sh|package\.json|package-lock\.json)$'; then
      echo "==> Change detection: no web/ files changed, skipping frontend build & tests."
      MODE="backend"
    fi
  fi
fi

if [[ "$MODE" == "all" || "$MODE" == "backend" ]]; then
  if [[ "$FAST_MODE" == "true" ]]; then
    FAST_PKGS=(./internal/config ./internal/auth ./internal/db ./internal/task ./internal/runner ./pkg/extensions ./extensions/... ./examples/...)
    SERVER_TOUCHED=false
    INBOX_SERVER_TOUCHED=false
    if [[ -n "${CHANGED_FILES:-}" ]] && ! printf '%s\n' "$CHANGED_FILES" | grep -qE '^(go\.mod|go\.sum|scripts/test\.sh)$'; then
      CHANGED_GO_PKGS=()
      while IFS= read -r pkg; do
        [[ -n "$pkg" ]] && CHANGED_GO_PKGS+=("$pkg")
      done < <(
        printf '%s\n' "$CHANGED_FILES" \
          | grep -E '^(internal|pkg|extensions|examples)/.*\.go$' \
          | grep -Ev '^internal/server/' \
          | grep -Ev '^internal/workflow/' \
          | xargs -r -n1 dirname \
          | awk 'NF && !seen[$0]++ { print "./" $0 }'
      )
      if printf '%s\n' "$CHANGED_FILES" | grep -qE '^internal/prompt/souls/.*\.md$'; then
        CHANGED_GO_PKGS+=("./internal/prompt")
      fi
      if [[ ${#CHANGED_GO_PKGS[@]} -gt 0 ]]; then
        MOD_PATH=$(go -C "$ROOT_DIR" list -m 2>/dev/null || echo "github.com/buchin/cuan")
        REV_DEP_PKGS=()
        while IFS= read -r pkg; do
          [[ -n "$pkg" ]] && REV_DEP_PKGS+=("$pkg")
        done < <(
          changed_imports=$(printf '%s\n' "${CHANGED_GO_PKGS[@]}" | sed "s|^\./|${MOD_PATH}/|")
          go -C "$ROOT_DIR" list -f '{{.ImportPath}} {{join .Imports " "}}' ./internal/... ./pkg/... ./extensions/... ./examples/... 2>/dev/null \
            | awk -v targets="$changed_imports" -v mod="$MOD_PATH" '
                BEGIN { split(targets, arr, "\n"); for (i in arr) if (arr[i] != "") want[arr[i]] = 1 }
                {
                  pkg = $1
                  if (pkg == mod "/internal/server" || pkg == mod "/internal/workflow" || index(pkg, mod "/internal/server/") == 1 || index(pkg, mod "/internal/workflow/") == 1) next
                  rel = pkg
                  if (index(rel, mod "/") == 1) rel = "./" substr(rel, length(mod) + 2)
                  if (want[pkg]) { seen[rel] = 1; next }
                  for (i = 2; i <= NF; i++) {
                    if (want[$i]) { seen[rel] = 1; break }
                  }
                }
                END { for (p in seen) print p }
              ' | sort -u
        )
        if [[ ${#REV_DEP_PKGS[@]} -gt 0 ]]; then
          CHANGED_GO_PKGS=("${REV_DEP_PKGS[@]}")
        fi
        if [[ -d "$ROOT_DIR/internal/server" ]]; then
          SERVER_TOUCHED=true
        fi
      fi
      if printf '%s\n' "$CHANGED_FILES" | grep -qE '^internal/(server|workflow)/' && [[ -d "$ROOT_DIR/internal/server" ]]; then
        SERVER_TOUCHED=true
      fi
      SERVER_TASK_TOUCHED=false
      if printf '%s\n' "$CHANGED_FILES" | grep -qE '^internal/(server/(inbox_|task_apply|task_launch)|workflow/)'; then
        INBOX_SERVER_TOUCHED=true
      fi
      if printf '%s\n' "$CHANGED_FILES" | grep -qE '^internal/server/(task_agent|task_completion_chat|github_connection)|^internal/(diagnostics|git|project)/'; then
        SERVER_TASK_TOUCHED=true
      fi
      # Expanding an empty array under `set -u` aborts on bash < 4.4 (macOS
      # ships 3.2), so a server-only diff -- whose CHANGED_GO_PKGS is empty by
      # construction -- must keep the default FAST_PKGS instead of replacing
      # them with nothing.
      if [[ ${#CHANGED_GO_PKGS[@]} -gt 0 ]]; then
        FAST_PKGS=("${CHANGED_GO_PKGS[@]}")
      elif [[ "$SERVER_TOUCHED" == "true" ]]; then
        FAST_PKGS=()
      fi
    fi
    if [[ ${#FAST_PKGS[@]} -gt 0 ]]; then
      echo "==> Testing Go packages (${FAST_PKGS[*]})..."
      # Stable module-relative debug paths let identical task/verifier checkouts
      # reuse compiled packages instead of keying them by workspace directory.
      # -short selects the fast cases. The timeout bounds the whole package,
      # including its many native process fixtures on constrained workers.
      env -u CUAN_TASK_CAPABILITY_JSON -u CUAN_TASK_CAPABILITY_FILE -u CUAN_TASK_EXECUTABLE \
        go -C "$ROOT_DIR" test -trimpath -short -timeout 180s "${FAST_PKGS[@]}"
    fi
    if [[ "$SERVER_TOUCHED" == "true" ]]; then
      echo "==> Verifying ./internal/server compilation and fast coordinator/delegation tests..."
      SERVER_RUN_REGEX=""
      if [[ "${INBOX_SERVER_TOUCHED:-false}" == "true" ]]; then
        SERVER_RUN_REGEX="TestCoordinator|TestApproval|TestDelegation|TestProposalFastPath|TestOwnerRevision|TestInboxPlan|TestDeniedTool|TestReadOnlyRecovery|TestNativeCoordinator|TestRecoverCoordinator|TestChatDelegation"
      fi
      if [[ "${SERVER_TASK_TOUCHED:-false}" == "true" ]]; then
        if [[ -n "$SERVER_RUN_REGEX" ]]; then
          SERVER_RUN_REGEX="${SERVER_RUN_REGEX}|"
        fi
        SERVER_RUN_REGEX="${SERVER_RUN_REGEX}TestTaskAgentReportStatusAndCreateProjectRepository|TestFormatTaskCompletion|TestFormatUnifiedTaskCompletion"
      fi
      if [[ -n "$SERVER_RUN_REGEX" ]]; then
        env -u CUAN_TASK_CAPABILITY_JSON -u CUAN_TASK_CAPABILITY_FILE -u CUAN_TASK_EXECUTABLE \
          go -C "$ROOT_DIR" test -trimpath -short -timeout 120s ./internal/server -run "$SERVER_RUN_REGEX"
      else
        env -u CUAN_TASK_CAPABILITY_JSON -u CUAN_TASK_CAPABILITY_FILE -u CUAN_TASK_EXECUTABLE \
          go -C "$ROOT_DIR" test -trimpath -run=^$ ./internal/server
      fi
    fi
  else
    echo "==> Testing Go packages (full suite)..."
    GO_VERBOSE_FLAG=()
    if [[ "$VERBOSE" == "true" ]]; then
      GO_VERBOSE_FLAG=("-v")
    fi
    env -u CUAN_TASK_CAPABILITY_JSON -u CUAN_TASK_CAPABILITY_FILE -u CUAN_TASK_EXECUTABLE \
      go -C "$ROOT_DIR" test -trimpath "${GO_VERBOSE_FLAG[@]}" -timeout 600s ./internal/... ./pkg/... ./extensions/... ./examples/...
  fi
  echo "✓ Go tests passed successfully."
fi

if [[ "$MODE" == "all" || "$MODE" == "frontend" ]]; then
  if [[ ! -d "$ROOT_DIR/web/node_modules/typescript" ]]; then
    echo "==> Frontend dependencies not installed in web/node_modules, skipping frontend validation."
  elif [[ "$FAST_MODE" == "true" ]]; then
    CHANGED_WEB_NON_SCRIPT=$(printf '%s\n' "${CHANGED_FILES:-}" | grep -E '^web/' | grep -Ev '^web/(scripts|tests)/' || true)
    if [[ -n "${CHANGED_FILES:-}" ]] && printf '%s\n' "$CHANGED_FILES" | grep -qE '^web/(scripts|tests)/' && [[ -z "$CHANGED_WEB_NON_SCRIPT" ]]; then
      echo "==> Change detection: only web/scripts or web/tests changed; skipping vite build & tsc."
      SCRIPT_MJS=()
      TEST_MJS=()
      HAS_WEB_SCRIPTS=false
      while IFS= read -r f; do
        [[ -z "$f" || ! -f "$ROOT_DIR/$f" ]] && continue
        case "$f" in
          web/scripts/*.mjs)
            SCRIPT_MJS+=("$f")
            HAS_WEB_SCRIPTS=true
            ;;
          web/tests/*.test.mjs)
            TEST_MJS+=("$f")
            ;;
          web/tests/*.mjs)
            SCRIPT_MJS+=("$f")
            ;;
        esac
      done <<< "$CHANGED_FILES"
      for f in "${SCRIPT_MJS[@]}"; do
        node --check "$ROOT_DIR/$f"
      done
      if [[ "$HAS_WEB_SCRIPTS" == "true" && -f "$ROOT_DIR/web/tests/ui-visual-areas.test.mjs" ]]; then
        found=false
        for t in "${TEST_MJS[@]}"; do
          [[ "$t" == "web/tests/ui-visual-areas.test.mjs" ]] && found=true
        done
        [[ "$found" == "false" ]] && TEST_MJS+=("web/tests/ui-visual-areas.test.mjs")
      fi
      if [[ ${#TEST_MJS[@]} -gt 0 ]]; then
        NODE_TEST_ARGS=()
        for t in "${TEST_MJS[@]}"; do
          NODE_TEST_ARGS+=("$ROOT_DIR/$t")
        done
        node --test "${NODE_TEST_ARGS[@]}"
      fi
      echo "✓ Frontend script & targeted test validation passed."
    else
      # Several frontend tests assert against the compiled bundle (they read
      # web/dist/assets and dist/index.html). In fast mode the suite used to run
      # before anything was built, so a clean checkout reported 4 artifact
      # failures ("ENOENT ... dist/assets", "Build dist/index.html must exist
      # after build") for a perfectly good change. The live-result inspection runs
      # in a fresh snapshot with no dist/, so that verdict reached production:
      # msg_c7809d93 attempt 4 was judged "project checks did not pass" and the
      # task re-opened implementation twice for CSS that was already correct.
      # Build first so the assertions see the bundle they describe.
      echo "==> Building frontend bundle required by the unit suite..."
      # npm test runs tsc --noEmit (and tsconfig has noEmit: true), so invoke
      # vite build directly here instead of running tsc twice back-to-back.
      if [[ -x "$ROOT_DIR/web/node_modules/.bin/vite" ]]; then
        (cd "$ROOT_DIR/web" && ./node_modules/.bin/vite build)
      else
        (cd "$ROOT_DIR/web" && npm run build)
      fi
      echo "==> Running frontend TypeScript & unit tests in web..."
      (cd "$ROOT_DIR/web" && CUAN_REQUIRE_DIST=1 npm test)
      echo "✓ Frontend TypeScript & unit tests passed."
    fi
    UI_SRC_CHANGED_FILES=""
    if [[ -n "${CHANGED_FILES:-}" ]]; then
      UI_SRC_CHANGED_FILES=$(printf '%s\n' "$CHANGED_FILES" | grep -E '^web/src/' | grep -vE '^web/src/locales/' || true)
    fi
    if [[ -x "$ROOT_DIR/scripts/verify-ui.sh" ]] && [[ -n "$UI_SRC_CHANGED_FILES" ]] && git -C "$ROOT_DIR" symbolic-ref --quiet HEAD >/dev/null 2>&1; then
      if [[ -n "${CUAN_TASK_ARTIFACTS_DIR:-}" && -d "$CUAN_TASK_ARTIFACTS_DIR" ]] && [[ -n "$(find "$CUAN_TASK_ARTIFACTS_DIR" -maxdepth 3 -name '*.png' -print -quit 2>/dev/null)" ]]; then
        echo "==> UI screenshots already captured in CUAN_TASK_ARTIFACTS_DIR, skipping duplicate verify-ui.sh."
      elif [[ -n "${CUAN_BROWSER_MODULE:-}" || -d "$ROOT_DIR/web/node_modules/playwright" || -d "/home/ubuntu/.local/node_modules/playwright" || -d "/home/ubuntu/.local/lib/node_modules/playwright" ]]; then
        echo "==> Running UI visual & Playwright regression checks for changed web/src files..."
        UI_TMP_OUT=$(mktemp -d)
        if ! CUAN_UI_CHANGED_FILES=$(printf '%s\n' "$CHANGED_FILES" | paste -sd, -) "$ROOT_DIR/scripts/verify-ui.sh" "$UI_TMP_OUT"; then
          rm -rf "$UI_TMP_OUT"
          exit 1
        fi
        rm -rf "$UI_TMP_OUT"
        echo "✓ UI regression checks passed."
      fi
    fi
  else
    echo "==> Validating React Vite frontend build..."
    (cd "$ROOT_DIR/web" && npm run build)
    echo "✓ Frontend validation passed successfully."
  fi
fi

echo "==> All test suites passed!"
