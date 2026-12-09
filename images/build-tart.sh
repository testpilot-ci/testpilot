#!/usr/bin/env bash
# Builds a macOS image for backends/tart.sh, on a Mac with Apple silicon. The
# script, if given, runs in the guest to install whatever jobs need.
#
#   images/build-tart.sh key image [script]
#
# The only setting is BASE, the Cirrus Labs image to start from.
set -euo pipefail
usage="usage: build-tart.sh key image [script]"
key=${1:?$usage} image=${2:?$usage} script=${3:-}
here=$(cd "$(dirname "$0")" && pwd)
[ -z "$script" ] || [ -f "$script" ] || { echo "there is no script $script" >&2; exit 1; }
[ -f "$key" ] || ssh-keygen -q -t ed25519 -N '' -f "$key"

# The new image replaces the old one only when it is finished.
new=$image-new
trap 'tart stop "$new" >/dev/null 2>&1 || true; tart delete "$new" >/dev/null 2>&1 || true' EXIT
tart delete "$new" >/dev/null 2>&1 || true
tart clone "${BASE:-ghcr.io/cirruslabs/macos-tahoe-xcode:latest}" "$new"
tart run --no-graphics "$new" >/dev/null 2>&1 &

# Cirrus Labs images carry an agent that runs commands without a password.
guest() { tart exec -i "$new" sudo -Hiu admin "$@"; }
echo "Waiting for the guest to boot."
for _ in $(seq 100); do
  guest true </dev/null >/dev/null 2>&1 && break
  sleep 3
done
tar -C "$here" -c guest | guest tar -x -C /Users/admin
guest /Users/admin/guest/setup-unix.sh "$(cat "$key.pub")" </dev/null
guest rm -r /Users/admin/guest </dev/null
if [ -n "$script" ]; then
  guest tee /tmp/tools < "$script" >/dev/null
  guest chmod +x /tmp/tools </dev/null
  guest /tmp/tools </dev/null
fi
guest sync </dev/null
tart stop "$new"
tart delete "$image" >/dev/null 2>&1 || true
tart rename "$new" "$image"
echo "Built $image."
