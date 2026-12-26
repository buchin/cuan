#!/usr/bin/env bash
# Native SSH release: versioned payload, checksums, atomic switch, health rollback.
set -euo pipefail

approved_branch=""
explicit_branch=0
frontend_only=0
force_local=0
native_sync=0
devnull_broadcast=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --branch)
      approved_branch="$2"
      explicit_branch=1
      shift 2
      ;;
    --frontend-only|--assets-only)
      frontend_only=1
      shift
      ;;
    --local)
      force_local=1
      shift
      ;;
    --native-sync)
      native_sync=1
      shift
      ;;
    --allow-divergent)
      allow_divergent=1
      shift
      ;;
    --devnull)
      devnull_broadcast=1
      shift
      ;;
    --help)
      echo 'Usage: scripts/deploy.sh [--branch APPROVED_BRANCH] [--frontend-only] [--local] [--native-sync] [--allow-divergent] [--devnull] (clean tree; default dev). Requires DOJO_TERMAPI_VPS_* env when running remotely; auto-detects or uses --local when running directly on the production host.'
      exit 0
      ;;
    *)
      echo "Invalid argument: $1; use --help." >&2
      exit 1
      ;;
  esac
done

cd "$(dirname "$0")/.."

if [[ -f .env ]]; then
  set -a
  source .env 2>/dev/null || true
  set +a
fi

# Normalize VPS credentials (supports CUAN_VPS_*, CUAN_NEW_VPS_*, or DOJO_TERMAPI_VPS_*)
export DOJO_TERMAPI_VPS_PASSWORD="${DOJO_TERMAPI_VPS_PASSWORD:-${CUAN_VPS_PASSWORD:-${CUAN_NEW_VPS_PASSWORD:-}}}"
export DOJO_TERMAPI_VPS_USERNAME="${DOJO_TERMAPI_VPS_USERNAME:-${CUAN_VPS_USERNAME:-${CUAN_NEW_VPS_USERNAME:-ubuntu}}}"
export DOJO_TERMAPI_VPS_PUBLIC_IP="${DOJO_TERMAPI_VPS_PUBLIC_IP:-${CUAN_VPS_IP:-${CUAN_NEW_VPS_IP:-}}}"

# Resolve approved deployment branch if not explicitly given:
# 1. Flag --branch <NAME> (handled above)
# 2. CUAN_DEPLOY_BRANCH environment variable
# 3. git config cuan.deployBranch
# 4. Fallback default: dev
if [[ "$explicit_branch" == 0 ]]; then
  if [[ -n "${CUAN_DEPLOY_BRANCH:-}" ]]; then
    approved_branch="$CUAN_DEPLOY_BRANCH"
  elif git_deploy_cfg="$(git config --get cuan.deployBranch 2>/dev/null)" && [[ -n "$git_deploy_cfg" ]]; then
    approved_branch="$git_deploy_cfg"
  else
    approved_branch="dev"
  fi
fi

current_branch="$(git branch --show-current 2>/dev/null || true)"
if [[ -z "$current_branch" ]]; then
  echo "ERROR: Could not determine current branch (detached HEAD?)." >&2
  exit 1
fi

# Guardrail: Never deploy directly from a temporary task/feature branch
if [[ "$current_branch" =~ ^(cuan/task-|task/|feat/|fix/|chore/|spike/) ]]; then
  echo "❌ ERROR: Direct deployment from working branch '$current_branch' is prohibited." >&2
  echo "Guardrail: You must merge and push your changes to the deployment branch ('$approved_branch') before deploying." >&2
  echo "Steps to release safely:" >&2
  echo "  1. Complete and test all changes in '$current_branch'." >&2
  echo "  2. Merge '$current_branch' into '$approved_branch' (via PR or git merge)." >&2
  echo "  3. Switch to '$approved_branch' and run ./scripts/deploy.sh." >&2
  exit 1
fi

if [[ "$current_branch" != "$approved_branch" ]]; then
  echo "❌ ERROR: Release must run from the approved deployment branch ('$approved_branch'), but currently on '$current_branch'." >&2
  echo "Switch to '$approved_branch' or pass --branch '$current_branch' if explicitly approved." >&2
  exit 1
fi

dirty_status="$(git status --porcelain)"
if [[ -n "$dirty_status" ]]; then
  echo 'Working tree must be clean.' >&2
  printf '%s\n' "$dirty_status" >&2
  exit 1
