#!/usr/bin/env bash
# Runs one job in a throwaway macOS or Linux virtual machine on Apple silicon.
# Settings are IMAGE, CPUS (4), MEMORY in MB (8192), TART_ARGS, those in lib.sh,
# SHARE, a folder that jobs find at /Volumes/My Shared Files/share, and KEEP,
# how many machines with failed jobs to keep.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
: "${IMAGE:?set IMAGE to a tart image}"
key_check

vm=$TESTPILOT_NAME kept=kept-$TESTPILOT_NAME
# testpilot open wants a shell in a copy of a machine that was kept.
if [ "${1:-}" = open ]; then vm=open-$vm IMAGE=$kept; fi

# A runner stopped by force leaves its machine behind, which could still take
# a job. So a pool notes each machine it makes in a folder of its own beside
# tart's, with the mark of the backend that made it. When the pool starts,
# those of this pool whose backend is gone are removed. A machine of testpilot
# try or open is never noted, nor is one that is kept.
note=
if [ -z "${1:-}" ]; then
  made=${TART_HOME:-$HOME/.tart}/testpilot/$POOL
  if [ -n "${TESTPILOT_SWEEP:-}" ]; then
    for old in "$made"/*; do
      left "$(cat "$old" 2>/dev/null)" || continue
      tart stop "${old##*/}" >/dev/null 2>&1 || true
      ! tart delete "${old##*/}" >/dev/null 2>&1 || echo "removed the machine ${old##*/}, which an earlier run of this pool left behind"
      rm -f "$old"
    done
  fi
  mkdir -p "$made"
  note=$made/$vm
  mark > "$note"
fi

trap 'tart stop "$vm" >/dev/null 2>&1 || true; tart delete "$vm" >/dev/null 2>&1 || true; [ -z "$note" ] || rm -f "$note"; owned' EXIT
trap 'exit 143' TERM INT

tart clone "$IMAGE" "$vm"
tart set "$vm" --cpu "${CPUS:-4}" --memory "${MEMORY:-8192}"
# The disk is soon thrown away, so the host need not wait until its data is
# safe, which is faster.
# shellcheck disable=SC2086
tart run --no-graphics --root-disk-opts=caching=cached,sync=none ${SHARE:+--dir="share:$SHARE"} ${TART_ARGS:-} "$vm" >/dev/null &
pid=$!

# Stop early if the machine does not start, rather than wait for its address.
until host=$(tart ip "$vm" 2>/dev/null); do
  kill -0 "$pid" 2>/dev/null || { echo "the VM exited while booting" >&2; exit 1; }
  sleep 0.5
done
port=22
guest_wait "$pid"
if [ "${1:-}" = open ]; then
  guest -t || [ $? != 255 ] # which is when ssh itself fails
  own=
  exit
fi
# testpilot try runs a command in a new machine.
if [ "${1:-}" = try ]; then
  own=
  guest "$2"
  exit
fi

rc=0
guest_run || rc=$?
[ "$rc" = 99 ] || exit "$rc"

# The job failed. Keep its machine, and drop the oldest.
if [ "${KEEP:-0}" -gt 0 ]; then
  guest sync </dev/null
  tart stop "$vm"
  wait "$pid" || true
  tart rename "$vm" "$kept"
  echo "::testpilot:: KEPT=yes"
  # shellcheck disable=SC2012
  ls -t "${TART_HOME:-$HOME/.tart}/vms" | grep -E "^${kept%-*-*}-[0-9]+-[^-]+$" |
    tail -n "+$((KEEP + 1))" | while read -r old; do tart delete "$old" || true; done
fi
