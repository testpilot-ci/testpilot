#!/usr/bin/env bash
# Runs one job in a QEMU virtual machine booted from a copy-on-write clone of
# DISK, which is deleted afterwards. Linux hosts run x86_64 guests with KVM,
# and Macs run arm64 guests with HVF.
# Settings are DISK, CPUS (4), MEMORY (8G), BASE_PORT (2200), DISK_IF (virtio),
# QEMU_BIN, QEMU_ARGS, and those in lib.sh.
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

case "$(uname -s)" in
  Linux)  machine=("${QEMU_BIN:-qemu-system-x86_64}" -machine q35 -accel kvm -cpu host) ;;
  Darwin) machine=("${QEMU_BIN:-qemu-system-aarch64}" -machine virt -accel hvf -cpu host
            -bios "$(brew --prefix qemu)/share/qemu/edk2-aarch64-code.fd") ;;
  *) echo "unsupported host: $(uname -s)" >&2; exit 1 ;;
esac

# User-mode networking gives the guest the internet. Only its sshd is
# reachable from the host, on 127.0.0.1.
# shellcheck disable=SC2086
"${machine[@]}" -smp "${CPUS:-4}" -m "${MEMORY:-8G}" -display none \
  -drive "file=$work/disk.qcow2,if=${DISK_IF:-virtio}" \
  -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$port-:22" \
  ${QEMU_ARGS:-} &
qpid=$!

guest_run 127.0.0.1 "$port" "$qpid"
