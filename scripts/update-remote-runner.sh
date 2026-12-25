#!/usr/bin/env bash
set -euo pipefail

# Architecture-verified, zero-kill auto-updater for remote Cuan runners (e.g. InstaBox).
# Compares the live server commit from $SERVER_URL/healthz against the active
# releases/<short_sha>/cuan-runner symlink, builds locally for the host OS/arch
# when behind (or when the binary fails architecture/probe checks), swaps the
# symlink atomically, and restarts the service only when no worker-task is active.

SERVER_URL="${CUAN_SERVER_URL:-https://app.cuan.work}"
REPO_URL="${CUAN_REPO_URL:-https://github.com/buchin/cuan.git}"
REPO_BRANCH="${CUAN_REPO_BRANCH:-dev}"
BASE_DIR="${CUAN_RUNNER_HOME:-/data/home/cuan}"
BIN_DIR="${BASE_DIR}/bin"
RELEASES_DIR="${BIN_DIR}/releases"
SRC_DIR="${BASE_DIR}/src-cuan"
SYMLINK="${BIN_DIR}/cuan-runner"
SERVICE_NAME="${CUAN_RUNNER_SERVICE:-cuan-runner}"
LOCK_FILE="${BASE_DIR}/.update-runner.lock"
KEEP_RELEASES=3

mkdir -p "${RELEASES_DIR}"
exec 9>"${LOCK_FILE}"
if ! flock -n 9; then
  echo "[updater] another update is already running; skipping."
  exit 0
fi

# When idle, prune old task workspaces (>7 days) to keep small remote disks healthy.
# Never touch hidden lock directories or the shared verification snapshot cache.
prune_old_workspaces() {
  local ws_dir="${BASE_DIR}/workspaces"
  [[ -d "${ws_dir}" ]] || return 0
  pgrep -f "cuan-runner worker-task" >/dev/null 2>&1 && return 0
  find "${ws_dir}" -mindepth 1 -maxdepth 1 -type d \
    ! -name '.*' ! -name 'verification' -mtime +7 -exec rm -rf {} + 2>/dev/null || true
}
prune_old_workspaces

UNAME_M="$(uname -m)"
case "${UNAME_M}" in
  x86_64|amd64)
    GO_ARCH="amd64"
    ELF_ARCH="x86-64"
    ;;
  aarch64|arm64)
    GO_ARCH="arm64"
    ELF_ARCH="ARM aarch64"
    ;;
  *)
    echo "[updater] unsupported host architecture: ${UNAME_M}" >&2
    exit 1
    ;;
esac

verify_binary() {
  local bin="$1"
  [[ -x "${bin}" ]] || return 1
  local info
  info="$(file -Lb "${bin}" 2>/dev/null || true)"
  [[ "${info}" == *"ELF 64-bit"* && "${info}" == *"${ELF_ARCH}"* ]] || {
    echo "[updater] binary architecture mismatch for ${bin}: ${info}" >&2
    return 1
  }
  "${bin}" --version >/dev/null 2>&1 || {
    echo "[updater] binary --version probe failed for ${bin}" >&2
    return 1
  }
  return 0
}

HEALTH_JSON="$(curl -fsSL --max-time 15 "${SERVER_URL%/}/healthz")"
TARGET_SHA="$(python3 -c 'import json,sys; print(json.load(sys.stdin).get("commit_sha","").strip())' <<< "${HEALTH_JSON}")"
if [[ ! "${TARGET_SHA}" =~ ^[0-9a-f]{7,40}$ ]]; then
  echo "[updater] invalid commit_sha from ${SERVER_URL%/}/healthz: ${TARGET_SHA}" >&2
  exit 1
fi
SHORT_SHA="${TARGET_SHA:0:8}"

CURRENT_TARGET="$(readlink "${SYMLINK}" 2>/dev/null || true)"
DESIRED_TARGET="releases/${SHORT_SHA}/cuan-runner"
CURRENT_OK=false
if [[ -e "${SYMLINK}" ]] && verify_binary "${SYMLINK}"; then
  CURRENT_OK=true
fi

if [[ "${CURRENT_TARGET}" == "${DESIRED_TARGET}" && "${CURRENT_OK}" == "true" ]]; then
  # If a previous tick flipped the symlink while a worker-task was active,
  # restart the supervisor now once idle so the running PID matches disk.
  MAIN_PID="$(systemctl show -p MainPID --value "${SERVICE_NAME}" 2>/dev/null || echo 0)"
  if [[ "${MAIN_PID}" -gt 0 ]]; then
    RUNNING_EXE="$(readlink "/proc/${MAIN_PID}/exe" 2>/dev/null || true)"
    EXPECTED_EXE="$(readlink -f "${SYMLINK}" 2>/dev/null || true)"
    if [[ -n "${RUNNING_EXE}" && -n "${EXPECTED_EXE}" && "${RUNNING_EXE}" != "${EXPECTED_EXE}" ]]; then
      if pgrep -f "cuan-runner worker-task" >/dev/null 2>&1; then
        echo "[updater] worker-task still active; deferring ${SERVICE_NAME} restart until idle."
        exit 0
      fi
      sudo -n systemctl restart "${SERVICE_NAME}"
      echo "[updater] restarted ${SERVICE_NAME} to match ${SHORT_SHA}"
    fi
  fi
  exit 0
fi

RELEASE_DIR="${RELEASES_DIR}/${SHORT_SHA}"
RELEASE_BIN="${RELEASE_DIR}/cuan-runner"
STATE_FILE="${BASE_DIR}/.runner-commit-sha"
CURRENT_BUILT_SHA="$(cat "${STATE_FILE}" 2>/dev/null || true)"

