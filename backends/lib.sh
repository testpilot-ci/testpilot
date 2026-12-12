# Shared by the backends. A guest image must run sshd,
# accept SSH_KEY for GUEST_USER, and provide GUEST_CMD, which reads the
# runner configuration on standard input. See images/guest.
SSH_KEY="${SSH_KEY:-$HOME/.ssh/testpilot}"
GUEST_USER="${GUEST_USER:-runner}"
GUEST_CMD="${GUEST_CMD:-start-runner}"

# testpilot try and open pass on what a backend exits with, as the status of
# what ran in the machine. A backend that fails before anything ran there
# exits with 125, as docker run does, so that nobody takes its failure for a
# failed test. It empties own once the status is the machine's to give, and
# ends an EXIT trap of its own with owned.
own=
case ${1:-} in try | open) own=125 ;; esac
owned() { [ -z "$own" ] || exit "$own"; }
trap owned EXIT

# Each guest is a fresh clone of our own image on a private address, so
# there is no host key worth remembering. It runs untried code, so nothing
# in your own ssh settings, such as a forwarded agent, may reach it.
ssh_opts=(-F /dev/null -i "$SSH_KEY" -o IdentitiesOnly=yes -o StrictHostKeyChecking=no
  -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=60
  -o ServerAliveInterval=30 -o BatchMode=yes)

# key_check fails at once if SSH_KEY cannot be read. Without it the only sign
# is a guest that never answers.
key_check() { [ -r "$SSH_KEY" ] || { echo "SSH_KEY is $SSH_KEY, which cannot be read" >&2; return 1; }; }

# A pool that is stopped by force leaves machines behind, and one of them
# could still take a job. So a backend marks each machine a pool has it make,
# and when Testpilot sets TESTPILOT_SWEEP, which it does for the first machine
# after a pool starts, the backend removes those of its pool that were left.
# mark prints who made a machine, which is this host, a process's number, by
# default our own, and when that process began. The number alone could be some
# other process's by now. runs is true for a mark whose process still runs
# here, and left for one whose process is gone. Neither is true for a mark of
# another host, or for what is no mark of ours. born prints when a process
# began, and nothing for one that is gone. On Linux that is the boot's id and
# the tick of the boot it began at, from /proc, which never move while the
# host is up, where the time ps gives can move a second when the clock is set.
# The boot's id tells it from a process of an earlier boot that had the same
# number and began at the same tick. A command's name may hold spaces and
# brackets, so the fields are counted after the last bracket. Elsewhere it is
# the time ps gives, with one space between its words, which is why that is
# not quoted.
# shellcheck disable=SC2005,SC2046
born() {
  local stat fields
  if [ -e /proc/self/stat ]; then
    stat=$(cat "/proc/$1/stat" 2>/dev/null) || return 0
    read -ra fields <<<"${stat##*)}"
    echo "$(cat /proc/sys/kernel/random/boot_id) ${fields[19]}"
  else
    echo $(LC_ALL=C ps -o lstart= -p "$1" 2>/dev/null)
  fi
}
this_host() { hostname | cut -d. -f1 | tr '[:upper:]' '[:lower:]'; }
mark() { echo "$(this_host) ${1:-$$} $(born "${1:-$$}")"; }
marked() { read -r mark_host mark_pid mark_born <<<"$1"; [ -n "$mark_born" ] && [ "$mark_host" = "$(this_host)" ]; }
runs() { marked "$1" && [ "$(born "$mark_pid")" = "$mark_born" ]; }
left() { marked "$1" && [ "$(born "$mark_pid")" != "$mark_born" ]; }

# cores prints a slot's own share of the cores, so that a job sees the right
# count in nproc and slots do not crowd each other. They come in order from
# the cores Testpilot may run on, starting at FIRST_CPU, and may have gaps in
# their numbers. Slots share when there are too few for all of them, and it
# fails if there are too few for one.
cores() {
  local range cpu i allowed=() mine=()
  for range in $(taskset -cp $$ | sed 's/.*: //; s/,/ /g'); do
    for cpu in $(seq "${range%-*}" "${range#*-}"); do
      if (( cpu >= ${FIRST_CPU:-0} )); then allowed+=("$cpu"); fi
    done
  done
  (( ${#allowed[@]} >= $1 )) || return
  # testpilot try has no slot of its own. Each takes a share at random from
  # those past the pool's slots, if there are any, so that many spread out.
  local slot=$TESTPILOT_SLOT shares=$(( ${#allowed[@]} / $1 ))
  if [ "${2:-}" = try ]; then slot=$(( shares > slot ? slot + RANDOM % (shares - slot) : RANDOM % shares )); fi
  for (( i = 0; i < $1; i++ )); do mine+=("${allowed[(slot * $1 + i) % ${#allowed[@]}]}"); done
  (IFS=,; echo "${mine[*]}")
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

# guest runs a command in the guest at $host and $port, which the backend
# sets. It has $patience seconds to connect, or a minute. The first value ssh
# gets is the one it uses.
guest() { ssh ${patience:+-o ConnectTimeout="$patience"} "${ssh_opts[@]}" -p "$port" "$GUEST_USER@$host" "$@"; }

# guest_wait waits for the guest's sshd, as long as the process $1 lives. If
# that is gone, whatever answered is some other machine. Testpilot stops a
# guest that takes longer than BOOT_TIMEOUT.
guest_wait() {
  local up= patience=${patience:-5}
  while [ -z "$up" ]; do
    if guest exit 0 </dev/null 2>/dev/null; then up=yes; else sleep 0.2; fi
    kill -0 "$1" 2>/dev/null || { echo "the VM exited while booting" >&2; return 1; }
  done
}

# guest_run runs one job. The runner configuration goes over standard input
# so that it never shows up in ps.
guest_run() { printf '%s\n' "$TESTPILOT_KEY" | guest "$GUEST_CMD" | passing; }

# passing copies a job's output, and fails with 99 if the job did. It takes
# long lines in pieces, as a job could make one that fills the memory.
passing() {
  local line rc=0
  while IFS= read -r -n 4096 line || [ -n "$line" ]; do
    printf '%s\n' "$line"
    case $line in *"completed with result: Failed"*) rc=99 ;; esac
  done
  return "$rc"
}
