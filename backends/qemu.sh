#!/usr/bin/env bash
# Runs one job in a QEMU virtual machine booted from a copy-on-write clone of
# IMAGE, which is deleted afterwards. Guests of the host's own ARCH run at full
# speed, with KVM on Linux and HVF on a Mac, and others are emulated. On Linux,
# FIRST_CPU gives each slot cores of its own, if there are enough.
# Settings are IMAGE, ARCH (the host's), CPUS (4), FIRST_CPU, MEMORY in MB
# (8192), BASE_PORT (2200), DISK_IF (virtio), QEMU_BIN, QEMU_ARGS, those in
# lib.sh, SHARE, a folder that jobs on Linux find at /share, KEEP, how many
# machines with failed jobs to keep, and INSTANT (off), which starts Linux
# machines by resuming a saved one.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
. "$here/lib.sh"
: "${IMAGE:?set IMAGE to a base qcow2 image}"
key_check
state=${LOG_DIR:-logs}
[ "$state" != off ] || KEEP=0 INSTANT=off # they need somewhere to go
[[ $state = /* ]] || state=$PWD/$state
# A clone finds its disk from the folder it is in, which is not this one.
[[ $IMAGE = /* ]] || IMAGE=$PWD/$IMAGE
kept=$state/kept/$POOL saved=$state/saved/$POOL

# A runner stopped by force leaves its work folder behind, which can be as
# large as the image. So a pool's machine has its folder in the pool's own,
# with the mark of the backend that made it and of its QEMU. When the pool
# starts, those of this pool whose backend is gone are removed, and a QEMU of
# theirs that still runs is stopped. testpilot try and open keep theirs
# elsewhere. Where others can write too, as in /tmp, a folder of the pool's
# name that another user made is not ours to use.
ours=${TMPDIR:-/tmp}/testpilot-qemu/$POOL
own() { [ -O "$ours" ] && [ -O "${ours%/*}" ]; }
if [ -n "${TESTPILOT_SWEEP:-}" ] && own; then
  for old in "$ours"/*; do
    left "$(cat "$old/made" 2>/dev/null)" || continue
    ! runs "$(cat "$old/qemu" 2>/dev/null)" || kill "$mark_pid" 2>/dev/null || true
    ! rm -rf "$old" || echo "removed the folder of ${old##*/}, which an earlier run of this pool left behind"
  done
fi

host=127.0.0.1 port=$(( ${BASE_PORT:-2200} + TESTPILOT_SLOT ))
# QEMU would not start on a port that is taken, and whatever has the port
# would answer in the machine's place.
if (: < "/dev/tcp/$host/$port") 2>/dev/null; then
  echo "port $port is in use, so no machine can start on it. Give each qemu.sh pool a BASE_PORT of its own. A pool can try, open or check one thing at a time." >&2
  exit 1
fi
if [ -z "${1:-}" ]; then
  mkdir -p "$ours"
  own || { echo "$ours belongs to another user, so no machine is made in it" >&2; exit 1; }
  work=$ours/$TESTPILOT_NAME
  mkdir "$work"
  mark > "$work/made"
else
  work=$(mktemp -d "${TMPDIR:-/tmp}/testpilot-qemu.XXXXXX")
fi
qpid=
trap '[ -z "$qpid" ] || kill "$qpid" 2>/dev/null || true; wait || true; rm -rf "$work"; owned' EXIT
trap 'exit 143' TERM INT

clone() { qemu-img create -q -f qcow2 -F qcow2 -b "$1" "$2"; }

# User-mode networking gives the guest the internet. Only its sshd is
# reachable from the host, on 127.0.0.1.
qemu_machine
# shellcheck disable=SC2206
machine+=(-name testpilot,debug-threads=on -smp "${CPUS:-4}" -m "${MEMORY:-8192}M" -display none
  -nic "user,model=virtio-net-pci,hostfwd=tcp:$host:$port-:22" ${QEMU_ARGS:-})
if [ -n "${SHARE:-}" ]; then
  machine+=(-virtfs "local,path=$SHARE,mount_tag=share,security_model=mapped-xattr")
  GUEST_CMD="sudo mkdir -p /share && sudo mount -t 9p -o trans=virtio,msize=262144 share /share && $GUEST_CMD"
fi

# A saved machine is only good for ones just like it, whatever their slot.
like="$(uname -r) $IMAGE ${DISK_IF:-} ${machine[*]/$port/}"
mine=
if [ -n "${FIRST_CPU:-}" ] && mine=$(cores "${CPUS:-4}"); then machine=(taskset -c "$mine" "${machine[@]}"); fi

# boot starts the machine on the disk $1. Most disks are soon thrown away, so
# the host need not wait until their data is safe, which is much faster.
cache=unsafe
boot() { exec "${machine[@]}" -drive "file=$1,if=${DISK_IF:-virtio},cache=$cache" "${@:2}"; }

# spread keeps each of the guest's cores on one of the host's. Linux does not
# spread work over cores set aside with isolcpus, so it would all end up on the
# first. They are up soon after QEMU starts.
spread() {
  local core thread i=0
  for core in ${mine//,/ }; do
    for _ in $(seq 50); do
      thread=$(grep -ls "^CPU $i/" "/proc/$qpid/task/"*/comm || true)
      [ -z "$thread" ] || break
      sleep 0.1
    done
    [ -z "$thread" ] || taskset -cp "$core" "$(basename "${thread%/comm}")" >/dev/null
    i=$((i + 1))
  done
}

# testpilot open wants a shell in a copy of a machine that was kept.
if [ "${1:-}" = open ]; then
  old=$kept/$TESTPILOT_NAME
  [ -f "$old" ] || { echo "that machine is no longer kept" >&2; exit 1; }
  [ ! "$IMAGE" -nt "$old.base" ] || { echo "IMAGE has been rebuilt since, so that machine is lost" >&2; exit 1; }
  clone "$old" "$work/disk"
  boot "$work/disk" &
  qpid=$!
  guest_wait "$qpid"
  guest -t || [ $? != 255 ] # which is when ssh itself fails
  own=
  exit
fi

# save boots a machine from IMAGE and saves it, memory and all, unless the one
# there is already like it. One slot does this while the others wait.
save() {
  like="$(stat -c %Y "$IMAGE") $like"
  mkdir -p "$state/saved"
  exec 8>"$saved.lock"
  flock 8
  if [ "$(cat "$saved/like" 2>/dev/null)" != "$like" ]; then
    rm -rf "$saved"
    mkdir -p "$saved"
    clone "$IMAGE" "$saved/disk"
    mkfifo "$saved/monitor"
    exec 9<>"$saved/monitor"
    cache=writeback boot "$saved/disk" -monitor stdio <&9 >/dev/null 8>&- &
    qpid=$!
    guest_wait "$qpid"
    guest 'systemctl is-system-running --wait >/dev/null; sync' </dev/null
    printf '%s\n' 'migrate_set_parameter max-bandwidth 10G' "migrate \"exec:cat > '$saved/memory'\"" quit >&9
    wait "$qpid"
    qpid=
    exec 9>&-
    [ -s "$saved/memory" ] || { echo "this machine cannot be saved, so INSTANT will not work" >&2; exit 1; }
    echo "$like" > "$saved/like"
  fi
  exec 8>&-
}

# Two machines resumed from one have the same clock and the same random
# numbers to come, so each gets its own before anything else.
wake='read -r now seed; sudo date -s "@$now" >/dev/null
echo "$seed" | sudo python3 -c "
import fcntl, sys
f = open(\"/dev/urandom\", \"wb\", 0)
f.write(sys.stdin.buffer.read())
fcntl.ioctl(f, 0x5207)  # RNDRESEEDCRNG"'

touch -r "$IMAGE" "$work/base"
if [ "${INSTANT:-off}" = on ]; then
  save
  clone "$saved/disk" "$work/disk"
  boot "$work/disk" -incoming "exec:cat '$saved/memory'" &
  qpid=$!
  mark "$qpid" > "$work/qemu"
  spread
  # It answers within a second or so.
  patience=1 guest_wait "$qpid" || { rm -f "$saved/like"; exit 1; }
  echo "$(date +%s.%N) $(head -c 32 /dev/urandom | base64)" | guest "$wake"
else
  clone "$IMAGE" "$work/disk"
  boot "$work/disk" &
  qpid=$!
  mark "$qpid" > "$work/qemu"
  spread
  guest_wait "$qpid"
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

# The job failed. Keep its disk, and drop the oldest.
if [ "${KEEP:-0}" -gt 0 ]; then
  guest sync </dev/null || true # Windows has no sync
  kill "$qpid"
  wait "$qpid" || true
  qpid=
  qemu-img rebase -f qcow2 -F qcow2 -b "$IMAGE" "$work/disk"
  mkdir -p "$kept"
  mv "$work/base" "$kept/$TESTPILOT_NAME.base"
  mv "$work/disk" "$kept/$TESTPILOT_NAME"
  echo "::testpilot:: KEPT=yes"
  # shellcheck disable=SC2012
  ls -t "$kept" | grep -v '\.base$' | tail -n "+$((KEEP + 1))" | while read -r old; do rm -f "$kept/$old" "$kept/$old.base"; done
fi
