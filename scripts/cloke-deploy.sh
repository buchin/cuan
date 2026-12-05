#!/usr/bin/env bash
# Deploy the cloke demo docroot from the cloke repository.
#
# This is the cloke project's auto-deploy target: the project's deploy_script
# points here, so every merge to main republishes the demo.
#
# Three rules shape this script:
# - Never delete remote files. The docroot also holds config.json, which carries
#   the live promo target and is deliberately kept server-side (see the cloke
#   .gitignore), so `rsync --delete` would break the demo.
# - Deploy an archived commit, never the working tree, and only a commit that is
#   already part of origin/main. A task branch still under review must not reach
#   the demo because it happened to be the finishing attempt's commit.
# - Fail loudly. A route that stops answering 200 fails the deploy instead of
#   reporting a success nobody checked.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/cloke-deploy.sh [--commit SHA_OR_REF] [--help]

Deploys the cloke demo docroot over SSH using the VPS_IP, VPS_USER and VPS_PASS
project environment variables.

  --commit REF   Deploy this commit instead of origin/main. It is refused unless
                 it is already contained in origin/main.
  --help         Show this message.

Environment:
  VPS_IP, VPS_USER, VPS_PASS   SSH target (required).
  CUAN_PROJECT_DIR             Cloke repo checkout (default: current directory).
  CUAN_COMMIT_SHA              Finishing attempt's commit; guarded like --commit.
  CLOKE_DEPLOY_PATH            Remote docroot (default: /var/www/cloke-demo).
  CLOKE_HEALTH_URL             Base URL for route checks (default: http://$VPS_IP:8080).
EOF
}

WANT="${CUAN_COMMIT_SHA:-}"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --commit)
      WANT="${2:-}"
      if [[ -z "$WANT" ]]; then
        echo "cloke-deploy: --commit needs a value" >&2
        exit 2
      fi
      shift 2
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *)
      echo "cloke-deploy: invalid argument: $1 (use --help)" >&2
      exit 2
      ;;
  esac
done

REPO_DIR="${CUAN_PROJECT_DIR:-$PWD}"
TARGET="${CLOKE_DEPLOY_PATH:-/var/www/cloke-demo}"
HOST="${VPS_IP:?VPS_IP is required}"
USER_NAME="${VPS_USER:?VPS_USER is required}"
: "${VPS_PASS:?VPS_PASS is required}"
HEALTH_URL="${CLOKE_HEALTH_URL:-http://${HOST}:8080}"

export SSHPASS="$VPS_PASS"
SSH_OPTS=(-o StrictHostKeyChecking=accept-new -o ConnectTimeout=15)
RC="sshpass -e ssh ${SSH_OPTS[*]}"

cd "$REPO_DIR"
if ! git rev-parse --git-dir >/dev/null 2>&1; then
  echo "cloke-deploy: $REPO_DIR is not a git repository" >&2
  exit 1
fi

if ! git rev-parse --verify -q origin/main^{commit} >/dev/null; then
  echo "cloke-deploy: fetching origin/main" >&2
  git fetch --quiet origin main || true
fi
if ! git rev-parse --verify -q origin/main^{commit} >/dev/null; then
  echo "cloke-deploy: origin/main is unavailable" >&2
  exit 1
fi
MAIN_COMMIT="$(git rev-parse origin/main^{commit})"

if [ -z "$WANT" ]; then
  COMMIT="$MAIN_COMMIT"
elif [ "$WANT" = "$MAIN_COMMIT" ] || git merge-base --is-ancestor "$WANT^{commit}" "$MAIN_COMMIT" 2>/dev/null; then
  COMMIT="$(git rev-parse "$WANT^{commit}")"
else
  echo "cloke-deploy: commit $WANT is not contained in origin/main; refusing to publish unreviewed work (main=$MAIN_COMMIT)" >&2
  exit 0
fi

# Archive the commit rather than copying the checkout: untracked and ignored
# files in a task workspace must never reach the demo.
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
git archive "$COMMIT" | tar -x -C "$STAGE"
if [ ! -f "$STAGE/cloke.php" ]; then
  echo "cloke-deploy: archived tree has no cloke.php; refusing to publish" >&2
  exit 1
fi

echo "cloke-deploy: commit=$COMMIT target=${USER_NAME}@${HOST}:${TARGET}"

if ! $RC "$USER_NAME@$HOST" "test -d '$TARGET' && test -w '$TARGET'"; then
  echo "cloke-deploy: $TARGET is missing or not writable by $USER_NAME on $HOST" >&2
  exit 1
fi

# --no-perms and --omit-dir-times: the staging directory is a fresh mktemp, and
# copying its modes previously replaced the docroot's 0755 with 0700, which made
# nginx (www-data) unable to traverse it and turned every route into 403.
# There is deliberately no --delete; see the header.
rsync -rltz --no-perms --omit-dir-times \
  -e "sshpass -e ssh ${SSH_OPTS[*]}" \
  "$STAGE/" "$USER_NAME@$HOST:$TARGET/"

# Keep the docroot traversable and its files readable for the web server.
$RC "$USER_NAME@$HOST" "chmod 755 '$TARGET'; find '$TARGET' -type f -exec chmod a+r {} +"

for route in / /promo/ /docs/ /generator/; do
  code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 "${HEALTH_URL}${route}" || true)"
  echo "cloke-deploy: ${route} -> ${code}"
  if [ "$code" != "200" ]; then
    echo "cloke-deploy: route ${route} did not return 200" >&2
    exit 1
  fi
done

# The live promo configuration must never become publicly readable.
config_code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 "${HEALTH_URL}/config.json" || true)"
echo "cloke-deploy: /config.json -> ${config_code} (expected 403)"
if [ "$config_code" != "403" ]; then
  echo "cloke-deploy: config.json is not blocked" >&2
  exit 1
fi

echo "cloke-deploy: ok commit=$COMMIT"
