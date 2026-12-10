#!/usr/bin/env bash
# Runs one job in a throwaway macOS or Linux virtual machine on Apple silicon.
# Settings are IMAGE, CPUS (4), MEMORY_MB (8192), TART_ARGS, those in lib.sh,
# and SHARE, a folder that jobs find at /Volumes/My Shared Files/share.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
: "${IMAGE:?set IMAGE to a tart image}"

vm=$TESTPILOT_NAME
trap 'tart stop "$vm" >/dev/null 2>&1 || true; tart delete "$vm" >/dev/null 2>&1 || true' EXIT
trap 'exit 143' TERM INT

tart clone "$IMAGE" "$vm"
tart set "$vm" --cpu "${CPUS:-4}" --memory "${MEMORY_MB:-8192}"
# shellcheck disable=SC2086
tart run --no-graphics ${SHARE:+--dir="share:$SHARE"} ${TART_ARGS:-} "$vm" >/dev/null &
pid=$!

# Stop early if the machine does not start, rather than wait for its address.
until ip=$(tart ip "$vm" 2>/dev/null); do
  kill -0 "$pid" 2>/dev/null || { echo "the VM exited while booting" >&2; exit 1; }
  sleep 2
done
guest_run "$ip" 22 "$pid"
