#!/usr/bin/env bash
# Builds an Ubuntu image for backends/qemu.sh, on a Linux host. The
# script, if given, runs in the guest to install whatever jobs need.
#
#   images/build-qemu.sh key image.qcow2 [script]
#
# Settings are ARCH (the host's), CPUS (4), MEMORY_MB (4096), DISK_SIZE (40G),
# BUILD_PORT (2299) and FETCH_MOST (3600), the seconds that Ubuntu's image
# may take to download.
set -euo pipefail
usage="usage: build-qemu.sh key image.qcow2 [script]"
SSH_KEY=${1:?$usage} image=${2:?$usage} script=${3:-}
here=$(cd "$(dirname "$0")" && pwd)
. "$here/../backends/lib.sh"
ends=yes
. "$here/guest/fetch.sh"
[ -z "$script" ] || [ -f "$script" ] || { echo "there is no script $script" >&2; exit 1; }
[ -f "$SSH_KEY" ] || ssh-keygen -q -t ed25519 -N '' -f "$SSH_KEY"

# The new image replaces the old one only when it is finished. Machines that
# are running keep the old one until they stop.
work=$(mktemp -d "$image.XXXXXX")
qpid=
# It waits for its machine alone, as a fetch that was stopped ends by itself.
trap 'ended=$?; [ -z "$qpid" ] || { kill "$qpid" 2>/dev/null; wait "$qpid"; } || true; rm -rf "$work"; owned' EXIT

qemu_machine
# It is some 600 MB, so it is given an hour, as a slow line at home may need,
# all of it to a try, as its sum is not checked and each try starts anew. Its
# parts are kept in the work folder, as /tmp may be in memory.
TMPDIR=$work FETCH_MOST=${FETCH_MOST:-3600} fetch "$work/disk" "https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-${ARCH/x64/amd64}.img"
qemu-img resize -q -f qcow2 "$work/disk" "${DISK_SIZE:-40G}"

# cloud-init reads its settings from a disk labelled cidata.
mkdir "$work/seed"
echo "instance-id: testpilot" > "$work/seed/meta-data"
cat > "$work/seed/user-data" <<END
#cloud-config
users:
  - name: runner
    sudo: ALL=(ALL) NOPASSWD:ALL
    shell: /bin/bash
    ssh_authorized_keys: ['$(cat "$SSH_KEY.pub")']
END

host=127.0.0.1 port=${BUILD_PORT:-2299} GUEST_USER=runner
"${machine[@]}" -smp "${CPUS:-4}" -m "${MEMORY_MB:-4096}M" -display none \
  -drive "file=$work/disk,format=qcow2,if=virtio,cache=unsafe" \
  -drive "driver=vvfat,dir=$work/seed,label=cidata,read-only=on,if=virtio" \
  -nic "user,model=virtio-net-pci,hostfwd=tcp:$host:$port-:22" &
qpid=$!

echo "Waiting for the guest to boot."
guest_wait "$qpid"
guest 'cloud-init status --wait >/dev/null || true; sudo touch /etc/cloud/cloud-init.disabled' </dev/null
tar -C "$here" -c guest | guest tar -x
guest "guest/setup-unix.sh '$(cat "$SSH_KEY.pub")'" </dev/null
# The script runs beside the guest folder's, so that it may use what they do.
[ -z "$script" ] || guest 'cat > guest/tools && chmod +x guest/tools && guest/tools </dev/null' < "$script"
guest rm -r guest </dev/null
guest sudo poweroff </dev/null || true
wait "$qpid"
qpid=
sync "$work/disk"
mv "$work/disk" "$image"
echo "Built $image."
finish
