#!/usr/bin/env bash
# Runs one job in a throwaway Linux container of rootless Podman. It takes
# the settings of docker.sh, and runs docker.sh with podman for docker.
# NETWORK is pasta, a network of each job's own. FIREWALL=own says that
# something other than deploy/testpilot.nft keeps jobs off the local network.
set -euo pipefail

# Called as docker, it is podman, with the words that Podman takes otherwise.
# Podman takes no image's name beside a filter, so docker.sh's list of the
# machines it kept names them by a filter. A commit is quiet, as Docker's is.
if [ "${0##*/}" = docker ]; then
  case "${1:-} $#" in
    "images 6") set -- images "$2" "$3" --filter "reference=$6" "$4" "$5" ;;
    commit*) set -- commit -q "${@:2}" ;;
  esac
  exec podman "$@"
fi

. "$(dirname "$0")/lib.sh"
need IMAGE TESTPILOT_NAME TESTPILOT_SLOT
[ -n "${1:-}" ] || need POOL TESTPILOT_KEY
export NETWORK=${NETWORK:-pasta}
# A pool that systemd starts has no login of its own, so Podman is shown the
# user's own systemd, which lingering keeps running.
export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}

# A limit that cannot be kept must stop the job, not go unkept. Podman keeps
# them with cgroup v2, through the user's own systemd.
cgroups=$(podman info --format '{{.Host.CgroupsVersion}} {{.Host.CgroupManager}} {{.Host.CgroupControllers}}' 2>/dev/null) || cgroups=
for c in v2 systemd cpu cpuset memory pids; do
  case " ${cgroups//[][]/} " in *" $c "*) ;; *)
    echo "podman.sh needs cgroup v2, lingering for $(id -un), and the cpu, cpuset, memory and pids controllers given to its systemd, as testpilot help setup shows" >&2
    exit 1 ;;
  esac
done

# The rules of deploy/testpilot.nft drop what the user testpilot sends to an
# address of this host, so there a connection waits until it is given up. One
# that ends at once, refused or not, shows that they are not loaded for the
# user who runs the pool. Each machine of a pool looks, as rules can be
# flushed while it runs. testpilot try and open run a person's own commands.
if [ -z "${1:-}" ] && [ "${FIREWALL:-}" != own ]; then
  here=$({ ip -o route get 192.0.2.1 || ip -o route get 2001:db8::1; } 2>/dev/null | sed -n 's/.* src \([^ ]*\).*/\1/p') || true
  rc=0
  [ -z "$here" ] || timeout 1 bash -c ': <>"/dev/tcp/$1/9"' _ "$here" 2>/dev/null || rc=$?
  if [ "$rc" != 124 ]; then
    echo "the firewall of deploy/testpilot.nft is not loaded for $(id -un), so jobs could reach the local network. Load it as testpilot help setup shows, or set FIREWALL=own if you guard the network otherwise" >&2
    exit 1
  fi
fi

# docker.sh finds this script as docker, by a link in the user's runtime
# folder, which lasts while the user's systemd runs.
self=$(cd "$(dirname "$0")" && pwd)/podman.sh
link=$XDG_RUNTIME_DIR/testpilot/docker
if [ "$(readlink "$link")" != "$self" ]; then
  mkdir -p "${link%/*}"
  ln -s "$self" "$link.$$" && mv -fT "$link.$$" "$link"
fi
PATH=${link%/*}:$PATH exec bash "$(dirname "$0")/docker.sh" "$@"
