set -e
R="/mnt/s/apps/llm/agentwork/.tmp/phlogognosis-rebuild-20261211/target"
cd "$R"
rm -rf /tmp/phlogo-verify /tmp/cbind-verify
mkdir -p /tmp/phlogo-verify
tar -xzf build-release/phlogognosis-v0.1.0-reconstructed-linux-amd64-v1.tar.gz -C /tmp/phlogo-verify
file /tmp/phlogo-verify/phlogognosis-agent /tmp/phlogo-verify/phlogognosis-demo
/tmp/phlogo-verify/phlogognosis-agent -h >/dev/null || true
/tmp/phlogo-verify/phlogognosis-demo -h >/dev/null || true
mkdir -p /tmp/cbind-verify
cp build-release/libphlogognosis.so build-release/libphlogognosis.h build-release/example.c /tmp/cbind-verify/
cd /tmp/cbind-verify
cc example.c -L. -lphlogognosis -Wl,-rpath,. -o example
./example