fi

local_sha="$(git rev-parse HEAD)"
if [[ "$native_sync" == 1 ]]; then
  CUAN_NATIVE_RELEASE_SYNC_SHA="$local_sha"
  CUAN_NATIVE_RELEASE_SYNC_BRANCH="$approved_branch"
fi

if [[ -n "${CUAN_NATIVE_RELEASE_SYNC_SHA:-}${CUAN_NATIVE_RELEASE_SYNC_BRANCH:-}" ]]; then
  if [[ ! "${CUAN_NATIVE_RELEASE_SYNC_SHA:-}" =~ ^[a-f0-9]{40}$ || "${CUAN_NATIVE_RELEASE_SYNC_SHA:-}" != "$local_sha" || "${CUAN_NATIVE_RELEASE_SYNC_BRANCH:-}" != "$approved_branch" ]]; then
    echo "ERROR: Native prepared source does not match its observed release branch." >&2
    exit 1
  fi
  echo "==> Using native saved-connection branch observation for $local_sha..."
else
  echo "==> Verifying branch sync with origin/$approved_branch..."
  git fetch origin "$approved_branch" --quiet
  remote_sha="$(git rev-parse "origin/$approved_branch")"
  if [[ "$local_sha" != "$remote_sha" ]]; then
    echo "ERROR: Local HEAD ($local_sha) is not synchronized with origin/$approved_branch ($remote_sha)." >&2
    echo "Pull and push latest changes before releasing, or pass --native-sync for local native releases." >&2
    exit 1
  fi
fi

echo '::cuan-release-stage::checks'
echo "==> Checking release activation safety..."
python3 scripts/test-activate-release.py
python3 scripts/test-release-ancestry.py
skip_script_tests=0
if [[ -z "${CUAN_FORCE_SCRIPT_TESTS:-}" && -f "/opt/cuan/current/REVISION" ]]; then
  script_live_rev="$(tr -d '[:space:]' < /opt/cuan/current/REVISION 2>/dev/null || true)"
  if [[ "$script_live_rev" =~ ^[a-f0-9]{40}$ ]] && git cat-file -e "$script_live_rev^{commit}" 2>/dev/null; then
    if git diff --quiet "$script_live_rev" HEAD -- scripts/ 2>/dev/null; then
      skip_script_tests=1
    fi
  fi
fi
if [[ "$skip_script_tests" == 1 ]]; then
  echo "==> No changes under scripts/ since $script_live_rev; skipping release helper unit tests."
else
python3 scripts/test-release-target.py
python3 scripts/test-authorized-release.py
python3 scripts/test-cuan-disk-guard.py
if [[ "$(uname -s)" != "Darwin" ]]; then
  python3 scripts/test-prune-release-artifacts.py
  python3 scripts/test-prune-provider-go-cache.py
  python3 scripts/test-prune-verification-dependencies.py
  python3 scripts/test-compact-verification-source.py
  python3 scripts/test-prune-native-release-caches.py
  python3 scripts/test-prune-runtime-build-cache.py
  python3 scripts/test-prune-go-build-temp.py
  python3 scripts/test-runtime-cache-maintenance.py
fi
fi

persistent_cache_base=""
if [[ -d "/opt/cuan/data" && -w "/opt/cuan/data" ]]; then
  persistent_cache_base="/opt/cuan/data/.cache"
elif [[ -n "${HOME:-}" ]]; then
  persistent_cache_base="${HOME}/.cache"
else
  persistent_cache_base="/home/ubuntu/.cache"
fi

skip_frontend_build=0
if [[ "$frontend_only" == 0 && -z "${CUAN_FORCE_FRONTEND_BUILD:-}" && -f "/opt/cuan/current/REVISION" && -d "/opt/cuan/current/web/dist" ]]; then
  live_rev="$(tr -d '[:space:]' < /opt/cuan/current/REVISION 2>/dev/null || true)"
  if [[ "$live_rev" =~ ^[a-f0-9]{40}$ ]] && git cat-file -e "$live_rev^{commit}" 2>/dev/null; then
    if git diff --quiet "$live_rev" HEAD -- web/ ':!web/scripts' ':!web/tests' 2>/dev/null; then
      skip_frontend_build=1
    fi
  fi
fi

