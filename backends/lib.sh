# Shared by the virtual machine backends. The guest image must run sshd,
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

# guest_run waits up to five minutes for the guest's sshd, then runs one job.
# The runner configuration goes over standard input so that it never shows
# up in ps.
guest_run() {
  local host=$1 port=$2 pid=${3:-}
  for _ in $(seq 100); do
    if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then echo "the VM exited while booting" >&2; return 1; fi
    ssh "${ssh_opts[@]}" -p "$port" "$GUEST_USER@$host" exit 0 </dev/null 2>/dev/null && break
    sleep 3
  done
  printf '%s\n' "$TESTPILOT_JIT" | ssh "${ssh_opts[@]}" -p "$port" "$GUEST_USER@$host" "$GUEST_CMD"
}
