set -e
R="/mnt/s/apps/llm/agentwork/.tmp/phlogognosis-rebuild-20261211/target"
cd "$R"
rm -rf build-release
mkdir -p build-release
export GITHUB_REF_NAME=v0.1.0-reconstructed
export GOTMPDIR=/home/takomi/tmp-go
mkdir -p "$GOTMPDIR"
build_target() {
  name="$1"; goos="$2"; goarch="$3"; amd64="$4"; cgo="$5"; kind="$6"
  mkdir -p "build-release/$name"
  (cd "$R" && GOOS="$goos" GOARCH="$goarch" GOAMD64="$amd64" CGO_ENABLED="$cgo" TARGET_NAME="$name" GOTMPDIR="${GOTMPDIR:-/tmp}" bash "$R/scripts/build-release-target.sh" "$kind" >/dev/null)
  cp "$R"/dist/* build-release/
  rm -rf "$R/dist" "$R/build/$name"
}
for v in v1 v2 v3; do
  build_target "linux-amd64-$v" linux amd64 "$v" 0 cli
  build_target "windows-amd64-$v" windows amd64 "$v" 0 cli
  build_target "darwin-amd64-$v" darwin amd64 "$v" 0 cli
done
build_target linux-arm64 linux arm64 "" 0 cli
build_target darwin-arm64 darwin arm64 "" 0 cli
build_target c-shared-linux-amd64-v1 linux amd64 v1 1 cshared
echo "=== built files"
find build-release -maxdepth 1 -type f -printf "%f %s\n" | sort