# The deployment coordinator itself runs under cuan.service, so run both
# frontend builds/tests and the Go release payload inside the bounded
# agent/build slice. This keeps Node/Vite/Go RSS and source/artifact page cache
# outside the API's smaller cgroup budget.
prepare_in_agent_slice=0
if [[ "${CUAN_RELEASE_BUILD_SCOPE:-auto}" == "required" ]]; then
  prepare_in_agent_slice=1
elif [[ "${CUAN_RELEASE_BUILD_SCOPE:-auto}" == "auto" ]] && grep -qE '(^|/)cuan\.service($|/)' /proc/self/cgroup 2>/dev/null; then
  prepare_in_agent_slice=1
fi

build_runner=()
if [[ "$prepare_in_agent_slice" == 1 ]]; then
  if ! command -v systemd-run >/dev/null 2>&1; then
    echo "ERROR: Release builds must run in cuan-agents.slice, but systemd-run is unavailable." >&2
    exit 1
  fi
  build_runner=(systemd-run)
  if [[ "$EUID" != 0 ]]; then
    if ! sudo -n true 2>/dev/null; then
      echo "ERROR: Release builds must run in cuan-agents.slice, but passwordless sudo is unavailable." >&2
      exit 1
    fi
    build_runner=(sudo -n systemd-run --uid="$(id -u)" --gid="$(id -g)")
  fi
fi

run_in_agent_slice() {
  local unit="$1"
  shift
  if [[ "$prepare_in_agent_slice" == 1 ]]; then
    "${build_runner[@]}" --scope --quiet --collect \
      --unit="$unit" --slice=cuan-agents.slice \
      --working-directory="$PWD" \
      --setenv="HOME=$HOME" --setenv="PATH=$PATH" --setenv="GOCACHE=${GOCACHE:-}" \
      --setenv="GOMODCACHE=${GOMODCACHE:-}" --setenv="GOPATH=${GOPATH:-}" \
      --setenv="TMPDIR=${TMPDIR:-/tmp}" --setenv="NODE_OPTIONS=${NODE_OPTIONS:-}" \
      --setenv="GOMEMLIMIT=${GOMEMLIMIT:-}" \
      --setenv="CUAN_GO_BUILD_TEMP_ROOT=${CUAN_GO_BUILD_TEMP_ROOT:-}" \
      -- "$@"
  else
    "$@"
  fi
}

if command -v flock >/dev/null 2>&1 && [[ -z "${CUAN_SKIP_DEPLOY_BUILD_LOCK:-}" ]]; then
  mkdir -p "$persistent_cache_base"
  build_lock_file="${CUAN_DEPLOY_BUILD_LOCK_FILE:-$persistent_cache_base/cuan-deploy-build.lock}"
  exec 9>"$build_lock_file"
  if ! flock -n 9; then
    echo "==> Another release build is running on this host; waiting for it to finish..."
    flock 9
  fi
fi

# After acquiring the host build lock, check whether another lane (e.g. webhook
# auto_deploy or native_release) already deployed and verified this exact commit.
if [[ "$frontend_only" == 0 && -z "${CUAN_FORCE_DEPLOY:-}" && -f "/opt/cuan/current/REVISION" ]]; then
  current_live_sha="$(tr -d '[:space:]' < /opt/cuan/current/REVISION 2>/dev/null || true)"
  if [[ "$current_live_sha" == "$local_sha" ]]; then
    health_check_url="${CUAN_PUBLICATION_HEALTH_URL:-http://127.0.0.1:8080/healthz}"
    health_body="$(curl -fsS --max-time 5 "$health_check_url" 2>/dev/null || true)"
    if [[ "$health_body" == *"\"status\":\"healthy\""* && "$health_body" == *"\"commit_sha\":\"$local_sha\""* ]]; then
      echo '::cuan-release-stage::health'
      echo "==> Release $local_sha is already live and healthy; skipping duplicate build & switch."
      exit 0
    fi
  fi
fi

if [[ "$skip_frontend_build" == 1 ]]; then
  echo '::cuan-release-stage::dependencies'
  echo "==> No changes under web/ since $live_rev; reusing /opt/cuan/current/web/dist (skipping npm ci, build, and tests)..."
  rm -rf web/dist
  cp -aL /opt/cuan/current/web/dist web/dist
