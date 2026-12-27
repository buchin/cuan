#!/usr/bin/env bash
# Fixed project visual entry point. Never accepts commands from task text.
set -euo pipefail
repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [ -z "${CUAN_BROWSER_MODULE:-}" ]; then
  for candidate in \
    ${HOME:+"$HOME/.local/lib/node_modules/playwright" "$HOME/.local/node_modules/playwright"} \
    "/home/ubuntu/.local/lib/node_modules/playwright" \
    "/home/ubuntu/.local/node_modules/playwright"; do
    if [ -d "$candidate" ]; then
      export CUAN_BROWSER_MODULE="$candidate"
      break
    fi
  done
fi
if [ -z "${PLAYWRIGHT_BROWSERS_PATH:-}" ]; then
  for candidate in \
    ${HOME:+"$HOME/.cache/ms-playwright"} \
    "/home/ubuntu/.cache/ms-playwright"; do
    if [ -d "$candidate" ]; then
      export PLAYWRIGHT_BROWSERS_PATH="$candidate"
      break
    fi
  done
fi

# Optional area selection for manual runs. The runner selects the area itself
# from the inspection diff; a human can narrow it explicitly here.
if [ -n "${2:-}" ]; then
  export CUAN_UI_AREAS="$2"
fi

# When neither CUAN_UI_AREAS nor CUAN_UI_CHANGED_FILES is supplied (e.g. an
# implementer running verify-ui.sh directly on a task branch), derive changed
# files from git so unaffected heavy checks like check-mermaid.mjs are skipped.
if [ -z "${CUAN_UI_AREAS:-}" ] && [ -z "${CUAN_UI_CHANGED_FILES:-}" ] && git -C "$repository_root" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  changed_files=$({ git -C "$repository_root" diff --name-only HEAD 2>/dev/null || true; git -C "$repository_root" ls-files --others --exclude-standard 2>/dev/null || true; } | awk 'NF && !seen[$0]++')
  if [ -z "$changed_files" ]; then
    head_sha=$(git -C "$repository_root" rev-parse --verify HEAD 2>/dev/null || true)
    base_commit=""
    if [ -n "${CUAN_TEST_BASE_COMMIT:-}" ]; then
      base_commit=$(git -C "$repository_root" rev-parse --verify --end-of-options "${CUAN_TEST_BASE_COMMIT}^{commit}" 2>/dev/null || true)
    fi
    if [ -z "$base_commit" ]; then
      best_dist=""
      for ref in "cuan-base/${CUAN_DEPLOY_BRANCH:-dev}" "origin/${CUAN_DEPLOY_BRANCH:-dev}" "origin/dev" "origin/main" "dev" "main"; do
        candidate=$(git -C "$repository_root" merge-base HEAD "$ref" 2>/dev/null || true)
        if [ -n "$candidate" ] && [ "$candidate" != "$head_sha" ]; then
          dist=$(git -C "$repository_root" rev-list --count "${candidate}..HEAD" 2>/dev/null || true)
          if [ -n "$dist" ] && { [ -z "$best_dist" ] || [ "$dist" -lt "$best_dist" ]; }; then
            best_dist="$dist"
            base_commit="$candidate"
          fi
        fi
      done
    fi
    if [ -z "$base_commit" ]; then
      cur_branch=$(git -C "$repository_root" symbolic-ref --short HEAD 2>/dev/null || true)
      if [ "$cur_branch" != "dev" ] && [ "$cur_branch" != "main" ]; then
        base_commit=$(git -C "$repository_root" rev-parse --verify HEAD~1 2>/dev/null || true)
      fi
    fi
    if [ -n "$base_commit" ] && [ -n "$head_sha" ] && [ "$base_commit" != "$head_sha" ]; then
      changed_files=$(git -C "$repository_root" diff --name-only "$base_commit" HEAD 2>/dev/null || true)
    fi
  fi
  if [ -n "$changed_files" ]; then
    export CUAN_UI_CHANGED_FILES
    CUAN_UI_CHANGED_FILES=$(printf '%s\n' "$changed_files" | paste -sd, -)
  fi
fi

node "$repository_root/web/scripts/verify-ui.mjs" "${1:?Provide a private output directory}"
