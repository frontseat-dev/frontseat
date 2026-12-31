#!/bin/bash
# Run in the foreground on a trusted, single-user Apple Silicon host.
set -eu
cd "$(dirname "$0")/../.."
[[ $(uname -sm) == 'Darwin arm64' && $EUID != 0 ]] || exit 1
umask 077
root=/private/tmp/frontseat-grid.noindex
bin=target/grid/macos
mkdir -p "$bin"
cli="$PWD/dist/bin/frontseat"
[[ -x "$cli" ]] || { echo "Run mise run build first" >&2; exit 1; }
go build -o "$bin/" github.com/buildbarn/bb-remote-execution/cmd/{bb_worker,bb_runner}
# An exclusive directory protects the worker sockets and the fixed mount.
mkdir "$root"
pids=""
cleanup() {
  trap - EXIT TERM INT HUP
  for pid in $pids; do kill -TERM "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  # Never recursively remove a mounted filesystem.
  if ! rmdir "$root/build"; then
    echo "Could not remove $root/build. Check for a live NFS mount before restarting." >&2
    return 1
  fi
  rm -rf "$root"
}
trap cleanup EXIT
trap 'exit 0' TERM INT HUP
mkdir "$root"/{build,native,cache}
chflags hidden "$root"
touch "$root/.metadata_never_index"
cp grid/buildbarn/config/{macos.jsonnet,worker.jsonnet,common.libsonnet} "$root/"
printf '{"root":"%s","uid":%s,"gid":%s,"cpus":%s,"memory":%s}\n' "$root" "$EUID" "$(id -g)" \
  "$(sysctl -n hw.logicalcpu)" "$(sysctl -n hw.memsize)" > "$root/host.json"
for slot in observe plain egress; do
  dir=native
  if [[ $slot == observe ]]; then dir=build; fi
  cat > "$root/$slot.json" <<JSON
{
  "buildDirectoryPath": "$root/$dir",
  "grpcServers": [{"listenPaths":["$root/$slot.sock"],"authenticationPolicy":{"allow":{}}}],
  "setTmpdirEnvironmentVariable": true,
  "global": {}
}
JSON
  "$bin/bb_runner" "$root/$slot.json" &
  pids="$pids $!"
done
(cd "$root" && exec -a frontseat:native-runner-v2 "$cli") &
native_pid=$!
pids="$pids $native_pid"
while [[ ! -S "$root/services.sock" ]]; do
  kill -0 "$native_pid" || { echo "Native runner unavailable. Run mise run build from this checkout." >&2; exit 1; }
  sleep 0.1
done
"$bin/bb_worker" "$root/macos.jsonnet" &
pids="$pids $!"
echo "Starting native macOS runners for the local Compose grid. Press Ctrl-C to stop."
while sleep 1; do
  for pid in $pids; do kill -0 "$pid" || exit 1; done
done