else
echo '::cuan-release-stage::dependencies'
echo "==> Installing locked frontend dependencies in this release checkout..."
export NODE_OPTIONS="${NODE_OPTIONS:---max-old-space-size=512}"
npm_lock_hash=""
if [[ -f web/package-lock.json ]]; then
  if command -v sha256sum >/dev/null 2>&1; then
    npm_lock_hash="$(sha256sum web/package-lock.json | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    npm_lock_hash="$(shasum -a 256 web/package-lock.json | awk '{print $1}')"
  fi
fi
npm_cache_root="${CUAN_NPM_CACHE_DIR:-$persistent_cache_base/cuan-web-node-modules}"
npm_cache_dir=""
if [[ -n "$npm_lock_hash" && -z "${CUAN_SKIP_NPM_CACHE:-}" ]]; then
  npm_cache_dir="$npm_cache_root/$npm_lock_hash"
fi
if [[ -n "$npm_cache_dir" && -d "$npm_cache_dir/node_modules" ]]; then
  echo "==> Reusing cached web/node_modules for lockfile $npm_lock_hash..."
  rm -rf web/node_modules
  cp -a "$npm_cache_dir/node_modules" web/node_modules
else
  run_in_agent_slice "cuan-release-npm-${local_sha}" npm ci --prefix web --no-audit --no-fund
  if [[ -n "$npm_cache_dir" && -d web/node_modules ]]; then
    mkdir -p "$npm_cache_root"
    tmp_npm_cache="${npm_cache_dir}.tmp.$$"
    rm -rf "$tmp_npm_cache"
    if cp -a web/node_modules "$tmp_npm_cache" 2>/dev/null; then
      mkdir -p "$npm_cache_dir"
      rm -rf "$npm_cache_dir/node_modules"
      mv "$tmp_npm_cache" "$npm_cache_dir/node_modules"
      # Keep only the latest 2 lockfile caches to prevent unbounded disk growth
      find "$npm_cache_root" -mindepth 1 -maxdepth 1 -type d ! -name "$npm_lock_hash" | sort | head -n -2 | xargs -r rm -rf 2>/dev/null || true
    else
      rm -rf "$tmp_npm_cache"
    fi
  fi
fi
# Frontend gates inspect generated chunks; build this exact source once before
# testing so clean checkouts never depend on assets from an older release.
echo '::cuan-release-stage::build'
echo "==> Building current frontend assets before verification..."
run_in_agent_slice "cuan-release-web-build-${local_sha}" npm run build --prefix web

echo '::cuan-release-stage::tests'
echo "==> Running frontend test gate (skipping duplicate tsc; build already ran it)..."
run_in_agent_slice "cuan-release-web-test-${local_sha}" npm run test:unit --prefix web
fi

release_sha="$local_sha"

# A release runs on this host when the target address belongs to it. The target
# is often a loopback/proxy address (CUAN_VPS_IP=127.0.0.1), which `hostname -I`
# never reports: it lists routable interface addresses only. Comparing against it
# classified this host as remote, so the payload was pushed over sshpass to
# itself with a password that is not the SSH credential — every release died with
# sshpass exit 5 ("Permission denied") after a fully successful local build.
# Match the configured address against every local address family instead.
host_addresses_local() {
  local target="$1" addr
  [[ -n "$target" ]] || return 1
  for addr in $(hostname -I 2>/dev/null || true) $(hostname -i 2>/dev/null || true); do
    [[ "$addr" == "$target" ]] && return 0
  done
  if command -v ip >/dev/null 2>&1; then
    # Loopback (127.0.0.1) and any address already assigned to an interface.
    ip -o -4 addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | grep -Fxq -- "$target" && return 0
  fi
  return 1
}

is_local=0
if [[ "$force_local" == 1 ]]; then
  is_local=1
elif [[ -d "/opt/cuan/releases" ]]; then
  if [[ -z "${DOJO_TERMAPI_VPS_PASSWORD:-}" ]]; then
    is_local=1
  elif host_addresses_local "${DOJO_TERMAPI_VPS_PUBLIC_IP:-}"; then
    is_local=1
  fi
fi

