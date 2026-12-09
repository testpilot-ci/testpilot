#!/usr/bin/env bash
# Builds an Ubuntu image for backends/qemu.sh, on a Linux host with KVM. The
# script, if given, runs in the guest to install whatever jobs need.
#
#   images/build-qemu.sh key disk.qcow2 [script]
#
# Settings are CPUS (4), MEMORY (4G), DISK_SIZE (40G) and BUILD_PORT (2299).
set -euo pipefail
usage="usage: build-qemu.sh key disk.qcow2 [script]"
SSH_KEY=${1:?$usage} disk=${2:?$usage} script=${3:-}
here=$(cd "$(dirname "$0")" && pwd)
. "$here/../backends/lib.sh"
[ -z "$script" ] || [ -f "$script" ] || { echo "there is no script $script" >&2; exit 1; }
[ -f "$SSH_KEY" ] || ssh-keygen -q -t ed25519 -N '' -f "$SSH_KEY"

# The new disk replaces the old one only when it is finished. Machines that
# are running keep the old one until they stop.
work=$(mktemp -d "$disk.XXXXXX")
qpid=
trap '[ -n "$qpid" ] && kill "$qpid" 2>/dev/null; wait 2>/dev/null; rm -rf "$work"' EXIT

curl -fL --progress-bar https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img -o "$work/disk"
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

port=${BUILD_PORT:-2299}
qemu-system-x86_64 -machine q35 -accel kvm -cpu host -smp "${CPUS:-4}" -m "${MEMORY:-4G}" -display none \
  -drive "file=$work/disk,format=qcow2,if=virtio" \
  -drive "driver=vvfat,dir=$work/seed,label=cidata,read-only=on,if=virtio" \
  -nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$port-:22" &
qpid=$!

guest() { ssh "${ssh_opts[@]}" -p "$port" runner@127.0.0.1 "$@"; }
echo "Waiting for the guest to boot."
for _ in $(seq 100); do
  kill -0 "$qpid" 2>/dev/null || { echo "the VM exited while booting" >&2; exit 1; }
  guest exit 0 </dev/null 2>/dev/null && break
  sleep 3
done
guest 'cloud-init status --wait >/dev/null || true; sudo touch /etc/cloud/cloud-init.disabled' </dev/null
tar -C "$here" -c guest | guest tar -x
guest "guest/setup-unix.sh '$(cat "$SSH_KEY.pub")' && rm -r guest" </dev/null
[ -z "$script" ] || guest 'cat > /tmp/tools && chmod +x /tmp/tools && /tmp/tools </dev/null' < "$script"
guest sudo poweroff </dev/null || true
wait "$qpid"
qpid=
mv "$work/disk" "$disk"
echo "Built $disk."
