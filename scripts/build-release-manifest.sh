#!/usr/bin/env bash
set -euo pipefail
src="${1:?artifact dir required}"
out="${2:?output file required}"
: > "$out"
for f in "$src"/*; do
  [ -f "$f" ] || continue
  printf '%s  %s\n' "$(sha256sum "$f" | awk '{print $1}')" "$(basename "$f")" >> "$out"
done