if [[ "$is_local" == 0 ]]; then
  export SSHPASS="${DOJO_TERMAPI_VPS_PASSWORD:-}"
  release_host="${DOJO_TERMAPI_VPS_USERNAME:-}@${DOJO_TERMAPI_VPS_PUBLIC_IP:-}"
  if [[ -z "${DOJO_TERMAPI_VPS_PASSWORD:-}" || -z "${DOJO_TERMAPI_VPS_USERNAME:-}" || -z "${DOJO_TERMAPI_VPS_PUBLIC_IP:-}" ]]; then
    echo "ERROR: Remote release requires VPS credentials (CUAN_VPS_* or DOJO_TERMAPI_VPS_*)." >&2
    echo "If running directly on the production host, pass --local." >&2
    exit 1
  fi
fi

if [[ "$frontend_only" == 1 ]]; then
  if [[ "$is_local" == 1 ]]; then
    echo "==> Syncing static assets locally to /opt/cuan/current/web/dist/..."
    mkdir -p "$HOME/.local/share/cuan-releases/$release_sha/web"
    cp -aL web/dist "$HOME/.local/share/cuan-releases/$release_sha/web/"
    sudo -n rsync -a --delete web/dist/ /opt/cuan/current/web/dist/
  else
    echo "==> Syncing static assets to production ($release_host)..."
    sshpass -e ssh "$release_host" "mkdir -p .local/share/cuan-releases/$release_sha/web"
    sshpass -e scp -q -r web/dist "$release_host:.local/share/cuan-releases/$release_sha/web/"
    sshpass -e ssh "$release_host" "sudo -n rsync -a --delete /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-releases/$release_sha/web/dist/ /opt/cuan/current/web/dist/"
    unset SSHPASS
  fi
  echo "==> Verifying production health..."
  if [[ "$is_local" == 0 ]]; then
    export SSHPASS="${DOJO_TERMAPI_VPS_PASSWORD:-}"
    sshpass -e ssh "$release_host" "curl -s http://127.0.0.1:8080/healthz" >/dev/null
    unset SSHPASS
  else
    curl -sSf http://127.0.0.1:8080/healthz >/dev/null 2>&1 || curl -sSf "${CUAN_PUBLICATION_HEALTH_URL:-https://app.cuan.work/healthz}" >/dev/null
  fi
  echo "Frontend assets updated to $release_sha. Zero downtime; active runner sessions uninterrupted."
  exit 0
fi

release_dir="$HOME/.local/share/cuan-releases/$release_sha"
release_repository="$(python3 scripts/release-repository.py)"
release_linker_flags="-X github.com/buchin/cuan/internal/config.GitCommit=$release_sha -X github.com/buchin/cuan/internal/config.SourceRepository=$release_repository"
mkdir -p "$release_dir/bin" "$release_dir/web"
echo '::cuan-release-stage::build'
echo "==> Compiling Go backend binaries with shared cache reuse for $release_sha..."
# Export GOCACHE and GOMODCACHE explicitly so maintenance cleanup sees active
# references in /proc/<pid>/environ and does not prune caches mid-build.
export GOCACHE="${GOCACHE:-$persistent_cache_base/go-build}"
export GOMODCACHE="${GOMODCACHE:-$persistent_cache_base/go-mod}"
export GOPATH="${GOPATH:-$persistent_cache_base/gopath}"
mkdir -p "$GOCACHE" "$GOMODCACHE" "$GOPATH"
if [[ -z "${GOMEMLIMIT:-}" && -r /proc/meminfo ]]; then
  mem_total_kb=$(awk '/^MemTotal:/ { print $2; exit }' /proc/meminfo 2>/dev/null || true)
  if [[ -n "$mem_total_kb" && "$mem_total_kb" -le 8388608 ]]; then
    export GOMEMLIMIT="1024MiB"
    echo "==> Low-RAM host detected ($((mem_total_kb / 1024)) MiB); setting GOMEMLIMIT=${GOMEMLIMIT}."
  fi
fi
# Native deployments and scheduled cache maintenance share one persistent lock
# so the release build cache cannot be cleared while a build is using it.
go_build_gate_dir="${CUAN_GO_BUILD_GATE_DIR:-/opt/cuan/maintenance/go-build-gate}"
if [[ -x "$go_build_gate_dir/go" && -f "$go_build_gate_dir/build.lock" ]]; then
  PATH="$go_build_gate_dir:$PATH"
  export PATH
fi
# Each concurrent go build creates its own temporary dependency graph. Serial
# builds reuse Go's completed cache entries and stop at the first failure. Run
# the release payload inside the bounded agent/build slice configured above.
run_in_agent_slice "cuan-release-payload-${release_sha}" \
  bash scripts/prepare-release-payload.sh "$release_dir" "$release_sha" "$release_linker_flags"

