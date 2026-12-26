#!/usr/bin/env bash
# Build and package release artifacts in one isolated memory cgroup.
set -euo pipefail

release_dir=${1:?release directory required}
release_sha=${2:?release SHA required}
release_linker_flags=${3-}

# A Go compiler can leave several gigabytes in /tmp while building. Reclaim
# only stale, unreferenced Go temp trees before tests and compilation when the
# filesystem is under pressure; the pruner preserves active and unknown data.
go_temp_root="${CUAN_GO_BUILD_TEMP_ROOT:-${TMPDIR:-/tmp}}"
if [[ -z "${CUAN_GO_BUILD_TEMP_ROOT:-}" && -d /dev/shm && -w /dev/shm ]]; then
  tmp_free_kb="$(df -Pk "$go_temp_root" 2>/dev/null | awk 'END {print $4}')"
  shm_free_kb="$(df -Pk /dev/shm 2>/dev/null | awk 'END {print $4}')"
  if [[ "$tmp_free_kb" =~ ^[0-9]+$ && "$shm_free_kb" =~ ^[0-9]+$ ]] &&
      (( shm_free_kb >= 2 * 1024 * 1024 && shm_free_kb > tmp_free_kb )); then
    go_temp_root=/dev/shm
  fi
fi
mkdir -p "$go_temp_root"
export TMPDIR="$go_temp_root"
echo "==> Checking stale Go build temporary directories under $go_temp_root..."
python3 scripts/prune-go-build-temp.py --root "$go_temp_root" --min-free-gib 8 --apply

bash scripts/compile-release-binaries.sh "$release_dir" "$release_linker_flags"
ln -sf cuan-server "$release_dir/bin/cuan"
cp -aL web/dist "$release_dir/web/"
cp -a migrations "$release_dir/"
cp README.md "$release_dir/"

# Optional runtime installers travel with the verified release; they are not
# executed during ordinary deployment or bundled into provider profiles.
mkdir -p "$release_dir/runtime-tools"
cp scripts/setup-chat-browser-runtime.py scripts/setup-verification-php-runtime.py "$release_dir/runtime-tools/"

# Cryptographic commit-parent graph for activation, independent of a stale host
# repository cache. Only commit objects are packed; no source blobs or secrets.
git --no-replace-objects rev-list HEAD | git --no-replace-objects pack-objects --stdout > "$release_dir/source-commits.pack"
python3 - "$release_dir" "$release_sha" <<'PY'
import hashlib,json,pathlib,sys
root=pathlib.Path(sys.argv[1])
(root/'REVISION').write_text(sys.argv[2].strip()+'\n')
def sha256_file(path):
  digest = hashlib.sha256()
  with path.open('rb') as handle:
    for chunk in iter(lambda: handle.read(1024 * 1024), b''):
      digest.update(chunk)
  return digest.hexdigest()

checks={str(p.relative_to(root)):sha256_file(p) for p in root.rglob('*') if p.is_file() and not p.is_symlink() and p.name!='release.json'}
(root/'release.json').write_text(json.dumps({'sha':sys.argv[2],'sha256':checks,'features':{'project_workspace_revisions':1,'task_execution_worktrees':1,'inbox_worker':1}})+'\n')
PY
