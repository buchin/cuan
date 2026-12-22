#!/usr/bin/env bash
# Compile release binaries serially so they share Go's completed build cache.
set -euo pipefail

release_dir=${1:?release directory required}
release_linker_flags=${2-}

for component in server migrate runner; do
  if CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -v -trimpath \
      -ldflags "$release_linker_flags" -o "$release_dir/bin/cuan-$component" "./cmd/$component"; then
    :
  else
    build_status=$?
    echo "ERROR: cuan-$component build failed with exit code $build_status." >&2
    exit "$build_status"
  fi
done
echo "✓ Backend binaries compiled successfully."