maintenance_tool_names=()
while IFS= read -r line || [[ -n "$line" ]]; do
  [[ -n "$line" ]] && maintenance_tool_names+=("$line")
done < <(python3 scripts/install-runtime-cache-maintenance.py --print-tools)
[[ "${#maintenance_tool_names[@]}" -gt 0 ]] || { echo 'Maintenance payload manifest unavailable' >&2; exit 1; }
maintenance_tool_paths=()
for maintenance_tool_name in "${maintenance_tool_names[@]}"; do
  [[ -f "scripts/$maintenance_tool_name" ]] || { echo "Maintenance payload is missing $maintenance_tool_name" >&2; exit 1; }
  maintenance_tool_paths+=("scripts/$maintenance_tool_name")
done

printf -v public_app_url_shell '%q' "${CUAN_PUBLIC_APP_URL:-}"

if [[ "$is_local" == 1 ]]; then
  sudo -n mkdir -p /opt/cuan/maintenance
  sudo -n install -m 755 scripts/prune-release-artifacts.py "${maintenance_tool_paths[@]}" /opt/cuan/maintenance/
  # Native release HOME is an isolated build home, not the host service profile.
  maintenance_service_home="$(getent passwd "${DOJO_TERMAPI_VPS_USERNAME:-$(id -un)}" | cut -d: -f6)"
  [[ -n "$maintenance_service_home" ]] || { echo 'Service home unavailable for maintenance installation' >&2; exit 1; }
  sudo -n python3 scripts/install-runtime-cache-maintenance.py --service-home "$maintenance_service_home" --backup-keep "${CUAN_NATIVE_BACKUP_KEEP:-10}"
  sudo -n install -m 755 scripts/cuan-disk-guard.sh /usr/local/bin/cuan-disk-guard.sh
  if [[ -f /etc/cron.hourly/cuan-disk-guard ]]; then
    sudo -n install -m 755 scripts/cuan-disk-guard.sh /etc/cron.hourly/cuan-disk-guard
  fi
  if [[ -d "$HOME/.local/share/cuan/accounts" ]]; then
    python3 scripts/prune-provider-go-cache.py --accounts "$HOME/.local/share/cuan/accounts" --apply
  fi
  if [[ -L /opt/cuan/current && -L /opt/cuan/previous ]]; then
    # --base already covers staged upload copies under it, so passing --staging
    # duplicated that scope. The two paths can also resolve to the same
    # directory (the native release HOME is the service HOME), which the tool
    # rejects as overlapping — and that rejection aborted the whole release.
    # Pruning is housekeeping: never let it fail a deploy.
    sudo -n python3 scripts/prune-release-artifacts.py --apply ||
      echo "WARNING: release artifact pruning was skipped; deployment continues." >&2
  fi
  echo "==> Deploying release payload locally to /opt/cuan/releases/$release_sha..."
  sudo -n mkdir -p "/opt/cuan/releases/$release_sha"
  sudo -n chown -R "$(id -u):$(id -g)" /opt/cuan/releases 2>/dev/null || true
  if [[ "$release_dir" != "$HOME/.local/share/cuan-releases/"* ]]; then
    mkdir -p "$HOME/.local/share/cuan-releases"
    cp -a "$release_dir" "$HOME/.local/share/cuan-releases/"
  fi
  sudo -n rsync -a --delete "$release_dir/" "/opt/cuan/releases/$release_sha/"
  extra_activate_flags=""
  if [[ "${allow_divergent:-0}" == 1 || "${CUAN_DEPLOY_ALLOW_DIVERGENT:-0}" == 1 ]]; then
    extra_activate_flags="--allow-divergent"
  fi
  # Release the build lock before activation; activate-release.py has its own
  # activation lock and must not leak fd 9 into restarted services or workers.
  exec 9>&-
  sudo -n CUAN_PUBLIC_APP_URL="${CUAN_PUBLIC_APP_URL:-}" CUAN_DEPLOY_ALLOW_RESUME="${CUAN_DEPLOY_ALLOW_RESUME:-1}" CUAN_DEPLOY_EXCLUDE_TASK="${CUAN_DEPLOY_EXCLUDE_TASK:-${TASK_ID:-}}" CUAN_DEPLOY_EXCLUDE_ATTEMPT="${CUAN_DEPLOY_EXCLUDE_ATTEMPT:-}" CUAN_TASK_CAPABILITY_FILE="${CUAN_TASK_CAPABILITY_FILE:-}" python3 scripts/activate-release.py --release "$release_sha" $extra_activate_flags
