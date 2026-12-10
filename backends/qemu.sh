#!/usr/bin/env bash
# Runs one job in a QEMU virtual machine booted from a copy-on-write clone of
# DISK, which is deleted afterwards. Guests of the host's own ARCH run at full
# speed, with KVM on Linux and HVF on a Mac, and others are emulated. On Linux,
# FIRST_CPU gives each slot cores of its own.
# Settings are DISK, ARCH (the host's), CPUS (4), FIRST_CPU, MEMORY (8G),
# BASE_PORT (2200), DISK_IF (virtio), QEMU_BIN, QEMU_ARGS, and those in lib.sh.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
: "${DISK:?set DISK to a base qcow2 image}"

port=$(( ${BASE_PORT:-2200} + TESTPILOT_SLOT ))
work=$(mktemp -d "${TMPDIR:-/tmp}/testpilot-qemu.XXXXXX")
qpid=
trap '[ -n "$qpid" ] && kill "$qpid" 2>/dev/null; wait 2>/dev/null; rm -rf "$work"' EXIT
trap 'exit 143' TERM INT

qemu-img create -q -f qcow2 -F qcow2 -b "$DISK" "$work/disk.qcow2"

qemu_machine
if [ -n "${FIRST_CPU:-}" ]; then
  mine=$(cores "${CPUS:-4}") || { echo "there are too few cores after FIRST_CPU for this slot" >&2; exit 1; }
  machine=(taskset -c "$mine" "${machine[@]}")
fi

# User-mode networking gives the guest the internet. Only its sshd is
# reachable from the host, on 127.0.0.1.
# shellcheck disable=SC2086
"${machine[@]}" -smp "${CPUS:-4}" -m "${MEMORY:-8G}" -display none \
  -drive "file=$work/disk.qcow2,if=${DISK_IF:-virtio}" \
  -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$port-:22" \
  ${QEMU_ARGS:-} &
qpid=$!

guest_run 127.0.0.1 "$port" "$qpid"
