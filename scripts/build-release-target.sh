#!/usr/bin/env bash
set -euo pipefail

kind="${1:?cli or cshared}"
: "${GOOS:?GOOS is required}"
: "${GOARCH:?GOARCH is required}"
: "${CGO_ENABLED:?CGO_ENABLED is required}"
: "${TARGET_NAME:?TARGET_NAME is required}"
version="${GITHUB_REF_NAME:-dev}"
safe_version="${version//[^A-Za-z0-9._-]/_}"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dist="$ROOT_DIR/dist"
build="$ROOT_DIR/build/$TARGET_NAME"
rm -rf "$dist" "$build"
mkdir -p "$dist" "$build"

os="$GOOS"
arch="$GOARCH"
cpu=""
if [ -n "${GOAMD64:-}" ]; then cpu="-$GOAMD64"; fi
base="phlogognosis-${safe_version}-${os}-${arch}${cpu}"

if [ "$kind" = "cli" ]; then
  ext=""
  if [ "$GOOS" = "windows" ]; then ext=".exe"; fi
  for cmd in phlogognosis-agent phlogognosis-demo; do
    out="$dist/${cmd}-${os}-${arch}${cpu}${ext}"
    if [ "$GOOS" = "windows" ] && [ -n "$cpu" ]; then
      out="$dist/${cmd}-${os}-${arch}${cpu}${ext}"
    fi
    CGO_ENABLED="$CGO_ENABLED" GOOS="$GOOS" GOARCH="$GOARCH" GOAMD64="${GOAMD64:-}" \
      go build -trimpath -ldflags '-s -w' -o "$out" "$ROOT_DIR/cmd/${cmd}"
  done
elif [ "$kind" = "cshared" ]; then
  if [ "$GOOS" != "linux" ] || [ "$GOARCH" != "amd64" ]; then
    echo "c-shared release target supports only linux/amd64 in this workflow" >&2
    exit 1
  fi
  if [ "$CGO_ENABLED" != "1" ]; then
    echo "c-shared requires CGO_ENABLED=1" >&2
    exit 1
  fi
  CGO_ENABLED=1 GOOS=linux GOARCH=amd64 GOAMD64=v1 \
    go build -trimpath -buildmode=c-shared -o "$dist/libphlogognosis.so" "$ROOT_DIR/cbindings"
  cp "$ROOT_DIR/cbindings/example.c.tmpl" "$dist/example.c"
else
  echo "unknown kind: $kind" >&2
  exit 1
fi

ls -la "$dist"