else
  extra_activate_flags=""
  if [[ "${allow_divergent:-0}" == 1 || "${CUAN_DEPLOY_ALLOW_DIVERGENT:-0}" == 1 ]]; then
    extra_activate_flags="--allow-divergent"
  fi
  sshpass -e ssh "$release_host" "sudo -n mkdir -p /opt/cuan/releases/$release_sha && sudo -n chown -R $DOJO_TERMAPI_VPS_USERNAME:$DOJO_TERMAPI_VPS_USERNAME /opt/cuan/releases"
  sshpass -e ssh "$release_host" 'mkdir -p .local/share/cuan-releases .local/share/cuan-s25'
  sshpass -e scp -q scripts/prune-release-artifacts.py "${maintenance_tool_paths[@]}" scripts/install-runtime-cache-maintenance.py scripts/cuan-disk-guard.sh "$release_host:.local/share/cuan-s25/"
  sshpass -e ssh "$release_host" "sudo -n mkdir -p /opt/cuan/maintenance && sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/prune-release-artifacts.py /opt/cuan/maintenance/prune-release-artifacts.py && if [ -L /opt/cuan/current ] && [ -L /opt/cuan/previous ]; then sudo -n python3 /opt/cuan/maintenance/prune-release-artifacts.py --staging /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-releases --apply; fi"
  sshpass -e ssh "$release_host" "sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/prune-verification-dependencies.py /opt/cuan/maintenance/prune-verification-dependencies.py"
  sshpass -e ssh "$release_host" "sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/prune-native-release-caches.py /opt/cuan/maintenance/prune-native-release-caches.py"
  sshpass -e ssh "$release_host" "sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/prune-runtime-build-cache.py /opt/cuan/maintenance/prune-runtime-build-cache.py"
  sshpass -e ssh "$release_host" "sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/prune-provider-go-cache.py /opt/cuan/maintenance/prune-provider-go-cache.py && if [ -d /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan/accounts ]; then python3 /opt/cuan/maintenance/prune-provider-go-cache.py --accounts /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan/accounts --apply; fi"
  sshpass -e ssh "$release_host" "sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/cuan-disk-guard.sh /usr/local/bin/cuan-disk-guard.sh && if [ -f /etc/cron.hourly/cuan-disk-guard ]; then sudo -n install -m 755 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/cuan-disk-guard.sh /etc/cron.hourly/cuan-disk-guard; fi"
  sshpass -e ssh "$release_host" "sudo -n python3 /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-s25/install-runtime-cache-maintenance.py --service-home /home/$DOJO_TERMAPI_VPS_USERNAME --backup-keep ${CUAN_NATIVE_BACKUP_KEEP:-10}"
  echo '::cuan-release-stage::transfer'
  echo "==> Transferring verified payload (compressed, resumable)..."
  sshpass -e rsync -az --partial --append-verify -e "sshpass -p '$DOJO_TERMAPI_VPS_PASSWORD' ssh -o StrictHostKeyChecking=no" "$release_dir/" "$release_host:.local/share/cuan-releases/$release_sha/"
  sshpass -e ssh "$release_host" "sudo -n rsync -a --delete /home/$DOJO_TERMAPI_VPS_USERNAME/.local/share/cuan-releases/$release_sha/ /opt/cuan/releases/$release_sha/"
  sshpass -e scp -q scripts/activate-release.py scripts/verify-authorized-release.py "$release_host:.local/share/cuan-s25/"
  sshpass -e ssh "$release_host" "sudo -n CUAN_PUBLIC_APP_URL=${public_app_url_shell} CUAN_DEPLOY_ALLOW_RESUME=\"${CUAN_DEPLOY_ALLOW_RESUME:-1}\" CUAN_DEPLOY_EXCLUDE_TASK=\"${CUAN_DEPLOY_EXCLUDE_TASK:-${TASK_ID:-}}\" CUAN_DEPLOY_EXCLUDE_ATTEMPT=\"${CUAN_DEPLOY_EXCLUDE_ATTEMPT:-}\" CUAN_TASK_CAPABILITY_FILE=\"${CUAN_TASK_CAPABILITY_FILE:-}\" python3 .local/share/cuan-s25/activate-release.py --release $release_sha $extra_activate_flags"
  unset SSHPASS
