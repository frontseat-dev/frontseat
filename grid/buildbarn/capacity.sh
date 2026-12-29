#!/bin/sh
# Read the VM's capacity rather than the Docker client's host.
set -eu
docker info --format '{"cpus":{{.NCPU}},"memory":{{.MemTotal}}}' > target/grid/host.json.tmp
# The worker reads this bind mount as UID 65532, even under umask 077.
chmod 0644 target/grid/host.json.tmp
mv target/grid/host.json.tmp target/grid/host.json
