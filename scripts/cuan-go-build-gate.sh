#!/usr/bin/env bash
# Installed as "go" in Cuan's native child-process PATH on shared hosts.
set -euo pipefail

gate_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
IFS=: read -ra search_dirs <<< "$PATH"
go_binary=
for dir in "${search_dirs[@]}"; do
  candidate="${dir:-.}/go"
  if [[ -x "$candidate" && ! -d "$candidate" && ! "$candidate" -ef "$gate_dir/go" ]]; then
    go_binary=$candidate
    break
  fi
done
if [[ -z "$go_binary" ]]; then
  echo 'Go is unavailable on this runner.' >&2
  exit 127
fi

global_flags=()
case "${1:-}" in
  -C)
    if (( $# > 1 )); then
      global_flags=("$1" "$2")
      shift 2
    fi
    ;;
  -C=*)
    global_flags=("$1")
    shift
    ;;
esac

go_parallel="${CUAN_GO_BUILD_PARALLEL:-}"
if [[ ! "$go_parallel" =~ ^[1-9][0-9]*$ ]]; then
  go_parallel=1
  if [[ -r /proc/meminfo ]] && command -v nproc >/dev/null 2>&1; then
    mem_total_kb=$(awk '/^MemTotal:/ { print $2; exit }' /proc/meminfo 2>/dev/null || true)
    cpu_count=$(nproc 2>/dev/null || echo 1)
    if [[ "$mem_total_kb" =~ ^[0-9]+$ && "$cpu_count" =~ ^[0-9]+$ ]] && (( mem_total_kb >= 4194304 && cpu_count >= 2 )); then
      go_parallel=2
    fi
  fi
fi

case "${1:-}" in
  build|test|run|vet|install)
    # Test binaries and go run programs can invoke Go themselves. A live
    # ancestor bearing this lock may reenter without waiting on itself.
    ancestor=$PPID
    owner=${CUAN_GO_BUILD_LOCK_PID:-}
    while [[ -n "$owner" && "$ancestor" -gt 1 ]]; do
      if [[ "$ancestor" == "$owner" ]]; then
        exec "$go_binary" "${global_flags[@]}" "$1" "-p=${go_parallel}" "${@:2}"
      fi
      if [[ ! -r "/proc/$ancestor/status" ]]; then
        break
      fi
      if ! ancestor=$(awk '$1 == "PPid:" { print $2 }' "/proc/$ancestor/status"); then
        break
      fi
      [[ "$ancestor" =~ ^[0-9]+$ ]] || break
    done
    exec 9<"$gate_dir/build.lock"
    if ! /usr/bin/flock --exclusive --nonblock 9; then
      echo 'Waiting for the current Go build or test on this host.' >&2
      /usr/bin/flock --exclusive 9
    fi
    export CUAN_GO_BUILD_LOCK_PID=$$
    exec "$go_binary" "${global_flags[@]}" "$1" "-p=${go_parallel}" "${@:2}"
    ;;
  *)
    exec "$go_binary" "${global_flags[@]}" "$@"
    ;;
esac