fi

echo '::cuan-release-stage::health'
echo "==> Verifying production health & commit SHA ($release_sha)..."
verified_sha=""
for attempt in {1..20}; do
  if [[ "$is_local" == 0 ]]; then
    export SSHPASS="${DOJO_TERMAPI_VPS_PASSWORD:-}"
    health_json="$(sshpass -e ssh "$release_host" "curl -s http://127.0.0.1:8080/healthz" 2>/dev/null || true)"
    unset SSHPASS
  else
    health_json="$(curl -sSf http://127.0.0.1:8080/healthz 2>/dev/null || curl -sSf "${CUAN_PUBLICATION_HEALTH_URL:-https://app.cuan.work/healthz}" 2>/dev/null || true)"
  fi
  if [[ -n "$health_json" ]]; then
    live_sha="$(python3 -c "import sys, json; print(json.loads('''$health_json''').get('commit_sha', ''))" 2>/dev/null || true)"
    live_status="$(python3 -c "import sys, json; print(json.loads('''$health_json''').get('status', ''))" 2>/dev/null || true)"
    if [[ "$live_status" == "healthy" ]]; then
      if [[ "$live_sha" == "$release_sha" ]]; then
        verified_sha="$live_sha"
        echo "✓ Production /healthz verified healthy matching commit SHA: $verified_sha"
        break
      else
        echo "Waiting for service to report new commit SHA (current: '$live_sha', target: '$release_sha')... attempt $attempt"
      fi
    fi
  fi
  sleep 1
done

if [[ -z "$verified_sha" ]]; then
  echo "ERROR: Production deployment failed verification. /healthz did not report expected commit SHA $release_sha." >&2
  exit 1
fi

echo "==> Auto-undrain deploy hook: Ensuring /tmp/cuan-drain cleanup & restarting runner service..."

# Worker executions detach from the supervisor with `systemd-run --scope` or
# `setsid` (internal/runner/detached.go), so restarting cuan-runner never
# interrupts an in-flight attempt: the new supervisor adopts the detached
# workers by PID and renews their leases. See
# docs/operations/deployment-integrity.md §7 "Zero-Kill Deployment".
#
# This hook used to skip the restart whenever a worker record was alive, with no
# follow-up run. The supervisor therefore kept executing the previous release
# indefinitely: on 2026-12-03 the server had already moved to e696e9de while
# runner-01 stayed busy on old code, so a fix for the task terminal could never
# take effect. Drain the queue, then always restart.

if [[ "$is_local" == 0 ]]; then
  export SSHPASS="${DOJO_TERMAPI_VPS_PASSWORD:-}"
  sshpass -e ssh "$release_host" "sudo -n rm -f /tmp/cuan-drain 2>/dev/null || true"
  if sshpass -e ssh "$release_host" "sudo -n systemctl restart cuan-runner.service 2>/dev/null"; then
    echo "✓ Auto-undrain & cuan-runner restart completed (detached workers continue uninterrupted)."
  else
    echo "WARNING: cuan-runner restart failed on $release_host; the supervisor may still run the previous release." >&2
  fi
  unset SSHPASS
else
  sudo -n rm -f /tmp/cuan-drain 2>/dev/null || true
  if sudo -n systemctl restart cuan-runner.service 2>/dev/null; then
    echo "✓ Auto-undrain & cuan-runner restart completed (detached workers continue uninterrupted)."
  else
    echo "WARNING: cuan-runner restart failed; the supervisor may still run the previous release." >&2
  fi
fi

echo "Released $release_sha. Verify the public UI, OAuth, Inbox reply and retained data before marking done."

if [[ "$devnull_broadcast" == 1 || "${DEVNULL_BROADCAST:-false}" == "true" ]]; then
  echo "==> Broadcasting release announcement to dev-null.sh..."
  commit_msg="$(git log -1 --pretty=%s "$release_sha" 2>/dev/null || echo "New production update")"
  "$(dirname "$0")/post-to-devnull.sh" "Shipped Cuan release ${release_sha:0:7}: $commit_msg 🚀 https://app.cuan.work" || echo "Warning: dev-null broadcast failed; continuing." >&2
fi

