#!/usr/bin/env bash
set -euo pipefail

kind="${1:?cli or cshared}"
: "${GOOS:?GOOS is required}"
: "${GOARCH:?GOARCH is required}"
: "${CGO_ENABLED:?CGO_ENABLED is required}"
: "${TARGET_NAME:?TARGET_NAME is required}"
version="${GITHUB_REF_NAME:-dev}"
safe_version="${version//[^A-Za-z0-9._-]/_}"
dist="dist"
build="build/$TARGET_NAME"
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
    CGO_ENABLED="$CGO_ENABLED" GOOS="$GOOS" GOARCH="$GOARCH" GOAMD64="${GOAMD64:-}" \
      go build -trimpath -ldflags '-s -w' -o "$build/${cmd}${ext}" "./cmd/${cmd}"
  done
  if [ "$GOOS" = "windows" ]; then
    (cd "$build" && zip -q "../${base}.zip" phlogognosis-agent.exe phlogognosis-demo.exe)
    (cd "$dist" && sha256sum "${base}.zip" > "${base}.zip.sha256")
  else
    tar -C "$build" -czf "$dist/${base}.tar.gz" phlogognosis-agent phlogognosis-demo
    (cd "$dist" && sha256sum "${base}.tar.gz" > "${base}.tar.gz.sha256")
  fi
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
    go build -trimpath -buildmode=c-shared -o "$build/libphlogognosis.so" ./cbindings
  cp "$build/libphlogognosis.so" "$build/libphlogognosis.h" "$build/example.c" "$dist/"
  cat > "$build/phlogognosis-c-shared-build-info.txt" <<INFO
project=phlogognosis
component=c-shared
version=$version
target=$TARGET_NAME
goos=linux
goarch=amd64
goamd64=v1
cgo=1
api=phlogo_version,phlogo_free_string,phlogo_node_identity_json,phlogo_score_components_json
INFO
  cp "$build/phlogognosis-c-shared-build-info.txt" "$dist/${base}-build-info.txt"
  (cd "$dist" && sha256sum "${base}"* > "${base}.SHA256SUMS")
else
  echo "unknown kind: $kind" >&2
  exit 1
fi

cat > "$dist/${base}-build-info.txt" <<INFO
project=phlogognosis
component=${kind}
version=$version
target=$TARGET_NAME
goos=$GOOS
goarch=$GOARCH
goamd64=${GOAMD64:-}
cgo=$CGO_ENABLED
go_version=$(go version | awk '{print $3}')
commands=phlogognosis-agent,phlogognosis-demo
INFO

ls -la "$dist"
