# Shared by the backends. A guest image must run sshd,
# accept SSH_KEY for GUEST_USER, and provide GUEST_CMD, which reads the
# runner configuration on standard input. See images/guest.
SSH_KEY="${SSH_KEY:-$HOME/.ssh/testpilot}"
GUEST_USER="${GUEST_USER:-runner}"
GUEST_CMD="${GUEST_CMD:-start-runner}"

# Each guest is a fresh clone of our own image on a private address, so
# there is no host key worth remembering.
ssh_opts=(-i "$SSH_KEY" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no
  -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5
  -o ServerAliveInterval=30 -o BatchMode=yes)

# cores prints a slot's own share of the cores, so that a job sees the right
# count in nproc and slots do not crowd each other. They come in order from
# the cores Testpilot may run on, starting at FIRST_CPU, and may have gaps in
# their numbers. It fails if there are too few.
cores() {
  local range cpu allowed=() mine
  for range in $(taskset -cp $$ | sed 's/.*: //; s/,/ /g'); do
    for cpu in $(seq "${range%-*}" "${range#*-}"); do
      if (( cpu >= ${FIRST_CPU:-0} )); then allowed+=("$cpu"); fi
    done
  done
  mine=("${allowed[@]:TESTPILOT_SLOT * $1:$1}")
  (( ${#mine[@]} == $1 )) && (IFS=,; echo "${mine[*]}")
}

# qemu_machine sets machine to the start of a QEMU command for a guest of
# ARCH, x64 or arm64. One unlike the host is emulated, which is slow.
qemu_machine() {
  local host cpu=(-accel tcg,thread=multi -cpu max) firmware f
  host=$(uname -m | sed 's/aarch64/arm64/; s/x86_64/x64/')
  ARCH=${ARCH:-$host}
  if [ "$ARCH" = "$host" ]; then
    case "$(uname -s)" in Darwin) cpu=(-accel hvf -cpu host) ;; *) cpu=(-accel kvm -cpu host) ;; esac
  fi
  case "$ARCH" in
    x64) machine=("${QEMU_BIN:-qemu-system-x86_64}" -machine q35) ;;
    arm64)
      for f in /usr/share/qemu-efi-aarch64/QEMU_EFI.fd /usr/share/edk2/aarch64/QEMU_EFI.fd /opt/homebrew/share/qemu/edk2-aarch64-code.fd; do
        if [ -f "$f" ]; then firmware=$f; fi
      done
      # Emulated pointer authentication is slow unless it is simplified.
      cpu=("${cpu[@]/%max/max,pauth-impdef=on}")
      : "${firmware:?arm64 guests need the package qemu-efi-aarch64}"
      machine=("${QEMU_BIN:-qemu-system-aarch64}" -machine virt -bios "$firmware") ;;
    *) echo "ARCH must be x64 or arm64, not $ARCH" >&2; return 1 ;;
  esac
  machine+=("${cpu[@]}")
}

# guest_run waits for the guest's sshd, then runs one job. Testpilot stops a
# guest that takes longer than BOOT_TIMEOUT. The runner configuration goes
# over standard input so that it never shows up in ps.
guest_run() {
  local host=$1 port=$2 pid=$3
  until ssh "${ssh_opts[@]}" -p "$port" "$GUEST_USER@$host" exit 0 </dev/null 2>/dev/null; do
    kill -0 "$pid" 2>/dev/null || { echo "the VM exited while booting" >&2; return 1; }
    sleep 3
  done
  printf '%s\n' "$TESTPILOT_KEY" | ssh "${ssh_opts[@]}" -p "$port" "$GUEST_USER@$host" "$GUEST_CMD"
}