runner_relevant_change() {
  local old_sha="$1"
  local new_sha="$2"
  [[ -n "${old_sha}" && "${old_sha}" =~ ^[0-9a-f]{7,40}$ ]] || return 0
  local changed
  if ! changed="$(git -C "${SRC_DIR}" diff --name-only "${old_sha}" "${new_sha}" 2>/dev/null)"; then
    # Shallow history miss or unknown commit: rebuild to stay safe.
    return 0
  fi
  if [[ -z "${changed}" ]]; then
    return 1
  fi
  # Ignore docs, frontend, server-only, and *_test.go files.
  if printf '%s\n' "${changed}" | grep -v '_test\.go$' | grep -Eq '^(go\.(mod|sum)$|cmd/runner/|internal/(agent|config|diagnostics|executionpolicy|git|project|prompt|runner|task|taskcli|terminal)/)'; then
    return 0
  fi
  return 1
}

if [[ "${CURRENT_OK}" == "true" && "${CURRENT_BUILT_SHA}" == "${TARGET_SHA}" ]]; then
  MAIN_PID="$(systemctl show -p MainPID --value "${SERVICE_NAME}" 2>/dev/null || echo 0)"
  if [[ "${MAIN_PID}" -gt 0 ]]; then
    RUNNING_EXE="$(readlink "/proc/${MAIN_PID}/exe" 2>/dev/null || true)"
    EXPECTED_EXE="$(readlink -f "${SYMLINK}" 2>/dev/null || true)"
    if [[ -n "${RUNNING_EXE}" && -n "${EXPECTED_EXE}" && "${RUNNING_EXE}" != "${EXPECTED_EXE}" ]]; then
      if pgrep -f "cuan-runner worker-task" >/dev/null 2>&1; then
        exit 0
      fi
      sudo -n systemctl restart "${SERVICE_NAME}"
      echo "[updater] restarted ${SERVICE_NAME} to match ${CURRENT_TARGET}"
    fi
  fi
  exit 0
fi

if [[ ! -e "${RELEASE_BIN}" ]] || ! verify_binary "${RELEASE_BIN}"; then
  echo "[updater] checking cuan-runner ${SHORT_SHA} (linux/${GO_ARCH})..."
  if [[ ! -d "${SRC_DIR}/.git" ]]; then
    git clone --depth 20 --branch "${REPO_BRANCH}" "${REPO_URL}" "${SRC_DIR}"
  fi
  git -C "${SRC_DIR}" fetch --depth 20 origin "${TARGET_SHA}" 2>/dev/null || \
    git -C "${SRC_DIR}" fetch --depth 20 origin "${REPO_BRANCH}"
  if git -C "${SRC_DIR}" cat-file -e "${TARGET_SHA}^{commit}" 2>/dev/null; then
    git -C "${SRC_DIR}" checkout --force --detach "${TARGET_SHA}"
  else
    git -C "${SRC_DIR}" checkout --force --detach "origin/${REPO_BRANCH}"
  fi

  if [[ "${CURRENT_OK}" == "true" ]] && ! runner_relevant_change "${CURRENT_BUILT_SHA}" "${TARGET_SHA}"; then
    echo "[updater] no non-test runner changes between ${CURRENT_BUILT_SHA:0:8} and ${SHORT_SHA}; skipping rebuild."
    printf '%s\n' "${TARGET_SHA}" > "${STATE_FILE}"
    exit 0
  fi

  echo "[updater] building cuan-runner ${SHORT_SHA} (linux/${GO_ARCH})..."
  mkdir -p "${RELEASE_DIR}"
  TMP_BIN="${RELEASE_DIR}/.cuan-runner.tmp.$$"
  trap 'rm -f "${TMP_BIN:-}"' EXIT

  (
    cd "${SRC_DIR}"
    CGO_ENABLED=0 GOOS=linux GOARCH="${GO_ARCH}" go build -trimpath -o "${TMP_BIN}" ./cmd/runner
  )
  chmod 0755 "${TMP_BIN}"
  verify_binary "${TMP_BIN}"
  mv -f "${TMP_BIN}" "${RELEASE_BIN}"
fi

# Atomic symlink flip.
TMP_LINK="${BIN_DIR}/.cuan-runner.link.$$"
ln -sfn "${DESIRED_TARGET}" "${TMP_LINK}"
mv -Tf "${TMP_LINK}" "${SYMLINK}"
printf '%s\n' "${TARGET_SHA}" > "${STATE_FILE}"
echo "[updater] switched ${SYMLINK} -> ${DESIRED_TARGET}"

# Zero-kill safe restart: only restart supervisor when no worker-task is active.
if pgrep -f "cuan-runner worker-task" >/dev/null 2>&1; then
  echo "[updater] worker-task active; deferring ${SERVICE_NAME} restart until next idle tick."
  exit 0
fi

sudo -n systemctl restart "${SERVICE_NAME}"
echo "[updater] restarted ${SERVICE_NAME} on ${SHORT_SHA}"

# Keep the most recent healthy release directories (never delete the active one).
mapfile -t old_dirs < <(ls -1dt "${RELEASES_DIR}"/*/ 2>/dev/null | grep -v "bad-" | tail -n +$((KEEP_RELEASES + 1)) || true)
for d in "${old_dirs[@]}"; do
  base="$(basename "${d}")"
  if [[ "${base}" != "${SHORT_SHA}" ]]; then
    rm -rf "${d}"
  fi
done
